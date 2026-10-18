// Package gitlab implements provider.Provider for gitlab.com and self-hosted GitLab.
package gitlab

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jokerapi-labs/tuck/internal/gitrefs"
	"github.com/jokerapi-labs/tuck/internal/provider"
)

// Provider talks to the GitLab REST API v4.
type Provider struct {
	web   string // web base URL without trailing slash (may include a path prefix)
	host  string // only this host receives the token
	token string
	h     *provider.HTTP
}

// New creates a provider for the web base URL, e.g. https://gitlab.com or
// https://git.company.com/gitlab (relative URL prefixes are supported).
func New(webURL, token, userAgent string, client *http.Client) (*Provider, error) {
	u, err := url.Parse(webURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid GitLab URL %q", webURL)
	}
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	p := &Provider{web: strings.TrimRight(webURL, "/"), host: u.Host, token: token}
	p.h = &provider.HTTP{
		Client: client,
		Agent:  userAgent,
		Accept: "application/json",
		Auth: func(req *http.Request) {
			if p.token != "" && req.URL.Host == p.host {
				req.Header.Set("PRIVATE-TOKEN", p.token)
			}
		},
	}
	return p, nil
}

func (p *Provider) Type() string { return "gitlab" }

func (p *Provider) project(r provider.Repo, suffix string) string {
	return p.web + "/api/v4/projects/" + url.PathEscape(r.Path) + suffix
}

type releaseJSON struct {
	TagName  string    `json:"tag_name"`
	Name     string    `json:"name"`
	Released time.Time `json:"released_at"`
	Upcoming bool      `json:"upcoming_release"`
	Commit   struct {
		ID string `json:"id"`
	} `json:"commit"`
	Assets struct {
		Links []struct {
			Name   string `json:"name"`
			URL    string `json:"url"`
			Direct string `json:"direct_asset_url"`
		} `json:"links"`
	} `json:"assets"`
}

func (r releaseJSON) convert() provider.Release {
	out := provider.Release{Tag: r.TagName, Name: r.Name, Prerelease: r.Upcoming, Published: r.Released, Commit: r.Commit.ID}
	for _, l := range r.Assets.Links {
		u := l.Direct
		if u == "" {
			u = l.URL
		}
		out.Assets = append(out.Assets, provider.Asset{Name: l.Name, URL: u})
	}
	return out
}

func (p *Provider) Releases(ctx context.Context, r provider.Repo) ([]provider.Release, error) {
	var batch []releaseJSON
	if err := p.h.JSON(ctx, p.project(r, "/releases?per_page=100"), &batch); err != nil {
		return nil, err
	}
	out := make([]provider.Release, 0, len(batch))
	for _, b := range batch {
		out = append(out, b.convert())
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Published.After(out[j].Published) })
	return out, nil
}

func (p *Provider) ReleaseByTag(ctx context.Context, r provider.Repo, tag string) (provider.Release, error) {
	var rel releaseJSON
	if err := p.h.JSON(ctx, p.project(r, "/releases/"+url.PathEscape(tag)), &rel); err != nil {
		return provider.Release{}, err
	}
	return rel.convert(), nil
}

func (p *Provider) Latest(ctx context.Context, r provider.Repo) (provider.Release, error) {
	rels, err := p.Releases(ctx, r)
	if err != nil {
		return provider.Release{}, err
	}
	for _, rel := range rels {
		if !rel.Prerelease {
			return rel, nil
		}
	}
	return provider.Release{}, fmt.Errorf("%w: no stable releases for %s", provider.ErrNotFound, r.Path)
}

var hexRef = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)

func (p *Provider) ResolveCommit(ctx context.Context, r provider.Repo, ref string) (string, error) {
	if p.token == "" && !hexRef.MatchString(ref) {
		if sha, err := gitrefs.Resolve(ctx, p.h.Client, p.web+"/"+r.Path, ref, p.h.Agent); err == nil {
			return sha, nil
		}
	}
	var v struct {
		ID string `json:"id"`
	}
	if err := p.h.JSON(ctx, p.project(r, "/repository/commits/"+url.PathEscape(ref)), &v); err != nil {
		return "", err
	}
	if len(v.ID) != 40 && len(v.ID) != 64 {
		return "", fmt.Errorf("unexpected commit response for %s@%s", r.Path, ref)
	}
	return v.ID, nil
}

func (p *Provider) ReadFile(ctx context.Context, r provider.Repo, ref, path string) ([]byte, error) {
	u := p.project(r, "/repository/files/"+url.PathEscape(path)+"/raw?ref="+url.QueryEscape(ref))
	return p.h.Bytes(ctx, u, "")
}

func (p *Provider) RepoID(ctx context.Context, r provider.Repo) (string, error) {
	var v struct {
		ID int64 `json:"id"`
	}
	if err := p.h.JSON(ctx, p.project(r, ""), &v); err != nil {
		return "", err
	}
	return strconv.FormatInt(v.ID, 10), nil
}

func (p *Provider) Open(ctx context.Context, r provider.Repo, a provider.Asset) (io.ReadCloser, error) {
	if a.URL == "" {
		return nil, fmt.Errorf("asset %q has no download URL", a.Name)
	}
	resp, err := p.h.Do(ctx, a.URL, "application/octet-stream")
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// Whoami identifies the token's user and its scopes.
func (p *Provider) Whoami(ctx context.Context) (provider.Identity, error) {
	var u struct {
		Username string `json:"username"`
	}
	if err := p.h.JSON(ctx, p.web+"/api/v4/user", &u); err != nil {
		return provider.Identity{}, err
	}
	id := provider.Identity{Login: u.Username}
	var t struct {
		Scopes    []string `json:"scopes"`
		ExpiresAt string   `json:"expires_at"`
	}
	if err := p.h.JSON(ctx, p.web+"/api/v4/personal_access_tokens/self", &t); err == nil {
		id.Scopes = t.Scopes
		if e, err := time.Parse("2006-01-02", t.ExpiresAt); err == nil {
			id.Expires = e
		}
	}
	return id, nil
}

// Search finds projects by name, most starred first.
func (p *Provider) Search(ctx context.Context, q string, limit int) ([]provider.RepoInfo, error) {
	var v []struct {
		Path        string    `json:"path_with_namespace"`
		Description string    `json:"description"`
		Stars       int       `json:"star_count"`
		Archived    bool      `json:"archived"`
		Activity    time.Time `json:"last_activity_at"`
	}
	u := p.web + "/api/v4/projects?order_by=star_count&sort=desc&simple=true&per_page=" + strconv.Itoa(limit) + "&search=" + url.QueryEscape(q)
	if err := p.h.JSON(ctx, u, &v); err != nil {
		return nil, err
	}
	var out []provider.RepoInfo
	for _, it := range v {
		out = append(out, provider.RepoInfo{Path: it.Path, Description: it.Description, Stars: it.Stars, Archived: it.Archived, Updated: it.Activity})
	}
	return out, nil
}
