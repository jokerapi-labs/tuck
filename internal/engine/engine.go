// Package engine implements Tuck's operations (install, upgrade, remove, lock,
// sync) on top of providers, verification, extraction and state.
package engine

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/jokerapi-labs/tuck/internal/auth"
	"github.com/jokerapi-labs/tuck/internal/config"
	"github.com/jokerapi-labs/tuck/internal/platform"
	"github.com/jokerapi-labs/tuck/internal/provider"
	"github.com/jokerapi-labs/tuck/internal/provider/github"
	"github.com/jokerapi-labs/tuck/internal/provider/gitlab"
	"github.com/jokerapi-labs/tuck/internal/spec"
	"github.com/jokerapi-labs/tuck/internal/state"
	"github.com/jokerapi-labs/tuck/internal/version"
)

// Version is the running tuck version; set by main from build info.
var Version = "dev"

// Engine holds everything operations need.
type Engine struct {
	Paths    config.Paths
	Cfg      *config.Config
	Auth     *auth.Manager
	Platform platform.Platform
	HTTP     *http.Client
	// NewProvider can be replaced in tests.
	NewProvider func(h config.Host, token string) (provider.Provider, error)
	// Log receives verbose diagnostics (already safe to print).
	Log func(format string, args ...any)
}

// New builds an Engine with real providers and a hardened HTTP client.
func New(paths config.Paths, cfg *config.Config) *Engine {
	e := &Engine{Paths: paths, Cfg: cfg, Auth: auth.New(), Platform: platform.Current(), Log: func(string, ...any) {}}
	e.HTTP = NewHTTPClient()
	e.NewProvider = e.defaultProvider
	return e
}

// UserAgent identifies Tuck to hosts.
func UserAgent() string { return "tuck/" + Version + " (+https://github.com/jokerapi-labs/tuck)" }

