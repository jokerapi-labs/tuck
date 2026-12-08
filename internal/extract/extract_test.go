package extract

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"encoding/binary"
	"errors"
	"hash/crc32"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/ulikunitz/xz"
)

type entry struct {
	name   string
	body   string
	mode   int64
	typ    byte
	target string
}

func makeTarGz(t *testing.T, entries []entry) string {
	t.Helper()
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	for _, e := range entries {
		typ := e.typ
		if typ == 0 {
			typ = tar.TypeReg
		}
		h := &tar.Header{Name: e.name, Mode: e.mode, Typeflag: typ, Linkname: e.target, Size: int64(len(e.body))}
		if typ != tar.TypeReg {
			h.Size = 0
		}
		if err := tw.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		if typ == tar.TypeReg {
			tw.Write([]byte(e.body))
		}
	}
	tw.Close()
	gz.Close()
	p := filepath.Join(t.TempDir(), "a.tar.gz")
	os.WriteFile(p, buf.Bytes(), 0o644)
	return p
}

func makeZip(t *testing.T, entries map[string]string) string {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for n, b := range entries {
		w, _ := zw.Create(n)
		w.Write([]byte(b))
	}
	zw.Close()
	p := filepath.Join(t.TempDir(), "a.zip")
	os.WriteFile(p, buf.Bytes(), 0o644)
	return p
}

func TestExtractTarGz(t *testing.T) {
	src := makeTarGz(t, []entry{
		{name: "tool-1.0/", typ: tar.TypeDir, mode: 0o755},
		{name: "tool-1.0/bin/tool", body: "#!/bin/sh\n", mode: 0o755},
		{name: "tool-1.0/README", body: "hi", mode: 0o600},
		{name: "tool-1.0/bin/alias", typ: tar.TypeSymlink, target: "tool"},
	})
	dest := t.TempDir()
	if err := Extract(src, "tool.tar.gz", dest, Limits{}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dest, "tool-1.0/bin/tool"))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o755 {
		t.Errorf("exec mode lost: %v", fi.Mode())
	}
	fi, _ = os.Stat(filepath.Join(dest, "tool-1.0/README"))
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o644 {
		t.Errorf("non-exec file should be 0644, got %v", fi.Mode().Perm())
	}
	if _, err := os.Readlink(filepath.Join(dest, "tool-1.0/bin/alias")); err != nil {
		t.Errorf("safe symlink should be kept: %v", err)
	}
}

func TestExtractRejectsHostileTar(t *testing.T) {
	tests := []struct {
		name    string
		entries []entry
	}{
		{"traversal", []entry{{name: "../evil", body: "x", mode: 0o644}}},
		{"nested traversal", []entry{{name: "a/../../evil", body: "x", mode: 0o644}}},
		{"absolute", []entry{{name: "/etc/evil", body: "x", mode: 0o644}}},
		{"windows drive", []entry{{name: "C:/evil", body: "x", mode: 0o644}}},
		{"backslash traversal", []entry{{name: `..\evil`, body: "x", mode: 0o644}}},
		{"symlink out", []entry{{name: "link", typ: tar.TypeSymlink, target: "../../etc"}}},
		{"symlink absolute", []entry{{name: "link", typ: tar.TypeSymlink, target: "/etc/passwd"}}},
		{"symlink then write through", []entry{
			{name: "d", typ: tar.TypeSymlink, target: "."},
			{name: "d/../x", body: "x", mode: 0o644},
		}},
		{"hardlink outside", []entry{{name: "h", typ: tar.TypeLink, target: "../secret"}}},
		{"hardlink absolute", []entry{{name: "h", typ: tar.TypeLink, target: "/etc/passwd"}}},
		{"device file", []entry{{name: "dev", typ: tar.TypeChar}}},
		{"fifo", []entry{{name: "pipe", typ: tar.TypeFifo}}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			parent := t.TempDir()
			dest := filepath.Join(parent, "dest")
			os.Mkdir(dest, 0o755)
			err := Extract(makeTarGz(t, tc.entries), "a.tar.gz", dest, Limits{})
			if !errors.Is(err, ErrUnsafe) {
				t.Fatalf("want ErrUnsafe, got %v", err)
			}
			// Nothing may have been written outside dest.
			ents, _ := os.ReadDir(parent)
			if len(ents) != 1 {
				t.Errorf("files escaped to parent: %v", ents)
			}
		})
	}
}

