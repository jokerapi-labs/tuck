// Package gitea implements provider.Provider for Gitea, Forgejo and Codeberg.
package gitea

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

// Provider talks to the Gitea API v1 (also served by Forgejo).
type Provider struct {
	web   string
	api   string
	host  string // only this host receives the token
	token string
	h     *provider.HTTP
}

// New creates a provider for the web base URL, e.g. https://codeberg.org.
func New(webURL, token, userAgent string, client *http.Client) (*Provider, error) {
	u, err := url.Parse(webURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid Gitea URL %q", webURL)
	}
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	web := strings.TrimRight(webURL, "/")
	p := &Provider{web: web, api: web + "/api/v1", host: u.Host, token: token}
	p.h = &provider.HTTP{
		Client: client,
		Agent:  userAgent,
		Accept: "application/json",
		Auth: func(req *http.Request) {
			if p.token != "" && req.URL.Host == p.host {
				req.Header.Set("Authorization", "token "+p.token)
			}
		},
	}
	return p, nil
}

func (p *Provider) Type() string { return "gitea" }

func (p *Provider) repo(r provider.Repo, suffix string) string {
	return p.api + "/repos/" + escapePath(r.Path) + suffix
}

func escapePath(s string) string {
	parts := strings.Split(s, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

type releaseJSON struct {
	TagName     string    `json:"tag_name"`
	Name        string    `json:"name"`
	Draft       bool      `json:"draft"`
	Prerelease  bool      `json:"prerelease"`
	PublishedAt time.Time `json:"published_at"`
	Assets      []struct {
		Name string `json:"name"`
		Size int64  `json:"size"`
		URL  string `json:"browser_download_url"`
	} `json:"assets"`
}

func (r releaseJSON) convert() provider.Release {
	out := provider.Release{Tag: r.TagName, Name: r.Name, Prerelease: r.Prerelease, Published: r.PublishedAt}
	for _, a := range r.Assets {
		out.Assets = append(out.Assets, provider.Asset{Name: a.Name, URL: a.URL, Size: a.Size})
	}
	return out
}

func (p *Provider) Releases(ctx context.Context, r provider.Repo) ([]provider.Release, error) {
	var all []provider.Release
	for page := 1; page <= 4; page++ {
		var batch []releaseJSON
		if err := p.h.JSON(ctx, p.repo(r, "/releases?limit=50&page="+strconv.Itoa(page)), &batch); err != nil {
			return nil, err
		}
		for _, b := range batch {
			if !b.Draft {
				all = append(all, b.convert())
			}
		}
		if len(batch) < 50 {
			break
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Published.After(all[j].Published) })
	return all, nil
}

func (p *Provider) ReleaseByTag(ctx context.Context, r provider.Repo, tag string) (provider.Release, error) {
	var rel releaseJSON
	if err := p.h.JSON(ctx, p.repo(r, "/releases/tags/"+url.PathEscape(tag)), &rel); err != nil {
		return provider.Release{}, err
	}
	return rel.convert(), nil
}

// Latest uses /releases/latest (Gitea 1.17+). On older servers it returns
// ErrNotFound and the engine falls back to listing releases.
func (p *Provider) Latest(ctx context.Context, r provider.Repo) (provider.Release, error) {
	var rel releaseJSON
	if err := p.h.JSON(ctx, p.repo(r, "/releases/latest"), &rel); err != nil {
		return provider.Release{}, err
	}
	if rel.Draft || rel.Prerelease {
		return provider.Release{}, fmt.Errorf("%w: latest release is not stable", provider.ErrNotFound)
	}
	return rel.convert(), nil
}

var hexRef = regexp.MustCompile(`^[0-9a-fA-F]{7,64}$`)

func (p *Provider) ResolveCommit(ctx context.Context, r provider.Repo, ref string) (string, error) {
	if p.token == "" && !hexRef.MatchString(ref) {
		if sha, err := gitrefs.Resolve(ctx, p.h.Client, p.web+"/"+r.Path, ref, p.h.Agent); err == nil {
			return sha, nil
		}
	}
	var tag struct {
		Commit struct {
			SHA string `json:"sha"`
		} `json:"commit"`
	}
	err := p.h.JSON(ctx, p.repo(r, "/tags/"+url.PathEscape(ref)), &tag)
	if err == nil && validSHA(tag.Commit.SHA) {
		return strings.ToLower(tag.Commit.SHA), nil
	}
	var c struct {
		SHA string `json:"sha"`
	}
	if err := p.h.JSON(ctx, p.repo(r, "/git/commits/"+url.PathEscape(ref)), &c); err != nil {
		return "", err
	}
	if !validSHA(c.SHA) {
		return "", fmt.Errorf("unexpected commit response for %s@%s", r.Path, ref)
	}
	return strings.ToLower(c.SHA), nil
}

func validSHA(s string) bool { return (len(s) == 40 || len(s) == 64) && hexRef.MatchString(s) }

func (p *Provider) ReadFile(ctx context.Context, r provider.Repo, ref, path string) ([]byte, error) {
	return p.h.Bytes(ctx, p.repo(r, "/raw/"+escapePath(path)+"?ref="+url.QueryEscape(ref)), "*/*")
}

func (p *Provider) RepoID(ctx context.Context, r provider.Repo) (string, error) {
	var v struct {
		ID int64 `json:"id"`
	}
	if err := p.h.JSON(ctx, p.repo(r, ""), &v); err != nil {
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

// Whoami identifies the token's user.
func (p *Provider) Whoami(ctx context.Context) (provider.Identity, error) {
	var u struct {
		Login string `json:"login"`
	}
	if err := p.h.JSON(ctx, p.api+"/user", &u); err != nil {
		return provider.Identity{}, err
	}
	return provider.Identity{Login: u.Login}, nil
}

// Search finds repositories by name, most starred first.
func (p *Provider) Search(ctx context.Context, q string, limit int) ([]provider.RepoInfo, error) {
	var v struct {
		Data []struct {
			FullName    string    `json:"full_name"`
			Description string    `json:"description"`
			Stars       int       `json:"stars_count"`
			Archived    bool      `json:"archived"`
			Updated     time.Time `json:"updated_at"`
		} `json:"data"`
	}
	u := p.api + "/repos/search?sort=stars&order=desc&limit=" + strconv.Itoa(limit) + "&q=" + url.QueryEscape(q)
	if err := p.h.JSON(ctx, u, &v); err != nil {
		return nil, err
	}
	var out []provider.RepoInfo
	for _, d := range v.Data {
		out = append(out, provider.RepoInfo{Path: d.FullName, Description: d.Description, Stars: d.Stars, Archived: d.Archived, Updated: d.Updated})
	}
	return out, nil
}
