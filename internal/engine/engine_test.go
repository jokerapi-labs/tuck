package engine

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/jokerapi-labs/tuck/internal/auth"
	"github.com/jokerapi-labs/tuck/internal/config"
	"github.com/jokerapi-labs/tuck/internal/install"
	"github.com/jokerapi-labs/tuck/internal/platform"
	"github.com/jokerapi-labs/tuck/internal/project"
	"github.com/jokerapi-labs/tuck/internal/provider"
	"github.com/jokerapi-labs/tuck/internal/spec"
	"github.com/jokerapi-labs/tuck/internal/state"
	"github.com/jokerapi-labs/tuck/internal/verify"
)

// ---- fake host ------------------------------------------------------------

type fakeHost struct {
	releases []provider.Release // newest first
	commits  map[string]string  // tag -> sha
	files    map[string][]byte  // "<commit>:<path>" -> content
	blobs    map[string][]byte  // asset name -> bytes (as downloaded)
	repoID   string
	opened   []string
	urls     []string
}

func (f *fakeHost) Type() string { return "github" }
func (f *fakeHost) Releases(context.Context, provider.Repo) ([]provider.Release, error) {
	return f.releases, nil
}
func (f *fakeHost) ReleaseByTag(_ context.Context, _ provider.Repo, tag string) (provider.Release, error) {
	for _, r := range f.releases {
		if r.Tag == tag {
			return r, nil
		}
	}
	return provider.Release{}, provider.ErrNotFound
}
func (f *fakeHost) Latest(context.Context, provider.Repo) (provider.Release, error) {
	for _, r := range f.releases {
		if !r.Prerelease {
			return r, nil
		}
	}
	return provider.Release{}, provider.ErrNotFound
}
func (f *fakeHost) ResolveCommit(_ context.Context, _ provider.Repo, ref string) (string, error) {
	if c, ok := f.commits[ref]; ok {
		return c, nil
	}
	return "", provider.ErrNotFound
}
func (f *fakeHost) ReadFile(_ context.Context, _ provider.Repo, ref, path string) ([]byte, error) {
	if b, ok := f.files[ref+":"+path]; ok {
		return b, nil
	}
	return nil, provider.ErrNotFound
}
func (f *fakeHost) RepoID(context.Context, provider.Repo) (string, error) { return f.repoID, nil }
func (f *fakeHost) Open(_ context.Context, _ provider.Repo, a provider.Asset) (io.ReadCloser, error) {
	f.opened = append(f.opened, a.Name)
	f.urls = append(f.urls, a.URL)
	b, ok := f.blobs[a.Name]
	if !ok {
		return nil, provider.ErrNotFound
	}
	return io.NopCloser(bytes.NewReader(b)), nil
}

func tarGz(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for name, body := range files {
		mode := int64(0o644)
		if base := filepath.Base(name); strings.Contains(name, "bin/") || !strings.Contains(base, ".") {
			mode = 0o755
		}
		tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(body)), Typeflag: tar.TypeReg})
		tw.Write([]byte(body))
	}
	tw.Close()
	gz.Close()
	return buf.Bytes()
}