// Lexically each of these links stays inside the destination; on disk they
// do not, because "l2/.." is the parent of wherever l2 really points.
func TestSymlinkChainsCannotEscape(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("archive symlinks are skipped on Windows")
	}
	chain := []entry{
		{name: "l2", typ: tar.TypeSymlink, target: "."},
		{name: "l1", typ: tar.TypeSymlink, target: "l2/.."},
	}
	tests := map[string][]entry{
		"link resolves outside":          chain,
		"directory created through link": append(chain[:2:2], entry{name: "l1/made/x", body: "x", mode: 0o644}),
		"hard link read through link":    append(chain[:2:2], entry{name: "h", typ: tar.TypeLink, target: "l1/secret"}),
		"later entry retargets link": {
			{name: "l1", typ: tar.TypeSymlink, target: "x/.."},
			{name: "x", typ: tar.TypeSymlink, target: "."},
		},
		"hard link to a symlink": {
			{name: "s", typ: tar.TypeSymlink, target: "."},
			{name: "h", typ: tar.TypeLink, target: "s"},
		},
		"file inside a symlinked directory": {
			{name: "real/", typ: tar.TypeDir, mode: 0o755},
			{name: "alias", typ: tar.TypeSymlink, target: "real"},
			{name: "alias/x", body: "x", mode: 0o644},
		},
	}
	for name, entries := range tests {
		t.Run(name, func(t *testing.T) {
			parent := t.TempDir()
			dest := filepath.Join(parent, "dest")
			os.Mkdir(dest, 0o755)
			os.WriteFile(filepath.Join(parent, "secret"), []byte("s3cret"), 0o600)
			err := Extract(makeTarGz(t, entries), "a.tar.gz", dest, Limits{})
			if !errors.Is(err, ErrUnsafe) {
				t.Fatalf("want ErrUnsafe, got %v", err)
			}
			if ents, _ := os.ReadDir(parent); len(ents) != 2 {
				t.Errorf("files escaped to parent: %v", ents)
			}
			if b, _ := os.ReadFile(filepath.Join(dest, "h")); len(b) > 0 {
				t.Errorf("hard link copied %q from outside", b)
			}
		})
	}
}

func TestDanglingSymlinkIsDropped(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("archive symlinks are skipped on Windows")
	}
	dest := t.TempDir()
	src := makeTarGz(t, []entry{
		{name: "tool", body: "#!/bin/sh\n", mode: 0o755},
		{name: "gone", typ: tar.TypeSymlink, target: "missing"},
		{name: "ok", typ: tar.TypeSymlink, target: "tool"},
	})
	if err := Extract(src, "a.tar.gz", dest, Limits{}); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Lstat(filepath.Join(dest, "gone")); err == nil {
		t.Error("dangling link kept")
	}
	if _, err := os.Stat(filepath.Join(dest, "ok")); err != nil {
		t.Errorf("valid link dropped: %v", err)
	}
}

func TestSymlinkParentEscape(t *testing.T) {
	// A symlink to an inside directory is fine; writing via a symlink that was
	// swapped to point outside must be refused even if created separately.
	parent := t.TempDir()
	dest := filepath.Join(parent, "dest")
	os.Mkdir(dest, 0o755)
	outside := filepath.Join(parent, "outside")
	os.Mkdir(outside, 0o755)
	if err := os.Symlink(outside, filepath.Join(dest, "d")); err != nil {
		t.Skip("symlinks unavailable")
	}
	err := Extract(makeTarGz(t, []entry{{name: "d/file", body: "x", mode: 0o644}}), "a.tar.gz", dest, Limits{})
	if !errors.Is(err, ErrUnsafe) {
		t.Fatalf("want ErrUnsafe, got %v", err)
	}
	if _, err := os.Stat(filepath.Join(outside, "file")); err == nil {
		t.Fatal("wrote through symlink")
	}
}

