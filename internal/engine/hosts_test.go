package engine

import (
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jokerapi-labs/tuck/internal/auth"
	"github.com/jokerapi-labs/tuck/internal/config"
	"github.com/jokerapi-labs/tuck/internal/project"
	"github.com/jokerapi-labs/tuck/internal/provider"
)

// tokenSpy records which token each host's provider was built with.
func tokenSpy(e *Engine, f *fakeHost) map[string]string {
	seen := map[string]string{}
	e.NewProvider = func(h config.Host, tok string) (provider.Provider, error) {
		seen[h.URL] = tok
		return f, nil
	}
	return seen
}

func TestBareSpecFollowsDefaultHostAndOverride(t *testing.T) {
	f := newHost()
	e := newTestEngine(t, f)
	t.Setenv(config.DefaultHostEnv, "")
	e.Cfg.Hosts["ghe"] = config.Host{Type: "github", URL: "https://ghe.corp.example"}
	ctx := context.Background()

	tg, _ := e.ResolveTarget(ctx, mustSpec(t, "team/tool"))
	if tg.Host.URL != "https://github.com" {
		t.Errorf("builtin default: %s", tg.Host.URL)
	}
	e.Cfg.DefaultHost = "ghe"
	if tg, _ = e.ResolveTarget(ctx, mustSpec(t, "team/tool")); tg.Label != "ghe:team/tool" {
		t.Errorf("config default: %s", tg.Label)
	}
	t.Setenv(config.DefaultHostEnv, "gl")
	if tg, _ = e.ResolveTarget(ctx, mustSpec(t, "team/tool")); tg.Label != "gl:team/tool" {
		t.Errorf("env default: %s", tg.Label)
	}
	e.Override = &HostOverride{Alias: "ghe"}
	if tg, _ = e.ResolveTarget(ctx, mustSpec(t, "team/tool")); tg.Label != "ghe:team/tool" {
		t.Errorf("--host alias: %s", tg.Label)
	}
	// --host never changes a spec that already names its host.
	if tg, _ = e.ResolveTarget(ctx, mustSpec(t, "gl:team/tool")); tg.Host.URL != "https://gitlab.com" {
		t.Errorf("--host leaked into a prefixed spec: %s", tg.Host.URL)
	}
	e.Override = &HostOverride{Host: config.Host{Type: "gitea", URL: "https://git.oneoff.example/"}}
	if tg, _ = e.ResolveTarget(ctx, mustSpec(t, "team/tool")); tg.Host.URL != "https://git.oneoff.example" || tg.Alias != "" || tg.Host.Type != "gitea" {
		t.Errorf("--host URL: %+v", tg)
	}
	e.Override = &HostOverride{Host: config.Host{URL: "http://plain.example"}}
	if _, err := e.ResolveTarget(ctx, mustSpec(t, "team/tool")); err == nil || !strings.Contains(err.Error(), "http://") {
		t.Errorf("one-off http must be refused: %v", err)
	}
}

func TestDetectType(t *testing.T) {
	cases := map[string]http.HandlerFunc{
		"gitea": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v1/version" {
				w.Write([]byte(`{"version":"1.22.0"}`))
				return
			}
			http.NotFound(w, r)
		},
		"github": func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("X-GitHub-Request-Id", "abc")
			w.WriteHeader(401)
		},
		"gitlab": func(w http.ResponseWriter, r *http.Request) {
			if r.URL.Path == "/api/v4/version" {
				w.WriteHeader(401)
				w.Write([]byte(`{"message":"401 Unauthorized"}`))
				return
			}
			http.NotFound(w, r)
		},
	}
	for want, h := range cases {
		var sawAuth bool
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "" || r.Header.Get("Private-Token") != "" {
				sawAuth = true
			}
			h(w, r)
		}))
		e := newTestEngine(t, newHost())
		e.HTTP = srv.Client()
		got, err := e.DetectType(context.Background(), srv.URL)
		if err != nil || got != want {
			t.Errorf("%s: got %q %v", want, got, err)
		}
		if sawAuth {
			t.Errorf("%s: detection sent credentials", want)
		}
		srv.Close()
	}
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	e := newTestEngine(t, newHost())
	e.HTTP = srv.Client()
	if _, err := e.DetectType(context.Background(), srv.URL); err == nil || !strings.Contains(err.Error(), "--host-type") {
		t.Errorf("undetectable host should ask for --host-type: %v", err)
	}
}

