package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jokerapi-labs/tuck/internal/auth"
	"github.com/jokerapi-labs/tuck/internal/config"
	"github.com/jokerapi-labs/tuck/internal/provider"
	"github.com/jokerapi-labs/tuck/internal/spec"
	"github.com/jokerapi-labs/tuck/internal/state"
)

// HostOverride replaces the default host for bare owner/repo specs in one
// command: an alias, or a one-off host URL that is not configured anywhere.
type HostOverride struct {
	Alias string      // set for an alias
	Host  config.Host // set for a one-off URL (Type may be empty: detected)
}

// Target is a spec resolved to a provider and repository.
type Target struct {
	Spec     spec.Spec
	Host     config.Host
	Alias    string // host alias or builtin prefix; empty for a one-off host
	Provider provider.Provider
	Repo     provider.Repo
	Key      string // canonical identity: host and path, independent of alias
	Label    string // display form without ref, e.g. gh:sharkdp/bat
	// Authenticated is true when a token is configured for the host.
	Authenticated bool
	// CredSource says where the token came from (never the token itself).
	CredSource auth.Source
}

// RepoName is the last path segment.
func (t Target) RepoName() string { return t.Repo.Path[strings.LastIndex(t.Repo.Path, "/")+1:] }

// HostSel is a host chosen for a repository path, before any provider exists.
type HostSel struct {
	Alias string
	Host  config.Host
	Path  string
}

// SelectHost maps a spec onto a host without network access, except that a
// one-off host of unknown type is probed (see DetectType).
func (e *Engine) SelectHost(ctx context.Context, s spec.Spec) (HostSel, error) {
	path := strings.Join(s.Path, "/")
	switch s.Kind {
	case spec.KindShort:
		if o := e.Override; o != nil && !e.Scope.IsProject() {
			if o.Alias != "" {
				h, ok := e.Scope.Lookup(o.Alias)
				if !ok {
					return HostSel{}, unknownAlias(o.Alias)
				}
				return HostSel{o.Alias, h, path}, nil
			}
			h, err := e.oneOff(ctx, o.Host)
			if err != nil {
				return HostSel{}, err
			}
			return HostSel{"", h, path}, nil
		}
		alias, src := e.Scope.Default()
		h, ok := e.Scope.Lookup(alias)
		if !ok {
			return HostSel{}, fmt.Errorf("default host %q (from %s) is not configured; run `tuck host list`", alias, src)
		}
		return HostSel{alias, h, path}, nil
	case spec.KindPrefixed:
		if s.Host == "bb" {
			return HostSel{}, errors.New("Bitbucket is not supported yet: it has no release assets API")
		}
		h, ok := e.Scope.Lookup(s.Host)
		if !ok {
			return HostSel{}, unknownAlias(s.Host)
		}
		return HostSel{s.Host, h, path}, nil
	}
	return e.selectURLHost(ctx, s)
}

func unknownAlias(a string) error {
	return fmt.Errorf("unknown host %q; add it with `tuck host add %s <url>` (see `tuck host list`)", a, a)
}

// selectURLHost handles https://host/path, ssh://, git:// and git@host:path.
func (e *Engine) selectURLHost(ctx context.Context, s spec.Spec) (HostSel, error) {
	raw := s.URL
	scheme := "https"
	if !strings.Contains(raw, "://") { // scp-like git@host:path
		at, colon := strings.Index(raw, "@"), strings.Index(raw, ":")
		raw = "ssh://" + raw[:at+1] + raw[at+1:colon] + "/" + raw[colon+1:]
	}
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() == "" {
		return HostSel{}, fmt.Errorf("invalid URL %q", s.URL)
	}
	host := strings.ToLower(u.Host)
	if u.Scheme != "https" && u.Scheme != "http" {
		host = strings.ToLower(u.Hostname()) // ssh/git ports say nothing about the web host
	}
	if u.Scheme == "http" {
		scheme = "http"
	}
	path := strings.Join(s.Path, "/")
	prefer := ""
	if e.Override != nil {
		prefer = e.Override.Alias
	}
	if ent, rest, ok := e.Scope.ByURL(host, path, prefer); ok {
		if prefer != "" && ent.Alias != prefer {
			return HostSel{}, fmt.Errorf("--host %s does not serve %s", prefer, s.URL)
		}
		return HostSel{ent.Alias, ent.Host, rest}, nil
	}
	if e.Scope.IsProject() {
		return HostSel{}, fmt.Errorf("host %s is not declared in tuck.toml; add it so everyone resolves it the same way:\n  [hosts.<alias>]\n  type = \"github\"  # or gitlab, gitea\n  url = \"https://%s\"", host, host)
	}
	if scheme == "http" {
		return HostSel{}, fmt.Errorf("refusing http:// for unregistered host %s; register it with `tuck host add <alias> http://%s --insecure` if you really trust it", host, host)
	}
	var typ string
	if e.Override != nil && e.Override.Alias == "" {
		typ = e.Override.Host.Type
	}
	h, err := e.oneOff(ctx, config.Host{Type: typ, URL: "https://" + host})
	if err != nil {
		return HostSel{}, err
	}
	return HostSel{"", h, path}, nil
}

