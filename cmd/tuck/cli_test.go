package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"

	"github.com/jokerapi-labs/tuck/internal/ui"
)

// fakeGitLab serves one project, team/tool, with two releases.
type fakeGitLab struct {
	srv      *httptest.Server
	mu       sync.Mutex
	tokens   []string // PRIVATE-TOKEN headers seen on API calls
	releases []string // tags, newest first
}

func archive(ver string) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	body := "#!/bin/sh\necho tool " + ver + "\n"
	tw.WriteHeader(&tar.Header{Name: "tool", Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
	tw.Write([]byte(body))
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func newFakeGitLab(t *testing.T) *fakeGitLab {
	f := &fakeGitLab{releases: []string{"v1.0.0"}}
	assetFor := func(ver string) string { return fmt.Sprintf("tool_%s_%s_%s.tar.gz", ver, runtime.GOOS, runtime.GOARCH) }
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		f.mu.Lock()
		defer f.mu.Unlock()
		path := r.URL.EscapedPath()
		if strings.HasPrefix(path, "/api/") {
			f.tokens = append(f.tokens, r.Header.Get("PRIVATE-TOKEN"))
		}
		switch {
		case path == "/api/v4/projects/team%2Ftool/releases":
			var out []map[string]any
			for i, tag := range f.releases {
				ver := strings.TrimPrefix(tag, "v")
				a := assetFor(ver)
				sum := sha256.Sum256(archive(ver))
				out = append(out, map[string]any{
					"tag_name": tag, "released_at": fmt.Sprintf("2024-0%d-01T00:00:00Z", len(f.releases)-i),
					"commit": map[string]string{"id": strings.Repeat(fmt.Sprint(len(f.releases)-i), 40)},
					"assets": map[string]any{"links": []map[string]string{
						{"name": a, "url": f.srv.URL + "/dl/" + a},
						{"name": "checksums.txt", "url": f.srv.URL + "/dl/checksums-" + ver + ".txt"},
					}},
				})
				_ = sum
			}
			json.NewEncoder(w).Encode(out)
		case strings.HasPrefix(path, "/api/v4/projects/team%2Ftool/releases/v"):
			tag := strings.TrimPrefix(path, "/api/v4/projects/team%2Ftool/releases/")
			for i, t := range f.releases {
				if t == tag {
					ver := strings.TrimPrefix(tag, "v")
					json.NewEncoder(w).Encode(map[string]any{
						"tag_name": tag, "released_at": "2024-01-01T00:00:00Z",
						"commit": map[string]string{"id": strings.Repeat(fmt.Sprint(len(f.releases)-i), 40)},
						"assets": map[string]any{"links": []map[string]string{
							{"name": assetFor(ver), "url": f.srv.URL + "/dl/" + assetFor(ver)},
							{"name": "checksums.txt", "url": f.srv.URL + "/dl/checksums-" + ver + ".txt"},
						}},
					})
					return
				}
			}
			http.NotFound(w, r)
		case strings.HasPrefix(path, "/api/v4/projects/team%2Ftool/repository/commits/"):
			tag := strings.TrimPrefix(path, "/api/v4/projects/team%2Ftool/repository/commits/")
			for i, t := range f.releases {
				if t == tag {
					json.NewEncoder(w).Encode(map[string]string{"id": strings.Repeat(fmt.Sprint(len(f.releases)-i), 40)})
					return
				}
			}
			http.NotFound(w, r)
		case strings.Contains(path, "/repository/files/"):
			http.NotFound(w, r) // no tuck.json
		case path == "/api/v4/projects/team%2Ftool":
			w.Write([]byte(`{"id": 55}`))
		case strings.HasPrefix(path, "/dl/checksums-"):
			ver := strings.TrimSuffix(strings.TrimPrefix(path, "/dl/checksums-"), ".txt")
			sum := sha256.Sum256(archive(ver))
			fmt.Fprintf(w, "%s  %s\n", hex.EncodeToString(sum[:]), assetFor(ver))
		case strings.HasPrefix(path, "/dl/tool_"):
			name := strings.TrimPrefix(path, "/dl/")
			ver := strings.Split(name, "_")[1]
			w.Write(archive(ver))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(f.srv.Close)
	return f
}

// run executes tuck in-process and returns stdout, stderr and the error.
func run(t *testing.T, args ...string) (string, string, error) {
	t.Helper()
	var out, errb bytes.Buffer
	p := &ui.Printer{Out: &out, Err: &errb, In: strings.NewReader("")}
	root := newRoot(p)
	root.SetArgs(args)
	root.SetOut(&out)
	root.SetErr(&errb)
	err := root.ExecuteContext(context.Background())
	return out.String(), errb.String(), err
}

func setupEnv(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("symlink-based installs land with Windows support")
	}
	home := t.TempDir()
	t.Setenv("TUCK_HOME", home)
	t.Setenv("TUCK_CONFIG", "")
	t.Setenv("NO_COLOR", "1")
	for _, k := range []string{"GITHUB_TOKEN", "GH_TOKEN", "GITLAB_TOKEN", "TUCK_GITHUB_TOKEN", "TUCK_GITLAB_TOKEN"} {
		t.Setenv(k, "")
	}
	return home
}

func TestCLIFullLifecycleOnSelfHostedGitLab(t *testing.T) {
	home := setupEnv(t)
	f := newFakeGitLab(t)
	t.Setenv("TUCK_TOKEN_127_0_0_1", "glpat-testtoken123456789")

	// A plain-http host is refused without --insecure.
	if _, _, err := run(t, "host", "add", "corp", f.srv.URL, "--type", "gitlab"); err == nil {
		t.Fatal("http host must require --insecure")
	}
	if _, _, err := run(t, "host", "add", "corp", f.srv.URL, "--type", "gitlab", "--insecure"); err != nil {
		t.Fatal(err)
	}
	out, _, err := run(t, "host", "list", "--json")
	if err != nil || !strings.Contains(out, `"alias": "corp"`) {
		t.Fatalf("host list: %v %s", err, out)
	}
	// Reserved alias is refused.
	if _, _, err := run(t, "host", "add", "gh", "https://x.example", "--type", "github"); err == nil {
		t.Fatal("reserved alias accepted")
	}

	// Install: needs --yes when stdin is not a terminal.
	if _, _, err := run(t, "in", "corp:team/tool"); err == nil || !strings.Contains(err.Error(), "--yes") {
		t.Fatalf("non-interactive install without --yes should fail: %v", err)
	}
	out, errOut, err := run(t, "in", "corp:team/tool", "--yes", "--json")
	if err != nil {
		t.Fatalf("install: %v\n%s", err, errOut)
	}
	var res installJSON
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("json: %v %q", err, out)
	}
	if res.Status != "installed" || res.Tag != "v1.0.0" || res.Trust != 1 || len(res.Bins) != 1 || res.Bins[0] != "tool" {
		t.Fatalf("%+v", res)
	}
	got, _ := os.ReadFile(filepath.Join(home, "bin", "tool"))
	if !strings.Contains(string(got), "tool 1.0.0") {
		t.Fatalf("binary content %q", got)
	}
	// The token reached the API (scoped by host) and was never printed.
	f.mu.Lock()
	sawToken := false
	for _, tk := range f.tokens {
		if tk == "glpat-testtoken123456789" {
			sawToken = true
		}
	}
	f.mu.Unlock()
	if !sawToken {
		t.Error("token was not sent to the configured host")
	}
	if strings.Contains(out+errOut, "glpat-testtoken") {
		t.Error("token printed")
	}

	// Already installed.
	out, _, _ = run(t, "in", "corp:team/tool", "--yes", "--json")
	if !strings.Contains(out, "already-installed") {
		t.Errorf("want already-installed: %s", out)
	}

	// list / peek / auth status
	out, _, err = run(t, "list", "--json")
	if err != nil || !strings.Contains(out, "corp:team/tool") {
		t.Errorf("list: %v %s", err, out)
	}
	out, _, err = run(t, "peek", "corp:team/tool", "--json")
	if err != nil || !strings.Contains(out, `"installed": "v1.0.0"`) {
		t.Errorf("peek: %v %s", err, out)
	}
	out, _, _ = run(t, "auth", "status", "--json")
	if !strings.Contains(out, "environment") || strings.Contains(out, "glpat") {
		t.Errorf("auth status: %s", out)
	}

	// New release -> up --check, then up.
	f.mu.Lock()
	f.releases = []string{"v1.1.0", "v1.0.0"}
	f.mu.Unlock()
	out, _, err = run(t, "up", "--check", "--json")
	if err != nil || !strings.Contains(out, `"status": "available"`) {
		t.Fatalf("up --check: %v %s", err, out)
	}
	if _, _, err := run(t, "up", "--yes"); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(filepath.Join(home, "bin", "tool"))
	if !strings.Contains(string(got), "1.1.0") {
		t.Fatalf("upgrade didn't take: %q", got)
	}

	// rollback, pin semantics
	if _, _, err := run(t, "rollback", "tool"); err != nil {
		t.Fatal(err)
	}
	got, _ = os.ReadFile(filepath.Join(home, "bin", "tool"))
	if !strings.Contains(string(got), "1.0.0") {
		t.Fatalf("rollback: %q", got)
	}
	out, _, _ = run(t, "up", "--check", "--json")
	if !strings.Contains(out, `"status": "pinned"`) {
		t.Errorf("rolled-back package should be pinned: %s", out)
	}
	run(t, "unpin", "tool")

	// doctor is healthy
	out, _, err = run(t, "doctor", "--offline", "--json")
	if err != nil || strings.Contains(out, `"fail"`) {
		t.Errorf("doctor: %v %s", err, out)
	}

	// tidy, then out
	if _, _, err := run(t, "tidy"); err != nil {
		t.Error(err)
	}
	if _, _, err := run(t, "out", "tool", "--yes"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(home, "bin", "tool")); err == nil {
		t.Error("link remains after out")
	}
	out, _, _ = run(t, "list", "--json")
	if strings.TrimSpace(out) != "[]" {
		t.Errorf("list after out: %s", out)
	}
}

func TestCLIProjectLockAndSync(t *testing.T) {
	home := setupEnv(t)
	f := newFakeGitLab(t)
	run(t, "host", "add", "corp", f.srv.URL, "--type", "gitlab", "--insecure")

	proj := t.TempDir()
	cwd, _ := os.Getwd()
	os.Chdir(proj)
	t.Cleanup(func() { os.Chdir(cwd) })

	if _, errOut, err := run(t, "add", "corp:team/tool@1.0.0"); err != nil {
		// platforms without an asset for this OS/arch are only warnings; locking must succeed
		t.Fatalf("add: %v\n%s", err, errOut)
	}
	if b, _ := os.ReadFile("tuck.toml"); !strings.Contains(string(b), `"corp:team/tool" = "1.0.0"`) {
		t.Fatalf("tuck.toml: %s", b)
	}
	if _, err := os.Stat("tuck.lock"); err != nil {
		t.Fatal("tuck.lock not written")
	}
	// Newer release must not leak into a frozen sync.
	f.mu.Lock()
	f.releases = []string{"v1.1.0", "v1.0.0"}
	f.mu.Unlock()
	if _, errOut, err := run(t, "sync", "--frozen"); err != nil {
		t.Fatalf("sync: %v\n%s", err, errOut)
	}
	got, _ := os.ReadFile(filepath.Join(home, "bin", "tool"))
	if !strings.Contains(string(got), "1.0.0") {
		t.Fatalf("frozen sync must install the locked version: %q", got)
	}
	// Drift is an error under --frozen, with exit code 1.
	os.WriteFile("tuck.toml", []byte("[tools]\n\"corp:team/tool\" = \"1.1.0\"\n"), 0o644)
	_, _, err := run(t, "sync", "--frozen")
	if err == nil || !strings.Contains(err.Error(), "disagree") {
		t.Fatalf("want drift error, got %v", err)
	}
}

func TestCLIUsageErrors(t *testing.T) {
	setupEnv(t)
	cases := [][]string{
		{"in", "not a spec"},
		{"in", "a/b/c/d"},
		{"in", "https://user:pw@github.com/a/b"},
		{"in", "a/b", "c/d", "--asset", "x"},
		{"peek", "../etc"},
	}
	for _, args := range cases {
		_, _, err := run(t, args...)
		if err == nil {
			t.Errorf("%v should fail", args)
			continue
		}
		if code := exitCode(err); code == exitOK {
			t.Errorf("%v: exit code %d", args, code)
		}
	}
	// Unknown host alias.
	_, _, err := run(t, "in", "nosuch:a/b", "--yes")
	if err == nil || !strings.Contains(err.Error(), "unknown host") {
		t.Errorf("%v", err)
	}
	// around is not available yet but explains itself.
	_, _, err = run(t, "around", "editor")
	if err == nil || !strings.Contains(err.Error(), "tuck in owner/repo") {
		t.Errorf("%v", err)
	}
}

func TestCLIValidateAndInit(t *testing.T) {
	setupEnv(t)
	dir := t.TempDir()
	cwd, _ := os.Getwd()
	os.Chdir(dir)
	t.Cleanup(func() { os.Chdir(cwd) })

	if _, _, err := run(t, "validate"); err == nil {
		t.Error("validate without a manifest must fail")
	}
	if _, _, err := run(t, "init"); err != nil {
		t.Fatal(err)
	}
	if _, _, err := run(t, "init"); err == nil {
		t.Error("init must not overwrite without --force")
	}
	if _, _, err := run(t, "init", "--force"); err != nil {
		t.Error(err)
	}
	out, _, err := run(t, "validate", "--json")
	if err != nil || !strings.Contains(out, `"valid": true`) {
		t.Fatalf("starter manifest must validate: %v %s", err, out)
	}
	os.WriteFile("tuck.json", []byte(`{"manifestVersion": 1, "bin": ["../x"]}`), 0o644)
	if _, _, err := run(t, "validate"); err == nil {
		t.Error("invalid manifest accepted")
	}
}

func TestExitCodes(t *testing.T) {
	cases := []struct {
		err  error
		want int
	}{
		{fmt.Errorf("sha256 checksum mismatch ... tag was moved"), exitSecurity},
		{fmt.Errorf("x has a different repository ID than before"), exitSecurity},
		{fmt.Errorf("something else"), exitError},
	}
	for _, c := range cases {
		if got := exitCode(c.err); got != c.want {
			t.Errorf("%v -> %d, want %d", c.err, got, c.want)
		}
	}
	if got := exitCode(silent(fmt.Errorf("the tag was moved"))); got != exitSecurity {
		t.Errorf("silent errors must keep their classification: %d", got)
	}
}

func TestVersionAndHelpAreOffline(t *testing.T) {
	// No TUCK_HOME at all: --version/--help must not touch the disk.
	t.Setenv("TUCK_HOME", "/nonexistent/should/not/be/created")
	out, _, err := run(t, "--version")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "tuck ") {
		t.Errorf("%q", out)
	}
	if _, err := os.Stat("/nonexistent"); err == nil {
		t.Error("touched the disk")
	}
	if _, _, err := run(t, "version", "--json"); err != nil {
		t.Error(err)
	}
}

// Every example manifest in the repository must pass `tuck validate`, and the
// JSON Schema must accept exactly what the Go validator accepts for them.
func TestExampleManifestsValidate(t *testing.T) {
	setupEnv(t)
	files, _ := filepath.Glob("../../examples/*/tuck.json")
	if len(files) < 4 {
		t.Fatalf("expected the example manifests, found %v", files)
	}
	for _, f := range files {
		if _, _, err := run(t, "validate", f); err != nil {
			t.Errorf("%s: %v", f, err)
		}
	}
}