func TestLimits(t *testing.T) {
	big := strings.Repeat("A", 1<<20)
	src := makeTarGz(t, []entry{{name: "big", body: big, mode: 0o644}})
	if err := Extract(src, "a.tar.gz", t.TempDir(), Limits{MaxTotalBytes: 1 << 19, MaxFileBytes: 1 << 30, MaxFiles: 10}); !errors.Is(err, ErrUnsafe) {
		t.Errorf("total limit not enforced: %v", err)
	}
	if err := Extract(src, "a.tar.gz", t.TempDir(), Limits{MaxTotalBytes: 1 << 30, MaxFileBytes: 1 << 19, MaxFiles: 10}); !errors.Is(err, ErrUnsafe) {
		t.Errorf("file limit not enforced: %v", err)
	}
	many := []entry{}
	for i := 0; i < 20; i++ {
		many = append(many, entry{name: "f" + string(rune('a'+i)), body: "x", mode: 0o644})
	}
	if err := Extract(makeTarGz(t, many), "a.tar.gz", t.TempDir(), Limits{MaxTotalBytes: 1 << 30, MaxFileBytes: 1 << 30, MaxFiles: 5}); !errors.Is(err, ErrUnsafe) {
		t.Errorf("file count limit not enforced: %v", err)
	}
}

func TestZip(t *testing.T) {
	dest := t.TempDir()
	if err := Extract(makeZip(t, map[string]string{"tool.exe": "MZ", "docs/readme.txt": "hi"}), "x.zip", dest, Limits{}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "docs/readme.txt")); string(b) != "hi" {
		t.Error("zip content wrong")
	}
	for _, bad := range []string{"../evil", "/abs", `..\evil`} {
		d := t.TempDir()
		if err := Extract(makeZip(t, map[string]string{bad: "x"}), "x.zip", d, Limits{}); !errors.Is(err, ErrUnsafe) {
			t.Errorf("zip entry %q should be rejected, got %v", bad, err)
		}
	}
}

// exe is the name a bare executable gets on this system.
func exe(name string) string {
	if runtime.GOOS == "windows" {
		return name + ".exe"
	}
	return name
}

func TestRawAndGz(t *testing.T) {
	src := filepath.Join(t.TempDir(), "jq-linux-amd64")
	os.WriteFile(src, []byte("ELF"), 0o644)
	dest := t.TempDir()
	if err := Extract(src, "jq-linux-amd64", dest, Limits{}); err != nil {
		t.Fatal(err)
	}
	fi, err := os.Stat(filepath.Join(dest, exe("jq-linux-amd64")))
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && fi.Mode().Perm() != 0o755 {
		t.Errorf("raw binary should be executable, got %v", fi.Mode().Perm())
	}

	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	gz.Write([]byte("BIN"))
	gz.Close()
	gzPath := filepath.Join(t.TempDir(), "tool-linux.gz")
	os.WriteFile(gzPath, buf.Bytes(), 0o644)
	dest2 := t.TempDir()
	if err := Extract(gzPath, "tool-linux.gz", dest2, Limits{}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dest2, exe("tool-linux"))); string(b) != "BIN" {
		t.Error("gz content wrong")
	}
}

func TestCorruptArchive(t *testing.T) {
	p := filepath.Join(t.TempDir(), "a.tar.gz")
	os.WriteFile(p, []byte("not gzip"), 0o644)
	if err := Extract(p, "a.tar.gz", t.TempDir(), Limits{}); err == nil {
		t.Fatal("expected error")
	}
}

