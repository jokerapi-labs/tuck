package gitlab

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

var repo = provider.Repo{Path: "group/sub/proj"}

func newTest(t *testing.T, token string, h http.HandlerFunc) (*Provider, *httptest.Server) {
	t.Helper()
	srv := httptest.NewServer(h)
	t.Cleanup(srv.Close)
	p, err := New(srv.URL+"/gitlab", token, "tuck-test", srv.Client())
	if err != nil {
		t.Fatal(err)
	}
	return p, srv
}

func TestProjectPathIsEncodedAndPrefixed(t *testing.T) {
	var raw string
	p, _ := newTest(t, "", func(w http.ResponseWriter, r *http.Request) {
		raw = r.URL.EscapedPath()
		json.NewEncoder(w).Encode([]any{})
	})
	if _, err := p.Releases(context.Background(), repo); err != nil {
		t.Fatal(err)
	}
	if raw != "/gitlab/api/v4/projects/group%2Fsub%2Fproj/releases" {
		t.Errorf("path = %q", raw)
	}
}

func TestReleasesMapAssetsAndUpcoming(t *testing.T) {
	p, _ := newTest(t, "", func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `[
		 {"tag_name":"v1","released_at":"2024-01-01T00:00:00Z","commit":{"id":"abc"},"assets":{"links":[{"name":"t.tgz","url":"u1","direct_asset_url":"d1"},{"name":"s.txt","url":"u2"}]}},
		 {"tag_name":"v2","released_at":"2024-02-01T00:00:00Z","upcoming_release":true,"assets":{"links":[]}}]`)
	})
	rels, err := p.Releases(context.Background(), repo)
	if err != nil || len(rels) != 2 {
		t.Fatalf("%v %v", rels, err)
	}
	if rels[0].Tag != "v2" || !rels[0].Prerelease {
		t.Errorf("upcoming should be a prerelease and sort first: %+v", rels[0])
	}
	v1 := rels[1]
	if v1.Commit != "abc" || v1.Assets[0].URL != "d1" || v1.Assets[1].URL != "u2" {
		t.Errorf("mapping wrong: %+v", v1)
	}
	latest, err := p.Latest(context.Background(), repo)
	if err != nil || latest.Tag != "v1" {
		t.Errorf("latest should skip upcoming: %+v %v", latest, err)
	}
}

func TestTokenScopedToHost(t *testing.T) {
	var sawOther string
	other := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		sawOther = r.Header.Get("PRIVATE-TOKEN")
		io.WriteString(w, "x")
	}))
	defer other.Close()
	var sawSelf string
	p, srv := newTest(t, "glpat-secretsecretsecret", func(w http.ResponseWriter, r *http.Request) {
		sawSelf = r.Header.Get("PRIVATE-TOKEN")
		io.WriteString(w, "[]")
	})
	if _, err := p.Releases(context.Background(), repo); err != nil || sawSelf != "glpat-secretsecretsecret" {
		t.Fatalf("self=%q err=%v", sawSelf, err)
	}
	rc, err := p.Open(context.Background(), repo, provider.Asset{URL: other.URL + "/file"})
	if err != nil {
		t.Fatal(err)
	}
	rc.Close()
	if sawOther != "" {
		t.Errorf("token sent to a foreign host: %q", sawOther)
	}
	_ = srv
}

func TestNotFoundAndUnauthorized(t *testing.T) {
	for status, want := range map[int]error{404: provider.ErrNotFound, 401: provider.ErrUnauthorized, 403: provider.ErrUnauthorized} {
		p, _ := newTest(t, "", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(status) })
		if _, err := p.Releases(context.Background(), repo); !errors.Is(err, want) {
			t.Errorf("status %d: %v", status, err)
		}
	}
}

func TestCommitFileAndID(t *testing.T) {
	sha := strings.Repeat("b", 40)
	p, _ := newTest(t, "tok", func(w http.ResponseWriter, r *http.Request) {
		switch {
		case strings.Contains(r.URL.EscapedPath(), "/repository/commits/"):
			json.NewEncoder(w).Encode(map[string]string{"id": sha})
		case strings.Contains(r.URL.EscapedPath(), "/repository/files/tuck.json/raw"):
			if r.URL.Query().Get("ref") != "v1" {
				t.Errorf("ref missing")
			}
			io.WriteString(w, "{}")
		default:
			io.WriteString(w, `{"id": 77}`)
		}
	})
	if got, err := p.ResolveCommit(context.Background(), repo, "v1"); err != nil || got != sha {
		t.Errorf("%q %v", got, err)
	}
	if b, err := p.ReadFile(context.Background(), repo, "v1", "tuck.json"); err != nil || string(b) != "{}" {
		t.Errorf("%q %v", b, err)
	}
	if id, err := p.RepoID(context.Background(), repo); err != nil || id != "77" {
		t.Errorf("%q %v", id, err)
	}
}
