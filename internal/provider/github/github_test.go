package github

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jokerapi-labs/tuck/internal/provider"
)

var repo = provider.Repo{Host: "https://github.com", Path: "o/r"}

func newTest(t *testing.T, token string, h http.HandlerFunc) (*Provider, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := srv.Client()
	c.CheckRedirect = provider.RedirectPolicy
	return newWithAPI(srv.URL, "github.example", token, "tuck-test", c), srv
}

func TestReleasesFiltersDraftsAndSorts(t *testing.T) {
	p, _ := newTest(t, "", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/repos/o/r/releases" {
			t.Errorf("path %s", r.URL.Path)
		}
		json.NewEncoder(w).Encode([]map[string]any{
			{"tag_name": "v1", "published_at": "2024-01-01T00:00:00Z", "assets": []map[string]any{{"name": "a.tgz", "size": 5, "url": "api-url", "browser_download_url": "dl-url", "digest": "sha256:abc"}}},
			{"tag_name": "v3-draft", "draft": true, "published_at": "2024-03-01T00:00:00Z"},
			{"tag_name": "v2", "prerelease": true, "published_at": "2024-02-01T00:00:00Z"},
		})
	})
	rels, err := p.Releases(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if len(rels) != 2 || rels[0].Tag != "v2" || rels[1].Tag != "v1" {
		t.Fatalf("got %+v", rels)
	}
	if !rels[0].Prerelease {
		t.Error("prerelease flag lost")
	}
	a := rels[1].Assets[0]
	if a.Name != "a.tgz" || a.URL != "dl-url" || a.API != "api-url" || a.Size != 5 || a.Digest != "sha256:abc" {
		t.Errorf("asset mapping wrong: %+v", a)
	}
}

func TestErrorMapping(t *testing.T) {
	cases := []struct {
		name   string
		status int
		hdr    map[string]string
		check  func(error) bool
	}{
		{"404", 404, nil, func(e error) bool { return errors.Is(e, provider.ErrNotFound) }},
		{"401", 401, nil, func(e error) bool { return errors.Is(e, provider.ErrUnauthorized) }},
		{"403 forbidden", 403, nil, func(e error) bool { return errors.Is(e, provider.ErrUnauthorized) }},
		{"403 rate limit", 403, map[string]string{"X-RateLimit-Remaining": "0", "X-RateLimit-Reset": "4102444800"}, func(e error) bool {
			var rl *provider.RateLimitError
			return errors.As(e, &rl) && !rl.Reset.IsZero()
		}},
		{"429", 429, nil, func(e error) bool { var rl *provider.RateLimitError; return errors.As(e, &rl) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			p, _ := newTest(t, "", func(w http.ResponseWriter, r *http.Request) {
				for k, v := range c.hdr {
					w.Header().Set(k, v)
				}
				w.WriteHeader(c.status)
			})
			_, err := p.Latest(context.Background(), repo)
			if !c.check(err) {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestTokenOnlyGoesToTrustedHosts(t *testing.T) {
	var sawOther string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawOther = r.Header.Get("Authorization")
		io.WriteString(w, "payload")
	}))
	defer other.Close()

	var sawAPI string
	p, srv := newTest(t, "sekret-token", func(w http.ResponseWriter, r *http.Request) {
		sawAPI = r.Header.Get("Authorization")
		if strings.HasPrefix(r.URL.Path, "/asset") {
			http.Redirect(w, r, other.URL+"/blob", http.StatusFound) // like GitHub's CDN redirect
			return
		}
		io.WriteString(w, "{}")
	})
	if _, err := p.Latest(context.Background(), repo); err != nil {
		t.Fatal(err)
	}
	if sawAPI != "Bearer sekret-token" {
		t.Errorf("API call should be authenticated, got %q", sawAPI)
	}
	rc, err := p.Open(context.Background(), repo, provider.Asset{Name: "x", API: srv.URL + "/asset/1", URL: "unused"})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(rc)
	rc.Close()
	if string(b) != "payload" {
		t.Fatalf("body %q", b)
	}
	if sawOther != "" {
		t.Errorf("token leaked to another host: %q", sawOther)
	}
}

func TestOpenAnonymousUsesBrowserURL(t *testing.T) {
	var gotAuth, gotPath string
	p, srv := newTest(t, "", func(w http.ResponseWriter, r *http.Request) {
		gotAuth, gotPath = r.Header.Get("Authorization"), r.URL.Path
		io.WriteString(w, "ok")
	})
	rc, err := p.Open(context.Background(), repo, provider.Asset{URL: srv.URL + "/public/file", API: srv.URL + "/api/file"})
	if err != nil {
		t.Fatal(err)
	}
	rc.Close()
	if gotPath != "/public/file" || gotAuth != "" {
		t.Errorf("path=%q auth=%q", gotPath, gotAuth)
	}
}

func TestErrorsDoNotContainTokens(t *testing.T) {
	p, srv := newTest(t, "ghp_abcdefghijklmnopqrstuvwxyz0123456789", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
	})
	_, err := p.Latest(context.Background(), repo)
	if err == nil || strings.Contains(err.Error(), "ghp_") {
		t.Fatalf("err=%v", err)
	}
	srv.Close()
	_, err = p.Latest(context.Background(), repo) // connection refused
	if err == nil || strings.Contains(err.Error(), "ghp_") {
		t.Fatalf("transport error leaked token: %v", err)
	}
}

func TestResolveCommitAndRepoID(t *testing.T) {
	sha := strings.Repeat("a", 40)
	p, _ := newTest(t, "tok", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.HasPrefix(r.URL.Path, "/repos/o/r/commits/"):
			if r.Header.Get("Accept") != "application/vnd.github.sha" {
				t.Errorf("accept %q", r.Header.Get("Accept"))
			}
			io.WriteString(w, sha)
		case r.URL.Path == "/repos/o/r":
			io.WriteString(w, `{"id": 1234}`)
		}
	})
	got, err := p.ResolveCommit(context.Background(), repo, "v1")
	if err != nil || got != sha {
		t.Fatalf("%q %v", got, err)
	}
	id, err := p.RepoID(context.Background(), repo)
	if err != nil || id != "1234" {
		t.Fatalf("%q %v", id, err)
	}
}

func TestNewAPIBase(t *testing.T) {
	p, err := New("https://github.com", "", "ua", nil)
	if err != nil || p.api != "https://api.github.com" {
		t.Errorf("%v %v", p, err)
	}
	p, err = New("https://ghe.corp.example/", "", "ua", nil)
	if err != nil || p.api != "https://ghe.corp.example/api/v3" {
		t.Errorf("GHES API base wrong: %v %v", p, err)
	}
	if _, err := New("not a url", "", "ua", nil); err == nil {
		t.Error("expected error")
	}
}