// A personal and a work alias for github.com use their own tokens, and a URL
// spec uses the default alias's.
func TestPerAliasCredentials(t *testing.T) {
	f := newHost()
	e := newTestEngine(t, f)
	t.Setenv(config.DefaultHostEnv, "")
	seen := tokenSpy(e, f)
	env := map[string]string{"WORK_GH": "work-token"}
	store := memStore{auth.AliasAccount("gh", "https://github.com"): "personal-token"}
	e.Auth = &auth.Manager{Store: store, Env: func(k string) string { return env[k] }}
	e.Cfg.Hosts["work"] = config.Host{Type: "github", URL: "https://github.com", TokenEnv: "WORK_GH"}
	ctx := context.Background()

	e.ResolveTarget(ctx, mustSpec(t, "gh:me/dotfiles-tool"))
	if seen["https://github.com"] != "personal-token" {
		t.Errorf("gh: %q", seen["https://github.com"])
	}
	tg, _ := e.ResolveTarget(ctx, mustSpec(t, "work:corp/internal"))
	if seen["https://github.com"] != "work-token" || tg.CredSource != "env WORK_GH" {
		t.Errorf("work: %q from %s", seen["https://github.com"], tg.CredSource)
	}
	e.Cfg.DefaultHost = "work"
	if tg, _ = e.ResolveTarget(ctx, mustSpec(t, "https://github.com/corp/internal")); tg.Alias != "work" {
		t.Errorf("URL spec should use the default alias: %s", tg.Alias)
	}
}