// oneOff validates an unregistered host given on the command line and detects
// its type if needed. It is never insecure and never has a token variable.
func (e *Engine) oneOff(ctx context.Context, h config.Host) (config.Host, error) {
	norm, err := config.NormalizeURL(h.URL, false)
	if err != nil {
		return h, err
	}
	h = config.Host{Type: h.Type, URL: norm}
	if h.Type == "" {
		for _, ent := range e.Scope.Entries() {
			if ent.Host.URL == norm {
				return config.Host{Type: ent.Host.Type, URL: norm}, nil // known type; still a one-off for credentials
			}
		}
		t, err := e.DetectType(ctx, norm)
		if err != nil {
			return h, err
		}
		h.Type = t
	} else if !config.ValidType(h.Type) {
		return h, fmt.Errorf("unsupported host type %q (supported: %s)", h.Type, strings.Join(config.Types, ", "))
	}
	return h, nil
}

func hostOf(u string) string {
	p, _ := url.Parse(u)
	if p == nil {
		return ""
	}
	return strings.ToLower(p.Host)
}

// ResolveTarget maps a parsed spec onto a host and builds its provider.
func (e *Engine) ResolveTarget(ctx context.Context, s spec.Spec) (Target, error) {
	sel, err := e.SelectHost(ctx, s)
	if err != nil {
		return Target{Spec: s}, err
	}
	t, err := e.TargetFor(sel)
	t.Spec = s
	return t, err
}