// NewHTTPClient returns a client with sane timeouts that refuses to follow an
// https redirect down to http.
func NewHTTPClient() *http.Client {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.DialContext = (&net.Dialer{Timeout: 15 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	tr.TLSHandshakeTimeout = 15 * time.Second
	tr.ResponseHeaderTimeout = 45 * time.Second
	return &http.Client{
		Transport:     tr,
		CheckRedirect: provider.RedirectPolicy,
	}
}

func (e *Engine) defaultProvider(h config.Host, token string) (provider.Provider, error) {
	switch h.Type {
	case "github":
		return github.New(h.URL, token, UserAgent(), e.HTTP)
	case "gitlab":
		return gitlab.New(h.URL, token, UserAgent(), e.HTTP)
	}
	return nil, fmt.Errorf("unsupported host type %q", h.Type)
}

// Target is a spec resolved to a provider and repository.
type Target struct {
	Spec     spec.Spec
	Host     config.Host
	Alias    string // host alias or builtin prefix, if known
	Provider provider.Provider
	Repo     provider.Repo
	Key      string // canonical identity
	Label    string // display form without ref, e.g. gh:sharkdp/bat
	// Authenticated is true when a token is configured for the host.
	Authenticated bool
}

// RepoName is the last path segment.
func (t Target) RepoName() string { return t.Repo.Path[strings.LastIndex(t.Repo.Path, "/")+1:] }

// ResolveTarget maps a parsed spec onto a configured host.
func (e *Engine) ResolveTarget(s spec.Spec) (Target, error) {
	t := Target{Spec: s}
	var path string
	switch s.Kind {
	case spec.KindShort:
		t.Alias = e.Cfg.Default()
		h, ok := e.Cfg.Lookup(t.Alias)
		if !ok {
			return t, fmt.Errorf("default host %q is not configured; run `tuck host list`", t.Alias)
		}
		t.Host, path = h, strings.Join(s.Path, "/")
	case spec.KindPrefixed:
		h, ok := e.Cfg.Lookup(s.Host)
		if !ok {
			return t, fmt.Errorf("unknown host %q; add it with `tuck host add %s <url> --type github|gitlab`", s.Host, s.Host)
		}
		t.Alias, t.Host, path = s.Host, h, strings.Join(s.Path, "/")
	case spec.KindURL:
		host, p, err := e.hostForURL(s)
		if err != nil {
			return t, err
		}
		t.Host, path = host, p
		for _, a := range e.Cfg.Aliases() {
			if a.Host.URL == host.URL {
				t.Alias = a.Name
				break
			}
		}
	}
	u, err := url.Parse(t.Host.URL)
	if err != nil {
		return t, fmt.Errorf("host URL %q is invalid", t.Host.URL)
	}
	if u.Scheme != "https" && !t.Host.Insecure {
		return t, fmt.Errorf("host %s is not https; Tuck refuses insecure hosts unless added with --insecure", t.Host.URL)
	}
	if t.Host.Type == "github" && strings.Count(path, "/") != 1 {
		return t, fmt.Errorf("GitHub repositories are owner/repo; got %q", path)
	}
	token, _ := e.Auth.Token(t.Host.URL, t.Host.Type)
	t.Authenticated = token != ""
	t.Provider, err = e.NewProvider(t.Host, token)
	if err != nil {
		return t, err
	}
	t.Repo = provider.Repo{Host: t.Host.URL, Path: path}
	t.Key = state.Key(t.Host.URL, t.Host.Type, path)
	if t.Alias != "" {
		t.Label = t.Alias + ":" + path
	} else {
		t.Label = t.Host.URL + "/" + path
	}
	return t, nil
}

// hostForURL finds the configured host for a URL spec and strips any URL path
// prefix configured for it.
func (e *Engine) hostForURL(s spec.Spec) (config.Host, string, error) {
	raw := s.URL
	if !strings.Contains(raw, "://") { // scp-like git@host:path
		at := strings.Index(raw, "@")
		colon := strings.Index(raw, ":")
		raw = "https://" + raw[at+1:colon] + "/" + raw[colon+1:]
	}
	u, err := url.Parse(raw)
	if err != nil {
		return config.Host{}, "", fmt.Errorf("invalid URL %q", s.URL)
	}
	h, ok := e.Cfg.FindByURL(u.Host)
	if !ok {
		return config.Host{}, "", fmt.Errorf("unknown host %q; register it first:\n  tuck host add <alias> %s://%s --type github|gitlab\nthen install with <alias>:%s",
			u.Host, "https", u.Host, strings.Join(s.Path, "/"))
	}
	path := strings.Join(s.Path, "/")
	hu, _ := url.Parse(h.URL)
	if prefix := strings.Trim(hu.Path, "/"); prefix != "" {
		path = strings.TrimPrefix(path, prefix+"/")
	}
	return h, path, nil
}

// Resolved is a release pinned to an exact tag and commit.
type Resolved struct {
	Release provider.Release
	Tag     string
	Commit  string
}

// ErrCommitRef is returned for @#sha specs, which require source installs.
var ErrCommitRef = errors.New("installing from a commit requires building from source, which Tuck does not do; install a tagged release instead")

// ResolveVersion maps a ref to a release, tag and commit.
func (e *Engine) ResolveVersion(ctx context.Context, t Target, ref spec.Ref) (Resolved, error) {
	var rel provider.Release
	var err error
	switch ref.Kind {
	case spec.RefCommit:
		return Resolved{}, ErrCommitRef
	case spec.RefNone, spec.RefLatest:
		rel, err = e.latest(ctx, t)
	case spec.RefTag:
		rel, err = e.byTag(ctx, t, ref.Value)
	}
	if err != nil {
		return Resolved{}, err
	}
	commit, err := t.Provider.ResolveCommit(ctx, t.Repo, rel.Tag)
	if err != nil {
		if rel.Commit != "" {
			commit = rel.Commit
		} else {
			return Resolved{}, fmt.Errorf("cannot resolve tag %s to a commit: %w", rel.Tag, err)
		}
	}
	return Resolved{Release: rel, Tag: rel.Tag, Commit: commit}, nil
}

func (e *Engine) latest(ctx context.Context, t Target) (provider.Release, error) {
	rel, err := t.Provider.Latest(ctx, t.Repo)
	if err == nil {
		return rel, nil
	}
	if !errors.Is(err, provider.ErrNotFound) {
		return provider.Release{}, wrapAccess(err, t)
	}
	rels, lerr := t.Provider.Releases(ctx, t.Repo)
	if lerr != nil {
		return provider.Release{}, wrapAccess(lerr, t)
	}
	for _, r := range rels {
		if !r.Prerelease {
			return r, nil
		}
	}
	if len(rels) > 0 {
		return provider.Release{}, fmt.Errorf("%s has only pre-releases; request one explicitly, e.g. %s@%s", t.Label, t.Label, rels[0].Tag)
	}
	return provider.Release{}, fmt.Errorf("%s has no releases (does the repository exist, and is it public or are you authenticated?)", t.Label)
}

func (e *Engine) byTag(ctx context.Context, t Target, tag string) (provider.Release, error) {
	cands := []string{tag}
	if strings.HasPrefix(tag, "v") {
		cands = append(cands, strings.TrimPrefix(tag, "v"))
	} else {
		cands = append(cands, "v"+tag)
	}
	for _, c := range cands {
		rel, err := t.Provider.ReleaseByTag(ctx, t.Repo, c)
		if err == nil {
			return rel, nil
		}
		if !errors.Is(err, provider.ErrNotFound) {
			return provider.Release{}, wrapAccess(err, t)
		}
	}
	// Fall back to numeric equivalence: "1.2" matches "v1.2.0".
	rels, err := t.Provider.Releases(ctx, t.Repo)
	if err != nil {
		return provider.Release{}, wrapAccess(err, t)
	}
	want := version.Parse(tag)
	if want.Valid {
		for _, r := range rels {
			if v := version.Parse(r.Tag); v.Valid && version.Compare(v, want) == 0 && v.Pre == want.Pre {
				return r, nil
			}
		}
	}
	var tags []string
	for i, r := range rels {
		if i >= 8 {
			break
		}
		tags = append(tags, r.Tag)
	}
	msg := fmt.Sprintf("%s has no release %q", t.Label, tag)
	if len(tags) > 0 {
		msg += "; recent releases: " + strings.Join(tags, ", ")
	}
	return provider.Release{}, errors.New(msg)
}

// wrapAccess adds actionable hints to authorization problems.
func wrapAccess(err error, t Target) error {
	switch {
	case errors.Is(err, provider.ErrNotFound):
		return fmt.Errorf("%w\nhint: %s may be private, misspelled, or have no releases; for private repositories run `tuck auth login %s`", err, t.Label, aliasOrURL(t))
	case errors.Is(err, provider.ErrUnauthorized):
		return fmt.Errorf("%w\nhint: run `tuck auth login %s` with a token that can read %s", err, aliasOrURL(t), t.Repo.Path)
	}
	return err
}

func aliasOrURL(t Target) string {
	if t.Alias != "" {
		return t.Alias
	}
	return t.Host.URL
}

// Releases lists recent release tags (for peek).
func (e *Engine) Releases(ctx context.Context, t Target, limit int) ([]provider.Release, error) {
	rels, err := t.Provider.Releases(ctx, t.Repo)
	if err != nil {
		return nil, wrapAccess(err, t)
	}
	sort.SliceStable(rels, func(i, j int) bool { return rels[i].Published.After(rels[j].Published) })
	if limit > 0 && len(rels) > limit {
		rels = rels[:limit]
	}
	return rels, nil
}