// Upgrades use the host recorded at install time. Re-pointing the alias at a
// different host must neither move the package nor hand it the alias's token.
func TestPackageTargetIgnoresRepointedAlias(t *testing.T) {
	f := newHost()
	f.addRelease(t, "v1.0.0", true, "tool")
	e := newTestEngine(t, f)
	seen := tokenSpy(e, f)
	e.Cfg.Hosts["work"] = config.Host{Type: "github", URL: "https://ghe.corp.example"}
	pkg, err := installSpec(t, e, "work:team/tool", PlanOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Alias != "work" || pkg.HostURL != "https://ghe.corp.example" {
		t.Fatalf("state: %+v", pkg)
	}
	e.Cfg.Hosts["work"] = config.Host{Type: "github", URL: "https://evil.example", TokenEnv: "EVIL"}
	e.Auth = &auth.Manager{Store: memStore{}, Env: func(k string) string {
		if k == "EVIL" {
			return "would-leak"
		}
		return ""
	}}
	tg, err := e.PackageTarget(*pkg)
	if err != nil {
		t.Fatal(err)
	}
	if tg.Host.URL != "https://ghe.corp.example" || tg.Alias == "work" {
		t.Errorf("package moved with its alias: %+v", tg)
	}
	for u, tok := range seen {
		if tok == "would-leak" {
			t.Errorf("token for the re-pointed alias reached %s", u)
		}
	}
	res, err := e.CheckUpdates(context.Background(), nil)
	if err != nil || len(res) != 1 || res[0].Err != nil {
		t.Fatalf("upgrade check after alias change: %+v %v", res, err)
	}
}

func projectEngine(t *testing.T, f *fakeHost, pf *project.File) *Engine {
	t.Helper()
	e := newTestEngine(t, f)
	sc, err := e.Cfg.ProjectScope(pf.ConfigHosts(), pf.DefaultHost)
	if err != nil {
		t.Fatal(err)
	}
	e.Scope = sc
	return e
}

func TestProjectResolutionIsPortable(t *testing.T) {
	f := newHost()
	f.addRelease(t, "v1.0.0", true, "tool")
	t.Setenv(config.DefaultHostEnv, "gl")
	pf := &project.File{Tools: map[string]string{"owner/tool": "latest"}, Platforms: []string{"darwin-arm64"}}
	e := projectEngine(t, f, pf)
	e.Cfg.DefaultHost = "gl"
	e.Override = &HostOverride{Alias: "gl"}
	tg, err := e.ResolveTarget(context.Background(), mustSpec(t, "owner/tool"))
	if err != nil || tg.Host.URL != "https://github.com" {
		t.Errorf("project bare spec must ignore the user's default and --host: %s %v", tg.Host.URL, err)
	}

	// A tool that only resolves through a personal alias cannot be locked.
	e.Cfg.Hosts["mine"] = config.Host{Type: "github", URL: "https://ghe.mine.example"}
	pf.Tools = map[string]string{"mine:team/tool": "latest"}
	lockPath := filepath.Join(t.TempDir(), "tuck.lock")
	if _, err := e.Lock(context.Background(), pf, lockPath, LockOpts{}); err == nil {
		t.Error("lock must refuse an undeclared personal alias")
	}
	// Declared in tuck.toml, it locks and records the exact host.
	pf.Hosts = map[string]project.HostDef{"mine": {Type: "github", URL: "https://ghe.mine.example"}}
	e = projectEngine(t, f, pf)
	if _, err := e.Lock(context.Background(), pf, lockPath, LockOpts{}); err != nil {
		t.Fatal(err)
	}
	lock, _ := project.LoadLock(lockPath)
	tl := lock.Tools["ghe.mine.example/team/tool"]
	if tl.Host != "https://ghe.mine.example" || tl.Type != "github" || tl.Path != "team/tool" {
		t.Fatalf("lock must record the host: %+v", tl)
	}
	if probs := e.CheckLock(context.Background(), pf, lock); len(probs) != 0 {
		t.Errorf("fresh lock: %v", probs)
	}
	// If tuck.toml later points the alias elsewhere, the lock no longer matches.
	pf.Hosts["mine"] = project.HostDef{Type: "github", URL: "https://other.example"}
	e = projectEngine(t, f, pf)
	if probs := e.CheckLock(context.Background(), pf, lock); len(probs) != 1 || !strings.Contains(probs[0].Reason, "resolves it to") {
		t.Errorf("host change not detected: %v", probs)
	}
	if r := e.Sync(context.Background(), lock, nil, ExecOpts{}); len(r) != 1 || r[0].Err == nil {
		t.Errorf("sync must refuse a lock whose host no longer matches: %+v", r)
	}
}

// A project file can declare hosts but never borrow a user's alias token for
// a different URL, nor pick up ambient tokens for other hosts.
func TestProjectHostCannotBorrowCredentials(t *testing.T) {
	f := newHost()
	cfg := &config.Config{Hosts: map[string]config.Host{"work": {Type: "github", URL: "https://ghe.corp.example"}}}
	if _, err := cfg.ProjectScope(map[string]config.Host{"work": {Type: "github", URL: "https://attacker.example"}}, ""); err == nil {
		t.Fatal("conflicting alias must be rejected")
	}
	pf := &project.File{Hosts: map[string]project.HostDef{"evil": {Type: "github", URL: "https://attacker.example"}}}
	e := projectEngine(t, f, pf)
	seen := tokenSpy(e, f)
	e.Auth = &auth.Manager{
		Store: memStore{auth.AliasAccount("work", "https://ghe.corp.example"): "corp-secret"},
		Env: func(k string) string {
			return map[string]string{"GH_TOKEN": "gh-secret", "TUCK_TOKEN_GHE_CORP_EXAMPLE": "corp-env"}[k]
		},
	}
	if _, err := e.ResolveTarget(context.Background(), mustSpec(t, "evil:x/y")); err != nil {
		t.Fatal(err)
	}
	if tok := seen["https://attacker.example"]; tok != "" {
		t.Errorf("attacker host received %q", tok)
	}
}

func TestPlainHTTPAssetRefused(t *testing.T) {
	f := newHost()
	f.addRelease(t, "v1.0.0", true, "tool")
	for i := range f.releases[0].Assets {
		f.releases[0].Assets[i].URL = strings.Replace(f.releases[0].Assets[i].URL, "https://", "http://", 1)
	}
	e := newTestEngine(t, f)
	_, err := installSpec(t, e, "owner/tool", PlanOpts{})
	if err == nil || !strings.Contains(err.Error(), "non-https") {
		t.Fatalf("http asset must be refused: %v", err)
	}
	if len(f.opened) != 0 {
		t.Errorf("opened %v over http", f.opened)
	}
}
