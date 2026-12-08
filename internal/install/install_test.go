package install

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/jokerapi-labs/tuck/internal/config"
)

func write(t *testing.T, root, rel, body string, mode os.FileMode) {
	t.Helper()
	p := filepath.Join(root, rel)
	os.MkdirAll(filepath.Dir(p), 0o755)
	if err := os.WriteFile(p, []byte(body), mode); err != nil {
		t.Fatal(err)
	}
	os.Chmod(p, mode)
}

func TestStoreRelSanitizes(t *testing.T) {
	cases := map[string]string{"v1.2.3": "v1.2.3", "release/1.0": "release_1.0", "..": "_", ".": "_", "": "_", "a b": "a_b", "../x": ".._x"}
	for in, want := range cases {
		got := filepath.Base(StoreRel("github.com/o/r", in))
		if got != want {
			t.Errorf("tag %q -> %q, want %q", in, got, want)
		}
		if strings.Contains(StoreRel("github.com/o/r", in), "..") && in != "../x" {
			t.Errorf("traversal in %q", StoreRel("github.com/o/r", in))
		}
	}
	if rel := StoreRel("github.com/o/r", "../../etc"); strings.HasPrefix(rel, "..") || strings.Contains(rel, string(filepath.Separator)+".."+string(filepath.Separator)) {
		t.Errorf("tag escaped the store: %s", rel)
	}
}

// needExecBits skips tests that rely on Unix permission bits, which
// Windows file systems do not keep.
func needExecBits(t *testing.T) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("relies on Unix exec bits")
	}
}