// TargetFor builds the provider for a selected host and path.
func (e *Engine) TargetFor(sel HostSel) (Target, error) {
	t := Target{Host: sel.Host, Alias: sel.Alias}
	u, err := url.Parse(t.Host.URL)
	if err != nil {
		return t, fmt.Errorf("host URL %q is invalid", t.Host.URL)
	}
	if u.Scheme != "https" && !t.Host.Insecure {
		return t, fmt.Errorf("host %s is not https; Tuck refuses insecure hosts unless added with --insecure", t.Host.URL)
	}
	path := sel.Path
	if (t.Host.Type == "github" || t.Host.Type == "gitea") && strings.Count(path, "/") != 1 {
		return t, fmt.Errorf("%s repositories are owner/repo; got %q", t.Host.Type, path)
	}
	token, src := e.Auth.Token(e.credRef(t.Alias, t.Host))
	t.Authenticated, t.CredSource = token != "", src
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

// credRef says whose credentials a host uses. The token variable only comes
// from the user's own config (ValidateHost forbids it in project files).
func (e *Engine) credRef(alias string, h config.Host) auth.Ref {
	return auth.Ref{URL: h.URL, Alias: alias, TokenEnv: h.TokenEnv}
}

// CredRef is credRef for commands.
func (e *Engine) CredRef(alias string, h config.Host) auth.Ref { return e.credRef(alias, h) }

// PackageTarget rebuilds the target of an installed package from what state
// recorded (host URL, type and path), never by re-parsing its display label,
// so renaming or re-pointing an alias cannot move a package to another host.
// The recorded alias is reused for credentials only while it still points to
// the same URL.
func (e *Engine) PackageTarget(p state.Package) (Target, error) {
	alias := p.Alias
	if alias == "" {
		if i := strings.Index(p.Spec, ":"); i > 0 && !strings.Contains(p.Spec[:i], "/") {
			alias = p.Spec[:i] // state written before Alias was recorded
		}
	}
	h := config.Host{Type: p.Type, URL: p.HostURL}
	if ah, ok := e.Scope.Lookup(alias); ok && ah.URL == p.HostURL && ah.Type == p.Type {
		h = ah
	} else {
		alias = ""
		for _, ent := range e.Scope.Entries() {
			if ent.Host.URL == p.HostURL && ent.Host.Type == p.Type {
				alias, h = ent.Alias, ent.Host
				break
			}
		}
	}
	t, err := e.TargetFor(HostSel{Alias: alias, Host: h, Path: p.Path})
	if err != nil {
		return t, err
	}
	t.Spec = spec.Spec{Raw: t.Label, Kind: spec.KindURL, URL: p.HostURL + "/" + p.Path, Path: strings.Split(p.Path, "/")}
	return t, nil
}

// DetectType probes an unregistered host's API to find out whether it runs
// GitHub (Enterprise), GitLab, or Gitea/Forgejo. Probes are anonymous: no
// credential is sent to a host before its type is known.
func (e *Engine) DetectType(ctx context.Context, base string) (string, error) {
	switch hostOf(base) {
	case "github.com":
		return "github", nil
	case "gitlab.com":
		return "gitlab", nil
	case "codeberg.org", "gitea.com":
		return "gitea", nil
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	get := func(path string) (*http.Response, []byte, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+path, nil)
		if err != nil {
			return nil, nil, err
		}
		req.Header.Set("User-Agent", UserAgent())
		req.Header.Set("Accept", "application/json")
		resp, err := e.HTTP.Do(req)
		if err != nil {
			return nil, nil, provider.Redact(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
		return resp, b, nil
	}
	var firstErr error
	// Gitea and Forgejo answer /api/v1/version anonymously.
	if resp, b, err := get("/api/v1/version"); err == nil {
		var v struct {
			Version string `json:"version"`
		}
		if resp.StatusCode == 200 && json.Unmarshal(b, &v) == nil && v.Version != "" {
			return "gitea", nil
		}
	} else {
		firstErr = err
	}
	// GitHub Enterprise tags every API response, even 401s.
	if resp, _, err := get("/api/v3/meta"); err == nil {
		if resp.Header.Get("X-GitHub-Request-Id") != "" || resp.Header.Get("X-GitHub-Enterprise-Version") != "" {
			return "github", nil
		}
	} else if firstErr == nil {
		firstErr = err
	}
	// GitLab: /api/v4/version needs a token, but the 401 and its headers are
	// recognizable.
	if resp, b, err := get("/api/v4/version"); err == nil {
		gl := false
		for k := range resp.Header {
			if strings.HasPrefix(strings.ToLower(k), "x-gitlab-") {
				gl = true
			}
		}
		if gl || (resp.StatusCode == 401 && strings.Contains(string(b), `"401 Unauthorized"`)) || (resp.StatusCode == 200 && strings.Contains(string(b), `"revision"`)) {
			return "gitlab", nil
		}
	} else if firstErr == nil {
		firstErr = err
	}
	if firstErr != nil {
		return "", fmt.Errorf("cannot reach %s to detect its type: %v\nspecify it: --host-type github|gitlab|gitea", base, firstErr)
	}
	return "", fmt.Errorf("could not tell what kind of Git host %s is; specify it with --host-type github|gitlab|gitea (or --type for `tuck host add`)", base)
}

// open downloads an asset. Release links can point anywhere, so plain http is
// refused unless the user explicitly trusts the host as insecure: even with a
// checksum, a tier-0 or checksums-file download over http could be swapped.
func (e *Engine) open(ctx context.Context, t Target, a provider.Asset) (io.ReadCloser, error) {
	if a.URL != "" {
		u, err := url.Parse(a.URL)
		if err != nil || (u.Scheme != "https" && !(u.Scheme == "http" && t.Host.Insecure)) {
			return nil, fmt.Errorf("refusing to download %s from a non-https URL (%s)", a.Name, provider.StripQuery(a.URL))
		}
	}
	return t.Provider.Open(ctx, t.Repo, a)
}
