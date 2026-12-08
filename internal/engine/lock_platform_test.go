package engine

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jokerapi-labs/tuck/internal/project"
	"github.com/jokerapi-labs/tuck/internal/provider"
)

// linuxOnlyRelease publishes tag with only the given archives and a checksums
// file listing them. digests, if set, are the host-reported digests by asset.
func (f *fakeHost) linuxOnlyRelease(t *testing.T, tag string, names []string, digests map[string]string) {
	t.Helper()
	ver := strings.TrimPrefix(tag, "v")
	arch := tarGz(t, map[string]string{"tool-" + ver + "/tool": "#!/bin/sh\necho " + ver + "\n"})
	dl := "https://github.com/owner/tool/releases/download/" + tag + "/"
	rel := provider.Release{Tag: tag}
	var sums strings.Builder
	for _, n := range names {
		rel.Assets = append(rel.Assets, provider.Asset{Name: n, URL: dl + n, Size: int64(len(arch)), Digest: digests[n]})
		f.blobs[n] = arch
		fmt.Fprintf(&sums, "%s  %s\n", sum(arch), n)
	}
	f.blobs["checksums.txt"] = []byte(sums.String())
	rel.Assets = append(rel.Assets, provider.Asset{Name: "checksums.txt", URL: dl + "checksums.txt"})
	f.releases = append([]provider.Release{rel}, f.releases...)
	f.commits[tag] = strings.Repeat("c", 40)
}

func lockOnce(t *testing.T, e *Engine, platforms []string) (*project.Lock, []LockResult, error) {
	t.Helper()
	dir := t.TempDir()
	pf := &project.File{Tools: map[string]string{"owner/tool": "latest"}, Platforms: platforms, Dir: dir}
	path := filepath.Join(dir, project.LockName)
	res, err := e.Lock(context.Background(), pf, path, LockOpts{})
	if err != nil {
		return nil, res, err
	}
	lock, lerr := project.LoadLock(path)
	if lerr != nil {
		t.Fatal(lerr)
	}
	return lock, res, nil
}

// A tool that publishes nothing for the first platform in the list (macOS by
// default) must still lock for the platforms it does support. This used to
// fail whenever `tuck lock` ran for a Linux-only tool.
func TestLockToolWithoutAssetForFirstPlatform(t *testing.T) {
	f := newHost()
	f.linuxOnlyRelease(t, "v1.0.0", []string{"tool_1.0.0_linux_amd64.tar.gz", "tool_1.0.0_linux_arm64.tar.gz"}, nil)
	e := newTestEngine(t, f)

	lock, res, err := lockOnce(t, e, project.DefaultPlatforms)
	if err != nil {
		t.Fatalf("lock failed: %v %+v", err, res)
	}
	tl := lock.Tools["github.com/owner/tool"]
	if tl.Tag != "v1.0.0" || tl.Commit != strings.Repeat("c", 40) || tl.RepoID != "42" {
		t.Errorf("release identity not recorded: %+v", tl)
	}
	if len(tl.Platforms) != 2 || tl.Platforms["linux-x64"].Asset != "tool_1.0.0_linux_amd64.tar.gz" || tl.Platforms["linux-arm64"].Asset != "tool_1.0.0_linux_arm64.tar.gz" {
		t.Fatalf("want exactly the two linux platforms locked, got %+v", tl.Platforms)
	}
	warns := strings.Join(res[0].Warnings, "\n")
	for _, p := range []string{"darwin-arm64", "darwin-x64", "windows-x64"} {
		if !strings.Contains(warns, "no asset for "+p) {
			t.Errorf("missing skip warning for %s in %q", p, warns)
		}
	}
}

// No platform at all is an error that names the platforms tried.
func TestLockToolWithNoUsablePlatform(t *testing.T) {
	f := newHost()
	f.linuxOnlyRelease(t, "v1.0.0", []string{"tool_1.0.0_freebsd_amd64.tar.gz"}, nil)
	e := newTestEngine(t, f)
	_, _, err := lockOnce(t, e, []string{"darwin-arm64", "linux-x64"})
	if err == nil {
		t.Fatal("lock with no usable platform must fail")
	}
}

// Anything other than a missing asset must not silently drop a platform: a
// lock that skipped a platform for an integrity problem would leave teammates
// on that platform unable to sync, without anyone being told why.
func TestLockFailsOnIntegrityProblemForAnyPlatform(t *testing.T) {
	f := newHost()
	bad := "sha256:" + strings.Repeat("0", 64)
	f.linuxOnlyRelease(t, "v1.0.0",
		[]string{"tool_1.0.0_linux_amd64.tar.gz", "tool_1.0.0_linux_arm64.tar.gz"},
		map[string]string{"tool_1.0.0_linux_arm64.tar.gz": bad})
	e := newTestEngine(t, f)
	_, res, err := lockOnce(t, e, []string{"linux-x64", "linux-arm64"})
	if err == nil || !strings.Contains(err.Error(), "lock not written") {
		t.Fatalf("want lock failure, got %v", err)
	}
	if len(res) != 1 || res[0].Err == nil || !strings.Contains(res[0].Err.Error(), "disagree") || !strings.Contains(res[0].Err.Error(), "linux-arm64") {
		t.Fatalf("the failure must say which platform and why: %+v", res)
	}
}