func TestFindBins(t *testing.T) {
	t.Run("named after repo", func(t *testing.T) {
		needExecBits(t)
		d := t.TempDir()
		write(t, d, "tool-1.0/tool", "x", 0o755)
		write(t, d, "tool-1.0/helper", "x", 0o755)
		write(t, d, "tool-1.0/README.md", "x", 0o644)
		b, err := FindBins(d, "tool", nil, "linux")
		if err != nil || len(b) != 1 || b[0].Name != "tool" || b[0].Path != "tool-1.0/tool" {
			t.Fatalf("%v %v", b, err)
		}
	})
	t.Run("single exe with different name (ripgrep -> rg)", func(t *testing.T) {
		needExecBits(t)
		d := t.TempDir()
		write(t, d, "ripgrep-15/rg", "x", 0o755)
		write(t, d, "ripgrep-15/complete/_rg", "x", 0o644)
		b, err := FindBins(d, "ripgrep", nil, "linux")
		if err != nil || len(b) != 1 || b[0].Name != "rg" {
			t.Fatalf("%v %v", b, err)
		}
	})
	t.Run("raw platform-suffixed binary takes repo name", func(t *testing.T) {
		needExecBits(t)
		d := t.TempDir()
		write(t, d, "jq-linux-amd64", "x", 0o755)
		b, err := FindBins(d, "jq", nil, "linux")
		if err != nil || b[0].Name != "jq" {
			t.Fatalf("%v %v", b, err)
		}
	})
	t.Run("dot-separated platform suffix takes repo name", func(t *testing.T) {
		needExecBits(t)
		for file, want := range map[string]string{
			"direnv.darwin-arm64":                         "direnv",
			"mc.linux-amd64.RELEASE.2025-08-13T08-35-41Z": "mc",
			"sops-v3.9.0.darwin.arm64":                    "sops",
			"tool.sh":                                     "tool.sh", // a dot without a platform is a real name
			"tool.v2":                                     "tool.v2",
		} {
			d := t.TempDir()
			repo := strings.SplitN(strings.SplitN(file, ".", 2)[0], "-", 2)[0]
			write(t, d, file, "x", 0o755)
			b, err := FindBins(d, repo, nil, "linux")
			if err != nil || len(b) != 1 || b[0].Name != want {
				t.Errorf("%s: got %v %v; want %q", file, b, err, want)
			}
		}
	})
	t.Run("shared libraries are not commands (helix)", func(t *testing.T) {
		needExecBits(t)
		d := t.TempDir()
		write(t, d, "helix-25.07.1-aarch64-macos/hx", "x", 0o755)
		for _, lib := range []string{"ada.so", "adl.so", "agda.so"} {
			write(t, d, "helix-25.07.1-aarch64-macos/runtime/grammars/"+lib, "\x7fELF", 0o755)
		}
		write(t, d, "helix-25.07.1-aarch64-macos/lib/libfoo.so.1.2", "\x7fELF", 0o755)
		write(t, d, "helix-25.07.1-aarch64-macos/lib/libbar.dylib", "x", 0o755)
		b, err := FindBins(d, "helix", nil, "darwin")
		if err != nil || len(b) != 1 || b[0].Name != "hx" {
			t.Fatalf("%v %v", b, err)
		}
	})
	t.Run("lone binary not named after the repo loses its platform suffix", func(t *testing.T) {
		needExecBits(t)
		for file, want := range map[string]string{
			"shfmt_v3.15.0_darwin_arm64": "shfmt", // repo mvdan/sh
			"faas-cli-darwin-arm64":      "faas-cli",
			"tool-2-linux-amd64":         "tool",
			"rg":                         "rg",
			"my-tool":                    "my-tool", // no platform: name kept
			"tool-v2":                    "tool-v2",
			"darwin-arm64":               "darwin-arm64", // nothing would be left
		} {
			d := t.TempDir()
			write(t, d, file, "x", 0o755)
			b, err := FindBins(d, "unrelated", nil, "linux")
			if err != nil || len(b) != 1 || b[0].Name != want {
				t.Errorf("%s: got %v %v; want %q", file, b, err, want)
			}
		}
	})
	t.Run("the platform build wins over helper scripts (yq)", func(t *testing.T) {
		needExecBits(t)
		d := t.TempDir()
		write(t, d, "yq_darwin_arm64", "x", 0o755)
		write(t, d, "install-man-page.sh", "x", 0o755)
		b, err := FindBins(d, "yq", nil, "darwin")
		if err != nil || len(b) != 1 || b[0].Name != "yq" || b[0].Path != "yq_darwin_arm64" {
			t.Fatalf("%v %v", b, err)
		}
		// Two platform builds of the tool are still a question for the user.
		write(t, d, "yq_darwin_amd64", "x", 0o755)
		if _, err := FindBins(d, "yq", nil, "darwin"); err == nil {
			t.Fatal("two platform builds must not be guessed between")
		}
	})
	t.Run("several unrelated executables is an error", func(t *testing.T) {
		needExecBits(t)
		d := t.TempDir()
		write(t, d, "a", "x", 0o755)
		write(t, d, "b", "x", 0o755)
		_, err := FindBins(d, "tool", nil, "linux")
		if err == nil || !strings.Contains(err.Error(), "--bin") {
			t.Fatalf("%v", err)
		}
	})
	t.Run("explicit bins", func(t *testing.T) {
		needExecBits(t)
		d := t.TempDir()
		write(t, d, "dist/bin/one", "x", 0o755)
		write(t, d, "dist/bin/two", "x", 0o755)
		b, err := FindBins(d, "tool", []string{"one", "dist/bin/two"}, "linux")
		if err != nil || len(b) != 2 || b[0].Name != "one" || b[1].Name != "two" {
			t.Fatalf("%v %v", b, err)
		}
		if _, err := FindBins(d, "tool", []string{"nope"}, "linux"); err == nil {
			t.Error("missing explicit bin must fail")
		}
	})
	t.Run("ambiguous explicit name", func(t *testing.T) {
		needExecBits(t)
		d := t.TempDir()
		write(t, d, "x/tool", "x", 0o755)
		write(t, d, "y/tool", "x", 0o755)
		if _, err := FindBins(d, "tool", []string{"tool"}, "linux"); err == nil {
			t.Error("two matches must be refused")
		}
		if b, err := FindBins(d, "tool", []string{"x/tool"}, "linux"); err != nil || b[0].Path != "x/tool" {
			t.Errorf("path should disambiguate: %v %v", b, err)
		}
	})
	t.Run("exec bit lost (zip) falls back to ELF magic", func(t *testing.T) {
		d := t.TempDir()
		os.WriteFile(filepath.Join(d, "tool"), []byte{0x7f, 'E', 'L', 'F', 1, 2, 3}, 0o644)
		write(t, d, "notes.txt", "hello", 0o644)
		b, err := FindBins(d, "tool", nil, "linux")
		if err != nil || len(b) != 1 {
			t.Fatalf("%v %v", b, err)
		}
	})
	t.Run("none", func(t *testing.T) {
		d := t.TempDir()
		write(t, d, "README", "x", 0o644)
		if _, err := FindBins(d, "tool", nil, "linux"); err == nil {
			t.Error("expected error")
		}
	})
	t.Run("windows exe", func(t *testing.T) {
		d := t.TempDir()
		write(t, d, "tool.exe", "MZ", 0o644)
		b, err := FindBins(d, "tool", nil, "windows")
		if err != nil || b[0].Name != "tool" {
			t.Fatalf("%v %v", b, err)
		}
	})
	t.Run("symlinks are not executables", func(t *testing.T) {
		needExecBits(t)
		d := t.TempDir()
		write(t, d, "real", "x", 0o755)
		os.Symlink("real", filepath.Join(d, "link"))
		b, err := FindBins(d, "real", nil, "linux")
		if err != nil || len(b) != 1 || b[0].Path != "real" {
			t.Fatalf("%v %v", b, err)
		}
	})
}

