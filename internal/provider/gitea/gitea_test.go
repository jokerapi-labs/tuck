package gitea

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jokerapi-labs/tuck/internal/provider"
)

var repo = provider.Repo{Path: "owner/tool"}

func newTest(t *testing.T, token string, h http.HandlerFunc) (*Provider, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	c := srv.Client()
	c.CheckRedirect = provider.RedirectPolicy
	p, err := New(srv.URL, token, "tuck-test", c)
	if err != nil {
		t.Fatal(err)
	}
	return p, srv
}

func TestReleasesSkipDraftsAndSort(t *testing.T) {
	var path, query string
	p, _ := newTest(t, "", func(w http.ResponseWriter, r *http.Request) {
		path, query = r.URL.Path, r.URL.RawQuery
		io.WriteString(w, `[
		 {"tag_name":"v1.0.0","published_at":"2024-01-01T00:00:00Z","assets":[{"name":"t_linux_amd64.tar.gz","size":10,"browser_download_url":"https://h/t"}]},
		 {"tag_name":"v2.0.0","published_at":"2024-03-01T00:00:00Z","draft":true},
		 {"tag_name":"v1.1.0-rc1","published_at":"2024-02-01T00:00:00Z","prerelease":true}]`)
	})
	rels, err := p.Releases(context.Background(), repo)
	if err != nil {
		t.Fatal(err)
	}
	if path != "/api/v1/repos/owner/tool/releases" || !strings.Contains(query, "limit=50") {
		t.Errorf("request %s?%s", path, query)
	}
	if len(rels) != 2 || rels[0].Tag != "v1.1.0-rc1" || !rels[0].Prerelease {
		t.Fatalf("drafts must be dropped and newest first: %+v", rels)
	}
	a := rels[1].Assets[0]
	if a.Name != "t_linux_amd64.tar.gz" || a.Size != 10 || a.URL != "https://h/t" {
		t.Errorf("asset mapping: %+v", a)
	}
}

func TestLatestRejectsPrerelease(t *testing.T) {
	p, _ := newTest(t, "", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"tag_name":"v2.0.0-rc1","prerelease":true}`)
	})
	if _, err := p.Latest(context.Background(), repo); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("prerelease must not be latest: %v", err)
	}
}

func TestTokenOnlyToOwnHost(t *testing.T) {
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Errorf("token sent to another host: %q", r.Header.Get("Authorization"))
		}
		io.WriteString(w, "binary")
	}))
	defer other.Close()
	var sawSelf string
	p, srv := newTest(t, "secret-gitea-token", func(w http.ResponseWriter, r *http.Request) {
		sawSelf = r.Header.Get("Authorization")
		if r.URL.Path == "/dl" {
			http.Redirect(w, r, other.URL+"/blob", http.StatusFound)
			return
		}
		io.WriteString(w, `{"id": 7}`)
	})
	if id, err := p.RepoID(context.Background(), repo); err != nil || id != "7" || sawSelf != "token secret-gitea-token" {
		t.Fatalf("own host: %q %v %q", id, err, sawSelf)
	}
	rc, err := p.Open(context.Background(), repo, provider.Asset{Name: "x", URL: srv.URL + "/dl"})
	if err != nil {
		t.Fatal(err)
	}
	rc.Close()
	// Asset links on a different host never receive the token.
	rc, err = p.Open(context.Background(), repo, provider.Asset{Name: "x", URL: other.URL + "/direct"})
	if err != nil {
		t.Fatal(err)
	}
	rc.Close()
}

func TestResolveCommitWithToken(t *testing.T) {
	sha := strings.Repeat("ab", 20)
	p, _ := newTest(t, "tok", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.EscapedPath() {
		case "/api/v1/repos/owner/tool/tags/v1.0.0":
			io.WriteString(w, `{"name":"v1.0.0","commit":{"sha":"`+sha+`"}}`)
		case "/api/v1/repos/owner/tool/tags/main":
			http.NotFound(w, r)
		case "/api/v1/repos/owner/tool/git/commits/main":
			io.WriteString(w, `{"sha":"`+strings.ToUpper(sha)+`"}`)
		default:
			http.NotFound(w, r)
		}
	})
	if got, err := p.ResolveCommit(context.Background(), repo, "v1.0.0"); err != nil || got != sha {
		t.Errorf("tag: %q %v", got, err)
	}
	if got, err := p.ResolveCommit(context.Background(), repo, "main"); err != nil || got != sha {
		t.Errorf("branch fallback: %q %v", got, err)
	}
}

func TestReadFileAndErrors(t *testing.T) {
	p, _ := newTest(t, "", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.EscapedPath() == "/api/v1/repos/owner/tool/raw/tuck.json" && r.URL.Query().Get("ref") == "abc" {
			io.WriteString(w, `{"manifestVersion":1}`)
			return
		}
		if strings.HasSuffix(r.URL.Path, "/private") {
			w.WriteHeader(401)
			return
		}
		http.NotFound(w, r)
	})
	if b, err := p.ReadFile(context.Background(), repo, "abc", "tuck.json"); err != nil || !strings.Contains(string(b), "manifestVersion") {
		t.Errorf("%s %v", b, err)
	}
	if _, err := p.ReadFile(context.Background(), repo, "abc", "nope"); !errors.Is(err, provider.ErrNotFound) {
		t.Errorf("want not found: %v", err)
	}
	if _, err := p.ReleaseByTag(context.Background(), provider.Repo{Path: "owner/private"}, "v1"); err == nil {
		t.Error("401 should be an error")
	}
}

func TestSearchAndWhoami(t *testing.T) {
	p, _ := newTest(t, "tok", func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/v1/repos/search":
			if r.URL.Query().Get("q") != "rip grep" {
				t.Errorf("query %q", r.URL.Query().Get("q"))
			}
			io.WriteString(w, `{"data":[{"full_name":"a/rg","description":"fast","stars_count":5}]}`)
		case "/api/v1/user":
			io.WriteString(w, `{"login":"me"}`)
		}
	})
	res, err := p.Search(context.Background(), "rip grep", 5)
	if err != nil || len(res) != 1 || res[0].Path != "a/rg" || res[0].Stars != 5 {
		t.Errorf("%+v %v", res, err)
	}
	if id, err := p.Whoami(context.Background()); err != nil || id.Login != "me" {
		t.Errorf("%+v %v", id, err)
	}
}
