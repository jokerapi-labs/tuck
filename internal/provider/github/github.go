// Package github implements provider.Provider for github.com and GitHub Enterprise.
package github

import (
	"context"
	"encoding/json"
	"errors"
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

// Provider talks to the GitHub REST API.
type Provider struct {
	web     string // web base URL, no trailing slash
	api     string // API base, no trailing slash
	webHost string // host of the web URL, the only host that may receive the token
	token   string
	h       *provider.HTTP
}

// New creates a provider for the web base URL (e.g. https://github.com).
// token may be empty for anonymous access. client may be nil.
func New(webURL, token, userAgent string, client *http.Client) (*Provider, error) {
	u, err := url.Parse(webURL)
	if err != nil || u.Host == "" {
		return nil, fmt.Errorf("invalid GitHub URL %q", webURL)
	}
	api := "https://api.github.com"
	if u.Host != "github.com" {
		api = strings.TrimRight(webURL, "/") + "/api/v3"
	}
	p := newWithAPI(api, u.Host, token, userAgent, client)
	p.web = strings.TrimRight(webURL, "/")
	return p, nil
}

func newWithAPI(api, webHost, token, ua string, client *http.Client) *Provider {
	if client == nil {
		client = &http.Client{Timeout: 60 * time.Second}
	}
	p := &Provider{api: api, webHost: webHost, token: token}
	apiHost := hostOf(api)
	p.h = &provider.HTTP{
		Client: client,
		Agent:  ua,
		Accept: "application/vnd.github+json",
		Auth: func(req *http.Request) {
			// Only send the token to the API host (never to a CDN or asset host).
			if p.token != "" && (req.URL.Host == apiHost || req.URL.Host == webHost) {
				req.Header.Set("Authorization", "Bearer "+p.token)
			}
			req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
		},
	}
	return p
}

func hostOf(u string) string {
	p, err := url.Parse(u)
	if err != nil {
		return ""
	}
	return p.Host
}

func (p *Provider) Type() string { return "github" }

type releaseJSON struct {
	TagName         string    `json:"tag_name"`
	Name            string    `json:"name"`
	Draft           bool      `json:"draft"`
	Prerelease      bool      `json:"prerelease"`
	PublishedAt     time.Time `json:"published_at"`
	TargetCommitish string    `json:"target_commitish"`
	Assets          []struct {
		Name   string `json:"name"`
		Size   int64  `json:"size"`
		URL    string `json:"url"`
		Dl     string `json:"browser_download_url"`
		Digest string `json:"digest"`
	} `json:"assets"`
}

func (r releaseJSON) convert() provider.Release {
	out := provider.Release{Tag: r.TagName, Name: r.Name, Prerelease: r.Prerelease, Published: r.PublishedAt}
	for _, a := range r.Assets {
		out.Assets = append(out.Assets, provider.Asset{Name: a.Name, URL: a.Dl, API: a.URL, Size: a.Size, Digest: a.Digest})
	}
	return out
}

func (p *Provider) repoURL(r provider.Repo, suffix string) string {
	return p.api + "/repos/" + r.Path + suffix
}

func (p *Provider) Releases(ctx context.Context, r provider.Repo) ([]provider.Release, error) {
	var all []provider.Release
	for page := 1; page <= 3; page++ {
		var batch []releaseJSON
		if err := p.h.JSON(ctx, p.repoURL(r, "/releases?per_page=100&page="+strconv.Itoa(page)), &batch); err != nil {
			return nil, err
		}
		for _, b := range batch {
			if !b.Draft {
				all = append(all, b.convert())
			}
		}
		if len(batch) < 100 {
			break
		}
	}
	sort.SliceStable(all, func(i, j int) bool { return all[i].Published.After(all[j].Published) })
	return all, nil
}

func (p *Provider) ReleaseByTag(ctx context.Context, r provider.Repo, tag string) (provider.Release, error) {
	var rel releaseJSON
	if err := p.h.JSON(ctx, p.repoURL(r, "/releases/tags/"+url.PathEscape(tag)), &rel); err != nil {
		return provider.Release{}, err
	}
	return rel.convert(), nil
}

func (p *Provider) Latest(ctx context.Context, r provider.Repo) (provider.Release, error) {
	var rel releaseJSON
	if err := p.h.JSON(ctx, p.repoURL(r, "/releases/latest"), &rel); err != nil {
		return provider.Release{}, err
	}
	return rel.convert(), nil
}

var hexRef = regexp.MustCompile(`^[0-9a-fA-F]{7,40}$`)

func (p *Provider) ResolveCommit(ctx context.Context, r provider.Repo, ref string) (string, error) {
	// Anonymous requests for tags/branches go over Git's smart HTTP protocol,
	// which is not subject to the REST API's 60 requests/hour limit.
	if p.token == "" && p.web != "" && !hexRef.MatchString(ref) {
		if sha, err := gitrefs.Resolve(ctx, p.h.Client, p.web+"/"+r.Path, ref, p.h.Agent); err == nil {
			return sha, nil
		}
	}
	b, err := p.h.Bytes(ctx, p.repoURL(r, "/commits/"+url.PathEscape(ref)), "application/vnd.github.sha")
	if err != nil {
		return "", err
	}
	sha := strings.TrimSpace(string(b))
	if len(sha) != 40 && len(sha) != 64 {
		return "", fmt.Errorf("unexpected commit response for %s@%s", r.Path, ref)
	}
	return sha, nil
}

func (p *Provider) ReadFile(ctx context.Context, r provider.Repo, ref, path string) ([]byte, error) {
	// Public files on github.com come from the raw host, which does not count
	// against the REST API limit.
	if p.token == "" && p.web == "https://github.com" {
		u := "https://raw.githubusercontent.com/" + r.Path + "/" + url.PathEscape(ref) + "/" + escapePath(path)
		b, err := p.h.Bytes(ctx, u, "*/*")
		if err == nil || errors.Is(err, provider.ErrNotFound) {
			return b, err
		}
	}
	u := p.repoURL(r, "/contents/"+escapePath(path)+"?ref="+url.QueryEscape(ref))
	return p.h.Bytes(ctx, u, "application/vnd.github.raw+json")
}

func escapePath(p string) string {
	parts := strings.Split(p, "/")
	for i := range parts {
		parts[i] = url.PathEscape(parts[i])
	}
	return strings.Join(parts, "/")
}

func (p *Provider) RepoID(ctx context.Context, r provider.Repo) (string, error) {
	var v struct {
		ID int64 `json:"id"`
	}
	if err := p.h.JSON(ctx, p.repoURL(r, ""), &v); err != nil {
		return "", err
	}
	return strconv.FormatInt(v.ID, 10), nil
}

func (p *Provider) Open(ctx context.Context, r provider.Repo, a provider.Asset) (io.ReadCloser, error) {
	// With a token, go through the API URL so private-repo assets work.
	if p.token != "" && a.API != "" {
		resp, err := p.h.Do(ctx, a.API, "application/octet-stream")
		if err != nil {
			return nil, err
		}
		return resp.Body, nil
	}
	if a.URL == "" {
		return nil, fmt.Errorf("asset %q has no download URL", a.Name)
	}
	resp, err := p.h.Do(ctx, a.URL, "application/octet-stream")
	if err != nil {
		return nil, err
	}
	return resp.Body, nil
}

// Whoami identifies the token's user and, for classic tokens, its scopes.
func (p *Provider) Whoami(ctx context.Context) (provider.Identity, error) {
	resp, err := p.h.Do(ctx, p.api+"/user", "")
	if err != nil {
		return provider.Identity{}, err
	}
	defer resp.Body.Close()
	var u struct {
		Login string `json:"login"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&u); err != nil {
		return provider.Identity{}, err
	}
	id := provider.Identity{Login: u.Login}
	for _, s := range strings.Split(resp.Header.Get("X-OAuth-Scopes"), ",") {
		if s = strings.TrimSpace(s); s != "" {
			id.Scopes = append(id.Scopes, s)
		}
	}
	if exp := resp.Header.Get("GitHub-Authentication-Token-Expiration"); exp != "" {
		for _, layout := range []string{"2006-01-02 15:04:05 MST", "2006-01-02 15:04:05 -0700", time.RFC3339} {
			if t, err := time.Parse(layout, exp); err == nil {
				id.Expires = t
				break
			}
		}
	}
	return id, nil
}

// Search finds repositories by name, most starred first.
func (p *Provider) Search(ctx context.Context, q string, limit int) ([]provider.RepoInfo, error) {
	var v struct {
		Items []struct {
			FullName    string    `json:"full_name"`
			Description string    `json:"description"`
			Stars       int       `json:"stargazers_count"`
			Archived    bool      `json:"archived"`
			Pushed      time.Time `json:"pushed_at"`
		} `json:"items"`
	}
	u := p.api + "/search/repositories?sort=stars&order=desc&per_page=" + strconv.Itoa(limit) + "&q=" + url.QueryEscape(q+" in:name,description")
	if err := p.h.JSON(ctx, u, &v); err != nil {
		return nil, err
	}
	var out []provider.RepoInfo
	for _, it := range v.Items {
		out = append(out, provider.RepoInfo{Path: it.FullName, Description: it.Description, Stars: it.Stars, Archived: it.Archived, Updated: it.Pushed})
	}
	return out, nil
}

// Advisories lists the repository's published security advisories.
func (p *Provider) Advisories(ctx context.Context, r provider.Repo) ([]provider.Advisory, error) {
	var v []struct {
		GHSA     string `json:"ghsa_id"`
		CVE      string `json:"cve_id"`
		Summary  string `json:"summary"`
		Severity string `json:"severity"`
		URL      string `json:"html_url"`
		Vulns    []struct {
			Range   string `json:"vulnerable_version_range"`
			Patched string `json:"patched_versions"`
		} `json:"vulnerabilities"`
	}
	if err := p.h.JSON(ctx, p.repoURL(r, "/security-advisories?state=published&per_page=100"), &v); err != nil {
		return nil, err
	}
	var out []provider.Advisory
	for _, a := range v {
		adv := provider.Advisory{ID: a.GHSA, Summary: a.Summary, Severity: a.Severity, URL: a.URL}
		if a.CVE != "" {
			adv.ID += " / " + a.CVE
		}
		for _, x := range a.Vulns {
			if x.Range != "" {
				adv.Vulnerable = append(adv.Vulnerable, x.Range)
			}
			if x.Patched != "" {
				adv.Patched = append(adv.Patched, x.Patched)
			}
		}
		out = append(out, adv)
	}
	return out, nil
}