func TestLinker(t *testing.T) {
	home := t.TempDir()
	p := config.Paths{Bin: filepath.Join(home, "bin"), Store: filepath.Join(home, "store")}
	os.MkdirAll(p.Store, 0o755)
	target1 := filepath.Join(p.Store, "v1")
	target2 := filepath.Join(p.Store, "v2")
	os.WriteFile(target1, []byte("1"), 0o755)
	os.WriteFile(target2, []byte("2"), 0o755)
	owned := func(string) bool { return true }

	l := NewLinker(p)
	if err := l.Link("tool", target1); err != nil {
		t.Fatal(err)
	}
	l.Commit()
	l2 := NewLinker(p)
	l2.Owned = owned
	if err := l2.Link("tool", target2); err != nil {
		t.Fatal(err)
	}
	if ok, why := LinkOK(p, "tool", target2); !ok {
		t.Fatalf("link: %s", why)
	}
	l2.Rollback()
	if ok, why := LinkOK(p, "tool", target1); !ok {
		t.Fatalf("rollback should restore the previous entry: %s", why)
	}
	l3 := NewLinker(p)
	l3.Owned = owned
	if err := l3.Link("tool", target2); err != nil {
		t.Fatal(err)
	}
	l3.Commit()
	if ok, _ := LinkOK(p, "tool", target2); !ok {
		t.Fatal("commit lost the new entry")
	}
	if err := Unlink(p, "tool", target2); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(BinPath(p, "tool")); err == nil {
		t.Error("unlink left the entry")
	}

	// Never clobber a file Tuck does not manage.
	os.MkdirAll(p.Bin, 0o755)
	mine := BinPath(p, "mine")
	os.WriteFile(mine, []byte("precious"), 0o755)
	if err := NewLinker(p).Link("mine", target1); err == nil {
		t.Error("must refuse to overwrite a file Tuck does not manage")
	}
	if b, _ := os.ReadFile(mine); string(b) != "precious" {
		t.Error("file was damaged")
	}
	if err := Unlink(p, "mine", target1); err == nil {
		t.Error("Unlink must refuse files Tuck does not manage")
	}
	for _, bad := range []string{"", ".", "..", "a/b", `a\b`, "-rf", ".hidden", "a:b", "x\x00"} {
		if err := NewLinker(p).Link(bad, target1); err == nil {
			t.Errorf("name %q must be rejected", bad)
		}
	}
	TidyBin(p)
	if ents, _ := os.ReadDir(p.Bin); len(ents) != 1 {
		t.Errorf("unexpected leftovers in bin: %v", ents)
	}
}

func TestUnixLinkOwnershipIsByStore(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows entries are files; ownership comes from state")
	}
	home := t.TempDir()
	p := config.Paths{Bin: filepath.Join(home, "bin"), Store: filepath.Join(home, "store")}
	os.MkdirAll(p.Bin, 0o755)
	os.MkdirAll(p.Store, 0o755)
	target := filepath.Join(p.Store, "t")
	os.WriteFile(target, []byte("x"), 0o755)
	// A symlink the user made to a system binary is not Tuck's.
	os.Symlink("/bin/sh", filepath.Join(p.Bin, "sh"))
	if err := NewLinker(p).Link("sh", target); err == nil {
		t.Error("replaced a symlink pointing outside the store")
	}
	if err := Unlink(p, "sh", ""); err == nil {
		t.Error("removed a symlink pointing outside the store")
	}
}

func TestCommitReplacesAndRestores(t *testing.T) {
	home := t.TempDir()
	p := config.Paths{Store: filepath.Join(home, "store")}
	staging, final, err := Stage(p, StoreRel("github.com/o/r", "v1"))
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(filepath.Join(staging, "f"), []byte("new"), 0o644)
	if err := Commit(staging, final); err != nil {
		t.Fatal(err)
	}
	staging2, _, _ := Stage(p, StoreRel("github.com/o/r", "v1"))
	os.WriteFile(filepath.Join(staging2, "f"), []byte("newer"), 0o644)
	if err := Commit(staging2, final); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(final, "f")); string(b) != "newer" {
		t.Errorf("replacement failed: %q", b)
	}
	if _, err := os.Stat(final + ".old"); err == nil {
		t.Error("old copy should be cleaned up")
	}
}