func TestWindowsNameRules(t *testing.T) {
	w := &writer{root: t.TempDir(), windows: true}
	for _, bad := range []string{"bin/tool.exe:stream", "CON", "dir/nul.txt", "COM1.log", "lpt9", "tool. ", "tool.", "a\\..\\..\\x", "C:\\x", "x|y"} {
		if _, err := w.target(bad); err == nil {
			t.Errorf("%q accepted on Windows", bad)
		}
	}
	for _, ok := range []string{"bin/tool.exe", "console.txt", "COM10", "docs/README.md", "con-fig"} {
		if _, err := w.target(ok); err != nil {
			t.Errorf("%q rejected: %v", ok, err)
		}
	}
	w.windows = false
	if _, err := w.target("dir/ab:c"); err != nil {
		t.Errorf("colons are fine outside Windows: %v", err)
	}
}

func writeTmp(t *testing.T, name string, b []byte) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(p, b, 0o644); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestXZAndBzip2(t *testing.T) {
	// .tar.xz: re-compress a tar stream with xz.
	var tarBuf bytes.Buffer
	tw := tar.NewWriter(&tarBuf)
	tw.WriteHeader(&tar.Header{Name: "tool-1.0/tool", Mode: 0o755, Size: 5, Typeflag: tar.TypeReg})
	tw.Write([]byte("hello"))
	tw.Close()
	var xzBuf bytes.Buffer
	xw, err := xz.NewWriter(&xzBuf)
	if err != nil {
		t.Fatal(err)
	}
	xw.Write(tarBuf.Bytes())
	xw.Close()
	dest := t.TempDir()
	if err := Extract(writeTmp(t, "a.tar.xz", xzBuf.Bytes()), "tool-1.0-x86_64-linux.tar.xz", dest, Limits{}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, "tool-1.0", "tool")); string(b) != "hello" {
		t.Errorf("tar.xz content %q", b)
	}

	// A single xz-compressed binary keeps its name minus the suffix.
	var one bytes.Buffer
	xw, _ = xz.NewWriter(&one)
	xw.Write([]byte("binary"))
	xw.Close()
	dest = t.TempDir()
	if err := Extract(writeTmp(t, "b.xz", one.Bytes()), "tool_linux_amd64.xz", dest, Limits{}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, exe("tool_linux_amd64"))); string(b) != "binary" {
		t.Errorf("xz content %q", b)
	}

	// restic-style .bz2 single binary (bzip2 stream of "hi\n", made with Python's bz2 module).
	bz := []byte{0x42, 0x5a, 0x68, 0x39, 0x31, 0x41, 0x59, 0x26, 0x53, 0x59, 0x1d, 0x5e, 0x59, 0xd5, 0x00, 0x00, 0x00, 0xc1, 0x00, 0x00, 0x10, 0x00, 0x60, 0x20, 0x00, 0x21, 0x98, 0x19, 0x84, 0x61, 0x77, 0x24, 0x53, 0x85, 0x09, 0x01, 0xd5, 0xe5, 0x9d, 0x50}
	dest = t.TempDir()
	if err := Extract(writeTmp(t, "c.bz2", bz), "restic_0.1_linux_amd64.bz2", dest, Limits{}); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(filepath.Join(dest, exe("restic_0.1_linux_amd64"))); string(b) != "hi\n" {
		t.Errorf("bz2 content %q", b)
	}

	// Decompression is bounded like any archive.
	var bomb bytes.Buffer
	xw, _ = xz.NewWriter(&bomb)
	xw.Write(bytes.Repeat([]byte{0}, 1<<20))
	xw.Close()
	err = Extract(writeTmp(t, "d.xz", bomb.Bytes()), "big.xz", t.TempDir(), Limits{MaxTotalBytes: 1 << 16, MaxFileBytes: 1 << 16, MaxFiles: 10})
	if !errors.Is(err, ErrUnsafe) {
		t.Errorf("oversized xz should be refused as unsafe: %v", err)
	}
}

func TestWindowsBareBinaryGetsExe(t *testing.T) {
	dest, _ := filepath.EvalSymlinks(t.TempDir())
	w := &writer{root: dest, lim: DefaultLimits, windows: true}
	if err := w.raw(writeTmp(t, "k", []byte("MZ")), w.exeName("kind-windows-amd64")); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "kind-windows-amd64.exe")); err != nil {
		t.Errorf("bare Windows binary should be saved with .exe: %v", err)
	}
	if got := w.exeName("jq-windows-amd64.EXE"); got != "jq-windows-amd64.EXE" {
		t.Errorf("existing .exe kept: %s", got)
	}
}

