package install

import (
	"os"
	"path/filepath"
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

func TestFindBins(t *testing.T) {
	t.Run("named after repo", func(t *testing.T) {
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
		d := t.TempDir()
		write(t, d, "ripgrep-15/rg", "x", 0o755)
		write(t, d, "ripgrep-15/complete/_rg", "x", 0o644)
		b, err := FindBins(d, "ripgrep", nil, "linux")
		if err != nil || len(b) != 1 || b[0].Name != "rg" {
			t.Fatalf("%v %v", b, err)
		}
	})
	t.Run("raw platform-suffixed binary takes repo name", func(t *testing.T) {
		d := t.TempDir()
		write(t, d, "jq-linux-amd64", "x", 0o755)
		b, err := FindBins(d, "jq", nil, "linux")
		if err != nil || b[0].Name != "jq" {
			t.Fatalf("%v %v", b, err)
		}
	})
	t.Run("several unrelated executables is an error", func(t *testing.T) {
		d := t.TempDir()
		write(t, d, "a", "x", 0o755)
		write(t, d, "b", "x", 0o755)
		_, err := FindBins(d, "tool", nil, "linux")
		if err == nil || !strings.Contains(err.Error(), "--bin") {
			t.Fatalf("%v", err)
		}
	})
	t.Run("explicit bins", func(t *testing.T) {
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
	p := config.Paths{Bin: filepath.Join(home, "bin")}
	target1 := filepath.Join(home, "v1")
	target2 := filepath.Join(home, "v2")
	os.WriteFile(target1, []byte("1"), 0o755)
	os.WriteFile(target2, []byte("2"), 0o755)

	l := NewLinker(p)
	if err := l.Link("tool", target1); err != nil {
		t.Fatal(err)
	}
	l2 := NewLinker(p)
	if err := l2.Link("tool", target2); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.Readlink(filepath.Join(p.Bin, "tool")); got != target2 {
		t.Fatalf("link %q", got)
	}
	l2.Rollback()
	if got, _ := os.Readlink(filepath.Join(p.Bin, "tool")); got != target1 {
		t.Fatalf("rollback should restore previous target, got %q", got)
	}
	l.Rollback()
	if _, err := os.Lstat(filepath.Join(p.Bin, "tool")); err == nil {
		t.Error("rollback of a fresh link should remove it")
	}

	// Never clobber a real file.
	os.MkdirAll(p.Bin, 0o755)
	os.WriteFile(filepath.Join(p.Bin, "mine"), []byte("precious"), 0o755)
	if err := NewLinker(p).Link("mine", target1); err == nil {
		t.Error("must refuse to overwrite a regular file")
	}
	if b, _ := os.ReadFile(filepath.Join(p.Bin, "mine")); string(b) != "precious" {
		t.Error("regular file was damaged")
	}
	if err := Unlink(p, "mine"); err == nil {
		t.Error("Unlink must refuse non-symlinks")
	}
	for _, bad := range []string{"", ".", "..", "a/b", `a\b`} {
		if err := NewLinker(p).Link(bad, target1); err == nil {
			t.Errorf("name %q must be rejected", bad)
		}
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