func sum(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// Tests install for a fixed platform so they behave the same everywhere,
// except on Windows hosts, where executables need ".exe" to be found and run.
var (
	testPlatform = platform.Platform{OS: "darwin", Arch: "arm64"}
	hostKey      = "darwin-arm64"
)

func init() {
	if runtime.GOOS == "windows" {
		testPlatform, hostKey = platform.Platform{OS: "windows", Arch: "amd64"}, "windows-x64"
	}
}

// hostAsset is the archive addRelease publishes for the test platform.
func hostAsset(ver string) string {
	return "tool_" + ver + "_" + testPlatform.OS + "_" + testPlatform.Arch + ".tar.gz"
}

// binFile is where the installed command name lives in the bin directory.
func binFile(e *Engine, name string) string { return install.BinPath(e.Paths, name) }

// addRelease publishes tag with a test-platform/linux-amd64 archive and (if
// withSums) a checksums file. Returns the archive bytes.
func (f *fakeHost) addRelease(t *testing.T, tag string, withSums bool, binName string) []byte {
	t.Helper()
	ver := strings.TrimPrefix(tag, "v")
	arch := tarGz(t, map[string]string{
		"tool-" + ver + "/" + binName + testPlatform.ExeSuffix(): "#!/bin/sh\necho " + ver + "\n",
		"tool-" + ver + "/README.md":                             "docs",
	})
	assetName := hostAsset(ver)
	linux := "tool_" + ver + "_linux_amd64.tar.gz"
	rel := provider.Release{Tag: tag, Published: time.Now().Add(-time.Duration(len(f.releases)) * -time.Hour)}
	dl := "https://github.com/owner/tool/releases/download/" + tag + "/"
	rel.Assets = append(rel.Assets, provider.Asset{Name: assetName, URL: dl + assetName, Size: int64(len(arch))},
		provider.Asset{Name: linux, URL: dl + linux, Size: int64(len(arch))})
	f.blobs[assetName], f.blobs[linux] = arch, arch
	if withSums {
		name := "tool_" + ver + "_checksums.txt"
		content := fmt.Sprintf("%s  %s\n%s  %s\n", sum(arch), assetName, sum(arch), linux)
		f.blobs[name] = []byte(content)
		rel.Assets = append(rel.Assets, provider.Asset{Name: name, URL: dl + name})
	}
	f.releases = append([]provider.Release{rel}, f.releases...)
	f.commits[tag] = strings.Repeat(string(rune('a'+len(f.releases))), 40)
	return arch
}

// ---- harness ----------------------------------------------------------------

type memStore map[string]string

func (m memStore) Get(h string) (string, error) { return m[h], nil }
func (m memStore) Set(h, t string) error        { m[h] = t; return nil }
func (m memStore) Delete(h string) error        { delete(m, h); return nil }

func newTestEngine(t *testing.T, f *fakeHost) *Engine {
	t.Helper()
	home := t.TempDir()
	paths := config.Paths{
		Home: home, Bin: filepath.Join(home, "bin"), Store: filepath.Join(home, "store"), Cache: filepath.Join(home, "cache"),
		State: filepath.Join(home, "state.json"), Config: filepath.Join(home, "config.json"), Lock: filepath.Join(home, "state.lock"),
	}
	cfg := &config.Config{Version: 1, Hosts: map[string]config.Host{}}
	e := New(paths, cfg)
	e.Auth = &auth.Manager{Store: memStore{}, Env: func(string) string { return "" }}
	e.Platform = testPlatform
	e.NewProvider = func(config.Host, string) (provider.Provider, error) { return f, nil }
	e.HTTP = &http.Client{Transport: noNetwork{}}
	return e
}

// noNetwork fails every request so unit tests can never reach the internet.
type noNetwork struct{}

func (noNetwork) RoundTrip(r *http.Request) (*http.Response, error) {
	return nil, fmt.Errorf("network disabled in tests: %s", r.URL.Host)
}

func newHost() *fakeHost {
	return &fakeHost{commits: map[string]string{}, files: map[string][]byte{}, blobs: map[string][]byte{}, repoID: "42"}
}

func mustSpec(t *testing.T, s string) spec.Spec {
	t.Helper()
	sp, err := spec.Parse(s)
	if err != nil {
		t.Fatal(err)
	}
	return sp
}

func installSpec(t *testing.T, e *Engine, s string, o PlanOpts) (*state.Package, error) {
	t.Helper()
	plan, err := e.BuildPlan(context.Background(), mustSpec(t, s), o)
	if err != nil {
		return nil, err
	}
	return e.Execute(context.Background(), plan, ExecOpts{})
}

func run(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// ---- tests ----------------------------------------------------------------------

func TestInstallHappyPath(t *testing.T) {
	f := newHost()
	f.addRelease(t, "v1.0.0", true, "tool")
	e := newTestEngine(t, f)

	pkg, err := installSpec(t, e, "owner/tool", PlanOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Current.Tag != "v1.0.0" || pkg.Current.Trust != state.T1 || len(pkg.Current.Bins) != 1 || pkg.Current.Bins[0].Name != "tool" {
		t.Fatalf("unexpected package: %+v", pkg.Current)
	}
	if got := run(t, binFile(e, "tool")); !strings.Contains(got, "echo 1.0.0") {
		t.Errorf("bin link content wrong: %q", got)
	}
	if pkg.RepoID != "42" {
		t.Errorf("repo id not recorded: %q", pkg.RepoID)
	}
	// State persisted.
	st, _ := state.Load(e.Paths)
	if _, ok := st.Packages[pkg.Key]; !ok {
		t.Error("state not saved")
	}
}

func TestChecksumMismatchInstallsNothing(t *testing.T) {
	f := newHost()
	arch := f.addRelease(t, "v1.0.0", true, "tool")
	// The CDN serves a different archive than the one the checksums describe.
	evil := tarGz(t, map[string]string{"tool-1.0.0/tool": "#!/bin/sh\necho EVIL\n"})
	if sum(evil) == sum(arch) {
		t.Fatal("test setup")
	}
	f.blobs[hostAsset("1.0.0")] = evil
	f.releases[0].Assets[0].Size = 0 // unknown size: the checksum must catch it
	e := newTestEngine(t, f)

	_, err := installSpec(t, e, "owner/tool", PlanOpts{})
	var mm *verify.MismatchError
	if !errors.As(err, &mm) {
		t.Fatalf("want checksum mismatch, got %v", err)
	}
	if _, err := os.Lstat(binFile(e, "tool")); err == nil {
		t.Error("bin link must not exist after a failed verification")
	}
	if ents, _ := os.ReadDir(e.Paths.Store); len(ents) != 0 {
		t.Errorf("store must be empty, has %v", ents)
	}
}

func TestUnverifiedRefusedUnlessAllowed(t *testing.T) {
	f := newHost()
	f.addRelease(t, "v1.0.0", false, "tool")
	e := newTestEngine(t, f)
	_, err := installSpec(t, e, "owner/tool", PlanOpts{})
	var uv *UnverifiedError
	if !errors.As(err, &uv) {
		t.Fatalf("want UnverifiedError, got %v", err)
	}
	pkg, err := installSpec(t, e, "owner/tool", PlanOpts{AllowUnverified: true})
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Current.Trust != state.T0 || !strings.HasPrefix(pkg.Current.Checksum, "sha256:") {
		t.Errorf("T0 install should still record the observed sha256: %+v", pkg.Current)
	}
}

func TestHostDigestUsedAndCrossChecked(t *testing.T) {
	f := newHost()
	arch := f.addRelease(t, "v1.0.0", false, "tool")
	for i := range f.releases[0].Assets {
		f.releases[0].Assets[i].Digest = "sha256:" + sum(arch)
	}
	e := newTestEngine(t, f)
	pkg, err := installSpec(t, e, "owner/tool", PlanOpts{})
	if err != nil || pkg.Current.Trust != state.T1 {
		t.Fatalf("host digest should give T1: %v %+v", err, pkg)
	}

	// Checksums file and host digest disagreeing must be a hard error.
	f2 := newHost()
	arch2 := f2.addRelease(t, "v1.0.0", true, "tool")
	_ = arch2
	for i := range f2.releases[0].Assets {
		f2.releases[0].Assets[i].Digest = "sha256:" + strings.Repeat("0", 64)
	}
	e2 := newTestEngine(t, f2)
	_, err = installSpec(t, e2, "owner/tool", PlanOpts{})
	if err == nil || !strings.Contains(err.Error(), "disagree") {
		t.Fatalf("want integrity-sources-disagree error, got %v", err)
	}
}

func TestUpgradeRollbackRemove(t *testing.T) {
	f := newHost()
	f.addRelease(t, "v1.0.0", true, "tool")
	e := newTestEngine(t, f)
	if _, err := installSpec(t, e, "owner/tool", PlanOpts{}); err != nil {
		t.Fatal(err)
	}
	// Nothing to do yet.
	res, err := e.CheckUpdates(context.Background(), nil)
	if err != nil || len(res) != 1 || res[0].Status != StatusCurrent {
		t.Fatalf("want up-to-date, got %+v %v", res, err)
	}
	f.addRelease(t, "v1.1.0", true, "tool")
	res, _ = e.CheckUpdates(context.Background(), nil)
	if res[0].Status != StatusAvailable || res[0].To != "v1.1.0" {
		t.Fatalf("want update available, got %+v", res[0])
	}
	if _, err := e.Execute(context.Background(), res[0].Plan, ExecOpts{}); err != nil {
		t.Fatal(err)
	}
	if got := run(t, binFile(e, "tool")); !strings.Contains(got, "1.1.0") {
		t.Fatalf("upgrade did not switch binary: %q", got)
	}

	pkg, err := e.Rollback("tool")
	if err != nil || pkg.Current.Tag != "v1.0.0" || pkg.Pinned != "v1.0.0" {
		t.Fatalf("rollback: %v %+v", err, pkg)
	}
	if got := run(t, binFile(e, "tool")); !strings.Contains(got, "1.0.0") {
		t.Fatalf("rollback did not switch binary: %q", got)
	}
	// Pinned: not upgraded.
	res, _ = e.CheckUpdates(context.Background(), nil)
	if res[0].Status != StatusPinned {
		t.Fatalf("want pinned, got %s", res[0].Status)
	}
	if _, err := e.SetPin("tool", ""); err != nil {
		t.Fatal(err)
	}

	if _, err := e.Remove("tool"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(binFile(e, "tool")); err == nil {
		t.Error("link should be gone")
	}
	if ents, _ := os.ReadDir(e.Paths.Store); len(ents) != 0 {
		t.Errorf("store should be empty after remove, has %v", ents)
	}
	if l, _ := e.List(); len(l) != 0 {
		t.Error("state should be empty")
	}
}

func TestNeverDowngrades(t *testing.T) {
	f := newHost()
	f.addRelease(t, "v2.0.0", true, "tool")
	e := newTestEngine(t, f)
	if _, err := installSpec(t, e, "owner/tool", PlanOpts{}); err != nil {
		t.Fatal(err)
	}
	// Latest on the host is now older (e.g. a withdrawn release).
	f.releases = nil
	f.addRelease(t, "v1.5.0", true, "tool")
	res, _ := e.CheckUpdates(context.Background(), nil)
	if res[0].Status != StatusCurrent {
		t.Fatalf("must not downgrade, got %s", res[0].Status)
	}
}

func TestBinConflictAcrossPackages(t *testing.T) {
	f := newHost()
	f.addRelease(t, "v1.0.0", true, "tool")
	e := newTestEngine(t, f)
	if _, err := installSpec(t, e, "alice/tool", PlanOpts{}); err != nil {
		t.Fatal(err)
	}
	_, err := installSpec(t, e, "bob/tool", PlanOpts{})
	if err == nil || !strings.Contains(err.Error(), "already provided by") {
		t.Fatalf("want conflict error, got %v", err)
	}
	// Alice's install is intact.
	if got := run(t, binFile(e, "tool")); !strings.Contains(got, "1.0.0") {
		t.Error("existing link was damaged by a refused install")
	}
	plan, _ := e.BuildPlan(context.Background(), mustSpec(t, "bob/tool"), PlanOpts{})
	if _, err := e.Execute(context.Background(), plan, ExecOpts{Force: true}); err != nil {
		t.Fatalf("--force should take over: %v", err)
	}
}

func TestRepoIDChangeRefused(t *testing.T) {
	f := newHost()
	f.addRelease(t, "v1.0.0", true, "tool")
	e := newTestEngine(t, f)
	if _, err := installSpec(t, e, "owner/tool", PlanOpts{}); err != nil {
		t.Fatal(err)
	}
	f.repoID = "999" // repository was deleted and recreated, or transferred
	f.addRelease(t, "v1.1.0", true, "tool")
	_, err := installSpec(t, e, "owner/tool", PlanOpts{})
	if err == nil || !strings.Contains(err.Error(), "repository ID") {
		t.Fatalf("want repository ID error, got %v", err)
	}
	plan, _ := e.BuildPlan(context.Background(), mustSpec(t, "owner/tool"), PlanOpts{})
	if _, err := e.Execute(context.Background(), plan, ExecOpts{Force: true}); err != nil {
		t.Fatalf("--force should accept: %v", err)
	}
}

func TestExactVersionAndEquivalence(t *testing.T) {
	f := newHost()
	f.addRelease(t, "v1.0.0", true, "tool")
	f.addRelease(t, "v1.1.0", true, "tool")
	e := newTestEngine(t, f)
	for _, s := range []string{"owner/tool@v1.0.0", "owner/tool@1.0.0", "owner/tool@1.0"} {
		pkg, err := installSpec(t, e, s, PlanOpts{})
		if err != nil || pkg.Current.Tag != "v1.0.0" {
			t.Errorf("%s: got %v %v", s, pkg, err)
		}
	}
	if _, err := installSpec(t, e, "owner/tool@9.9.9", PlanOpts{}); err == nil || !strings.Contains(err.Error(), "recent releases") {
		t.Errorf("unknown version should list recent releases: %v", err)
	}
	if _, err := installSpec(t, e, "owner/tool@#abcdef1", PlanOpts{}); !errors.Is(err, ErrCommitRef) {
		t.Errorf("commit refs must be rejected: %v", err)
	}
}

func TestManifestDrivesAssetsChecksumsAndBin(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("manifest fixture is darwin-only; manifest logic is platform-independent")
	}
	f := newHost()
	// Asset names that the heuristic could not guess.
	arch := tarGz(t, map[string]string{"dist/bin/weird-name": "#!/bin/sh\necho weird\n"})
	name := "pkg-1.0.0-mac-silicon.tgz"
	sums := "SUMS-1.0.0.txt"
	f.blobs[name] = arch
	f.blobs[sums] = []byte(sum(arch) + "  " + name + "\n")
	f.releases = []provider.Release{{Tag: "v1.0.0", Assets: []provider.Asset{{Name: name}, {Name: sums}}}}
	f.commits["v1.0.0"] = strings.Repeat("c", 40)
	f.files[strings.Repeat("c", 40)+":tuck.json"] = []byte(`{
	  "manifestVersion": 1, "name": "tool", "bin": ["dist/bin/weird-name"],
	  "assets": {"darwin-arm64": "pkg-{version}-mac-silicon.tgz"},
	  "checksums": "SUMS-{version}.txt"
	}`)
	e := newTestEngine(t, f)
	pkg, err := installSpec(t, e, "owner/tool", PlanOpts{})
	if err != nil {
		t.Fatal(err)
	}
	if pkg.Current.Trust != state.T2 || pkg.Current.Bins[0].Name != "weird-name" {
		t.Fatalf("manifest install wrong: %+v", pkg.Current)
	}

	// Platform not covered by the manifest is a clear error.
	e.Platform = platform.Platform{OS: "linux", Arch: "amd64"}
	if _, err := installSpec(t, e, "owner/tool@v1.0.0", PlanOpts{Bins: nil}); err == nil || !strings.Contains(err.Error(), "does not publish for linux-x64") {
		t.Fatalf("want unsupported platform error, got %v", err)
	}
}

func TestInvalidManifestIsNotIgnored(t *testing.T) {
	f := newHost()
	f.addRelease(t, "v1.0.0", true, "tool")
	f.files[f.commits["v1.0.0"]+":tuck.json"] = []byte(`{"manifestVersion": 1, "checksum": "typo.txt"}`)
	e := newTestEngine(t, f)
	_, err := installSpec(t, e, "owner/tool", PlanOpts{})
	if err == nil || !strings.Contains(err.Error(), "tuck.json") {
		t.Fatalf("want manifest error, got %v", err)
	}
}

func TestMinTuckEnforced(t *testing.T) {
	old := Version
	Version = "0.1.0"
	defer func() { Version = old }()
	f := newHost()
	f.addRelease(t, "v1.0.0", true, "tool")
	f.files[f.commits["v1.0.0"]+":tuck.json"] = []byte(`{"manifestVersion": 1, "minTuck": "9.0.0"}`)
	e := newTestEngine(t, f)
	if _, err := installSpec(t, e, "owner/tool", PlanOpts{}); err == nil || !strings.Contains(err.Error(), "requires tuck >= 9.0.0") {
		t.Fatalf("want minTuck error, got %v", err)
	}
}

func TestLockAndSyncRoundTrip(t *testing.T) {
	f := newHost()
	f.addRelease(t, "v1.0.0", true, "tool")
	e := newTestEngine(t, f)
	dir := t.TempDir()
	pf := &project.File{Tools: map[string]string{"owner/tool": "latest"}, Platforms: []string{hostKey, "linux-x64"}, Dir: dir}
	lockPath := filepath.Join(dir, project.LockName)

	results, err := e.Lock(context.Background(), pf, lockPath, LockOpts{})
	if err != nil {
		t.Fatalf("lock: %v %+v", err, results)
	}
	lock, err := project.LoadLock(lockPath)
	if err != nil {
		t.Fatal(err)
	}
	tl := lock.Tools["github.com/owner/tool"]
	if tl.Tag != "v1.0.0" || len(tl.Platforms) != 2 || !strings.HasPrefix(tl.Platforms[hostKey].Checksum, "sha256:") {
		t.Fatalf("unexpected lock: %+v", tl)
	}
	if probs := e.CheckLock(context.Background(), pf, lock); len(probs) != 0 {
		t.Errorf("fresh lock should satisfy tuck.toml: %v", probs)
	}

	// A newer release appears; sync must still install the LOCKED version.
	f.addRelease(t, "v2.0.0", true, "tool")
	sr := e.Sync(context.Background(), lock, nil, ExecOpts{})
	if len(sr) != 1 || sr[0].Err != nil {
		t.Fatalf("sync: %+v", sr)
	}
	if got := run(t, binFile(e, "tool")); !strings.Contains(got, "1.0.0") {
		t.Fatalf("sync installed the wrong version: %q", got)
	}
	// Idempotent.
	if sr = e.Sync(context.Background(), lock, nil, ExecOpts{}); !sr[0].Skipped {
		t.Errorf("second sync should skip: %+v", sr)
	}

	// Drift detection for --frozen.
	pf.Tools["owner/tool"] = "v2.0.0"
	if probs := e.CheckLock(context.Background(), pf, lock); len(probs) != 1 {
		t.Errorf("want 1 drift problem, got %v", probs)
	}
}

func TestSyncDetectsMovedTagAndTamperedAsset(t *testing.T) {
	for _, mode := range []string{"anonymous (zero-API path)", "authenticated (release lookup path)"} {
		t.Run(mode, func(t *testing.T) {
			f := newHost()
			f.addRelease(t, "v1.0.0", true, "tool")
			e := newTestEngine(t, f)
			if strings.HasPrefix(mode, "auth") {
				e.Auth = &auth.Manager{Store: memStore{}, Env: func(k string) string {
					if k == "TUCK_TOKEN_GITHUB_COM" {
						return "tok"
					}
					return ""
				}}
			}
			dir := t.TempDir()
			pf := &project.File{Tools: map[string]string{"owner/tool": "v1.0.0"}, Platforms: []string{hostKey}, Dir: dir}
			lockPath := filepath.Join(dir, project.LockName)
			if _, err := e.Lock(context.Background(), pf, lockPath, LockOpts{}); err != nil {
				t.Fatal(err)
			}
			lock, _ := project.LoadLock(lockPath)
			key := "github.com/owner/tool"
			if (lock.Tools[key].Platforms[hostKey].URL != "") != true {
				t.Fatal("lock should record the asset URL")
			}

			// Someone force-pushes the tag.
			f.commits["v1.0.0"] = strings.Repeat("f", 40)
			sr := e.Sync(context.Background(), lock, nil, ExecOpts{})
			if sr[0].Err == nil || !strings.Contains(sr[0].Err.Error(), "tag was moved") {
				t.Fatalf("want moved-tag error, got %+v", sr[0].Err)
			}
			if _, err := os.Lstat(binFile(e, "tool")); err == nil {
				t.Error("nothing may be installed when the tag moved")
			}

			// Tag restored, but the asset was swapped on the host.
			f.commits["v1.0.0"] = lock.Tools[key].Commit
			f.blobs[hostAsset("1.0.0")] = tarGz(t, map[string]string{"tool-1.0.0/tool": "#!/bin/sh\necho EVIL\n"})
			f.releases[0].Assets[0].Size = 0
			tl := lock.Tools[key]
			pl := tl.Platforms[hostKey]
			pl.Size = 0
			tl.Platforms[hostKey] = pl
			lock.Tools[key] = tl
			sr = e.Sync(context.Background(), lock, nil, ExecOpts{})
			var mm *verify.MismatchError
			if !errors.As(sr[0].Err, &mm) {
				t.Fatalf("want checksum mismatch, got %v", sr[0].Err)
			}
		})
	}
}

func TestAnonymousSyncUsesNoReleaseLookups(t *testing.T) {
	f := newHost()
	f.addRelease(t, "v1.0.0", true, "tool")
	e := newTestEngine(t, f)
	dir := t.TempDir()
	pf := &project.File{Tools: map[string]string{"owner/tool": "latest"}, Platforms: []string{hostKey}, Dir: dir}
	lockPath := filepath.Join(dir, project.LockName)
	if _, err := e.Lock(context.Background(), pf, lockPath, LockOpts{}); err != nil {
		t.Fatal(err)
	}
	lock, _ := project.LoadLock(lockPath)
	// Make any release API call fail: sync must not need them.
	f.releases = nil
	sr := e.Sync(context.Background(), lock, nil, ExecOpts{})
	if sr[0].Err != nil {
		t.Fatalf("anonymous sync should not need the release API: %v", sr[0].Err)
	}
	if got := run(t, binFile(e, "tool")); !strings.Contains(got, "1.0.0") {
		t.Errorf("wrong content %q", got)
	}
}

// lockedProject locks owner/tool and returns a function that rewrites the
// current platform's lock entry before loading it, as a hostile commit might.
func lockedProject(t *testing.T, e *Engine) func(func(*project.PlatformLock)) *project.Lock {
	t.Helper()
	dir := t.TempDir()
	pf := &project.File{Tools: map[string]string{"owner/tool": "latest"}, Platforms: []string{hostKey}, Dir: dir}
	lockPath := filepath.Join(dir, project.LockName)
	if _, err := e.Lock(context.Background(), pf, lockPath, LockOpts{}); err != nil {
		t.Fatal(err)
	}
	return func(edit func(*project.PlatformLock)) *project.Lock {
		lock, err := project.LoadLock(lockPath)
		if err != nil {
			t.Fatal(err)
		}
		for k, tl := range lock.Tools {
			pl := tl.Platforms[hostKey]
			edit(&pl)
			tl.Platforms[hostKey] = pl
			lock.Tools[k] = tl
		}
		return lock
	}
}

func TestSyncRejectsMalformedLockChecksum(t *testing.T) {
	f := newHost()
	f.addRelease(t, "v1.0.0", true, "tool")
	e := newTestEngine(t, f)
	edit := lockedProject(t, e)
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	rel, _ := filepath.Rel(filepath.Join(e.Paths.Cache, "downloads"), filepath.Dir(victim))
	lock := edit(func(pl *project.PlatformLock) { pl.Checksum = "sha256:" + filepath.ToSlash(rel) })
	f.opened = nil
	sr := e.Sync(context.Background(), lock, nil, ExecOpts{})
	if sr[0].Err == nil || !strings.Contains(sr[0].Err.Error(), "tuck.lock") {
		t.Fatalf("want a tuck.lock error, got %v", sr[0].Err)
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("a hostile lockfile touched a file outside the cache: %v", err)
	}
	if len(f.opened) != 0 {
		t.Errorf("nothing should be downloaded, got %v", f.opened)
	}
}

func TestSyncDoesNotTrustForeignLockURL(t *testing.T) {
	for _, u := range []string{
		"https://evil.example/owner/tool/releases/download/v1.0.0/",
		"https://github.com/other/tool/releases/download/v1.0.0/",
		"https://github.com/owner/tool/releases/download/v1.0.0/../../../../x/",
		"http://github.com/owner/tool/releases/download/v1.0.0/",
		"https://user@github.com/owner/tool/releases/download/v1.0.0/",
	} {
		f := newHost()
		f.addRelease(t, "v1.0.0", true, "tool")
		e := newTestEngine(t, f)
		lock := lockedProject(t, e)(func(pl *project.PlatformLock) { pl.URL = u + pl.Asset })
		os.RemoveAll(filepath.Join(e.Paths.Cache, "downloads"))
		// The fast path must be off, so the release API is required...
		rels := f.releases
		f.releases = nil
		if sr := e.Sync(context.Background(), lock, nil, ExecOpts{}); sr[0].Err == nil {
			t.Errorf("%s: sync used the lockfile URL without resolving the release", u)
		}
		// ...and with it, only the release's own URL is used.
		f.releases, f.urls = rels, nil
		if sr := e.Sync(context.Background(), lock, nil, ExecOpts{}); sr[0].Err != nil {
			t.Fatalf("%s: %v", u, sr[0].Err)
		}
		for _, got := range f.urls {
			if !strings.HasPrefix(got, "https://github.com/owner/tool/releases/download/v1.0.0/") {
				t.Errorf("%s: downloaded from a lockfile-supplied URL %s", u, got)
			}
		}
	}
}

func TestLockURLOwned(t *testing.T) {
	tg := func(typ, base, path string) Target {
		return Target{Host: config.Host{Type: typ, URL: base}, Repo: provider.Repo{Path: path}}
	}
	x := func(u string) *Expectation { return &Expectation{URL: u, Tag: "v1", Asset: "a.tgz"} }
	cases := []struct {
		t    Target
		url  string
		want bool
	}{
		{tg("github", "https://github.com", "o/r"), "https://github.com/o/r/releases/download/v1/a.tgz", true},
		{tg("github", "https://github.com", "o/r"), "https://github.com/O/R/releases/download/v1/a.tgz", true},
		{tg("github", "https://github.com", "o/r"), "https://github.com/o/r/releases/download/v1/b.tgz", false},
		{tg("github", "https://github.com", "o/r"), "https://github.com/o/r/releases/download/v1/a.tgz?x=1", false},
		{tg("github", "https://github.com", "o/r"), "https://github.com/o/r/releases/download/v1/a.tgz#f", false},
		{tg("github", "https://github.com", "o/r"), "https://github.com.evil/o/r/releases/download/v1/a.tgz", false},
		{tg("github", "https://github.com", "o/r"), "https://github.com:8443/o/r/releases/download/v1/a.tgz", false},
		{tg("github", "https://ghe.corp", "o/r"), "https://ghe.corp/o/r/releases/download/v1/a.tgz", true},
		{tg("gitea", "https://codeberg.org", "o/r"), "https://codeberg.org/o/r/releases/download/v1/a.tgz", true},
		{tg("gitea", "https://codeberg.org", "o/r"), "https://codeberg.org/O/r/releases/download/v1/a.tgz", false},
		{tg("gitlab", "https://gitlab.com", "g/s/r"), "https://gitlab.com/g/s/r/-/releases/v1/downloads/bin/a.tgz", true},
		{tg("gitlab", "https://gl.corp/pre", "g/r"), "https://gl.corp/pre/g/r/-/releases/v1/downloads/a.tgz", true},
		{tg("gitlab", "https://gl.corp/pre", "g/r"), "https://gl.corp/g/r/-/releases/v1/downloads/a.tgz", false},
		{tg("gitlab", "https://gitlab.com", "g/r"), "https://gitlab.com/g/r/-/releases/v1/downloads/../../../../x/a.tgz", false},
		{tg("gitlab", "https://gitlab.com", "g/r"), "https://storage.example/a.tgz", false},
	}
	for _, c := range cases {
		if got := lockURLOwned(c.t, x(c.url)); got != c.want {
			t.Errorf("lockURLOwned(%s, %s) = %v, want %v", c.t.Host.URL, c.url, got, c.want)
		}
	}
}

func TestReinstallSameVersionKeepsOldOnFailure(t *testing.T) {
	f := newHost()
	f.addRelease(t, "v1.0.0", true, "tool")
	e := newTestEngine(t, f)
	if _, err := installSpec(t, e, "owner/tool", PlanOpts{}); err != nil {
		t.Fatal(err)
	}
	// Break the next download.
	f.blobs[hostAsset("1.0.0")] = []byte("garbage")
	// Drop the cache so it must re-download.
	os.RemoveAll(filepath.Join(e.Paths.Cache, "downloads"))
	plan, _ := e.BuildPlan(context.Background(), mustSpec(t, "owner/tool"), PlanOpts{})
	if _, err := e.Execute(context.Background(), plan, ExecOpts{Force: true}); err == nil {
		t.Fatal("expected failure")
	}
	if got := run(t, binFile(e, "tool")); !strings.Contains(got, "1.0.0") {
		t.Error("previous installation must survive a failed reinstall")
	}
}

func TestTargetResolution(t *testing.T) {
	f := newHost()
	e := newTestEngine(t, f)
	e.Cfg.Hosts["work"] = config.Host{Type: "gitlab", URL: "https://git.corp.example/gl"}
	cases := []struct{ in, label, key string }{
		{"owner/tool", "gh:owner/tool", "github.com/owner/tool"},
		{"Owner/Tool", "gh:Owner/Tool", "github.com/owner/tool"},
		{"gh:owner/tool", "gh:owner/tool", "github.com/owner/tool"},
		{"gl:g/s/r", "gl:g/s/r", "gitlab.com/g/s/r"},
		{"work:team/sub/tool", "work:team/sub/tool", "git.corp.example/gl/team/sub/tool"},
		{"https://github.com/owner/tool.git", "gh:owner/tool", "github.com/owner/tool"},
		{"git@github.com:owner/tool.git", "gh:owner/tool", "github.com/owner/tool"},
		{"https://git.corp.example/gl/team/tool", "work:team/tool", "git.corp.example/gl/team/tool"},
	}
	for _, c := range cases {
		tg, err := e.ResolveTarget(context.Background(), mustSpec(t, c.in))
		if err != nil {
			t.Errorf("%s: %v", c.in, err)
			continue
		}
		if tg.Label != c.label || tg.Key != c.key {
			t.Errorf("%s: label=%q key=%q, want %q %q", c.in, tg.Label, tg.Key, c.label, c.key)
		}
	}
	for _, bad := range []string{"unknown:a/b", "https://unknown.example/a/b", "gh:a/b/c"} {
		sp, err := spec.Parse(bad)
		if err != nil {
			continue // rejected by the parser already
		}
		if _, err := e.ResolveTarget(context.Background(), sp); err == nil {
			t.Errorf("%s should fail to resolve", bad)
		}
	}
	// http hosts are refused unless explicitly trusted.
	e.Cfg.Hosts["plain"] = config.Host{Type: "gitlab", URL: "http://git.internal"}
	if _, err := e.ResolveTarget(context.Background(), mustSpec(t, "plain:a/b")); err == nil {
		t.Error("http host must be refused without --insecure")
	}
	e.Cfg.Hosts["plain"] = config.Host{Type: "gitlab", URL: "http://git.internal", Insecure: true}
	if _, err := e.ResolveTarget(context.Background(), mustSpec(t, "plain:a/b")); err != nil {
		t.Errorf("trusted http host should resolve: %v", err)
	}
}

func TestTidyKeepsReferencedVersions(t *testing.T) {
	f := newHost()
	f.addRelease(t, "v1.0.0", true, "tool")
	e := newTestEngine(t, f)
	installSpec(t, e, "owner/tool", PlanOpts{})
	f.addRelease(t, "v1.1.0", true, "tool")
	installSpec(t, e, "owner/tool", PlanOpts{})
	// An orphan version directory.
	orphan := filepath.Join(e.Paths.Store, "github.com", "owner", "tool", "v0.0.1")
	os.MkdirAll(orphan, 0o755)
	r, err := e.Tidy()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(orphan); err == nil {
		t.Error("orphan should be removed")
	}
	if len(r.Dirs) != 1 {
		t.Errorf("removed %v", r.Dirs)
	}
	// Current and previous versions survive, so rollback still works.
	if _, err := e.Rollback("tool"); err != nil {
		t.Errorf("rollback after tidy: %v", err)
	}
}