// FuzzExtract feeds arbitrary bytes to every unpacker. Whatever the input, it
// must not panic, and nothing may be created outside the destination.
func FuzzExtract(f *testing.F) {
	f.Add(mustRead(f, makeTarGzF(f)), "a.tar.gz")
	f.Add([]byte("PK\x03\x04garbage"), "a.zip")
	f.Add([]byte{0x1f, 0x8b, 0x08}, "a.gz")
	f.Add([]byte{0xfd, '7', 'z', 'X', 'Z', 0}, "a.tar.xz")
	f.Add([]byte("BZh91AY&SY"), "a.tar.bz2")
	f.Fuzz(func(t *testing.T, data []byte, name string) {
		exts := []string{".tar.gz", ".zip", ".tar.xz", ".tar.bz2", ".tar", ".gz", ".xz", ".bz2", ""}
		ext := exts[len(name)%len(exts)]
		outer := t.TempDir()
		dest := filepath.Join(outer, "dest")
		if err := os.Mkdir(dest, 0o755); err != nil {
			t.Fatal(err)
		}
		src := filepath.Join(outer, "src")
		if err := os.WriteFile(src, data, 0o644); err != nil {
			t.Fatal(err)
		}
		_ = Extract(src, "asset"+ext, dest, Limits{MaxTotalBytes: 1 << 20, MaxFileBytes: 1 << 20, MaxFiles: 100})
		entries, _ := os.ReadDir(outer)
		for _, e := range entries {
			if e.Name() != "dest" && e.Name() != "src" {
				t.Fatalf("extraction wrote outside its destination: %s", e.Name())
			}
		}
	})
}

func makeTarGzF(f *testing.F) string {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	tw.WriteHeader(&tar.Header{Name: "tool-1.0/tool", Mode: 0o755, Size: 2, Typeflag: tar.TypeReg})
	tw.Write([]byte("hi"))
	tw.WriteHeader(&tar.Header{Name: "tool-1.0/link", Typeflag: tar.TypeSymlink, Linkname: "tool"})
	tw.Close()
	gz.Close()
	p := filepath.Join(f.TempDir(), "seed.tar.gz")
	os.WriteFile(p, buf.Bytes(), 0o644)
	return p
}

func mustRead(f *testing.F, p string) []byte {
	b, err := os.ReadFile(p)
	if err != nil {
		f.Fatal(err)
	}
	return b
}

// An .xz header can ask for a dictionary of up to 4 GiB, whatever the size of
// the file.
func TestXZDictionaryLimit(t *testing.T) {
	var buf bytes.Buffer
	xw, err := xz.NewWriter(&buf)
	if err != nil {
		t.Fatal(err)
	}
	xw.Write([]byte("binary"))
	xw.Close()
	withDict := func(code byte) []byte {
		b := bytes.Clone(buf.Bytes())
		// The block header follows the 12-byte stream header: size, flags,
		// filter ID (0x21 is LZMA2), properties size, dictionary size, ..., CRC32.
		h := b[12 : 12+(int(b[12])+1)*4]
		if h[1] != 0 || h[2] != 0x21 || h[3] != 1 {
			t.Fatalf("unexpected block header % x", h)
		}
		h[4] = code
		binary.LittleEndian.PutUint32(h[len(h)-4:], crc32.ChecksumIEEE(h[:len(h)-4]))
		return b
	}
	for _, c := range []struct {
		name string
		code byte
		ok   bool
	}{
		{"64 MiB", 28, true},
		{"128 MiB", 30, true},
		{"192 MiB", 31, false},
		{"4 GiB", 40, false},
	} {
		err := Extract(writeTmp(t, "a.xz", withDict(c.code)), "tool.xz", t.TempDir(), Limits{})
		if (err == nil) != c.ok {
			t.Errorf("%s dictionary: got error %v, want ok=%v", c.name, err, c.ok)
		}
	}
}
