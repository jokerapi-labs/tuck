package fetch

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jokerapi-labs/tuck/internal/config"
	"github.com/jokerapi-labs/tuck/internal/verify"
)

func hexSum(s string) string { h := sha256.Sum256([]byte(s)); return hex.EncodeToString(h[:]) }

func TestDownloadLimitsAndHash(t *testing.T) {
	d := t.TempDir()
	res, err := Download(strings.NewReader("hello"), filepath.Join(d, "a"), 0, 5, nil)
	if err != nil || res.SHA256 != hexSum("hello") || res.Size != 5 {
		t.Fatalf("%+v %v", res, err)
	}
	if _, err := Download(strings.NewReader("hello world"), filepath.Join(d, "b"), 5, 0, nil); err == nil || !strings.Contains(err.Error(), "limit") {
		t.Errorf("max size not enforced: %v", err)
	}
	if _, err := os.Stat(filepath.Join(d, "b")); err == nil {
		t.Error("partial file must be removed")
	}
	if _, err := Download(strings.NewReader("abc"), filepath.Join(d, "c"), 0, 10, nil); err == nil || !strings.Contains(err.Error(), "truncated") {
		t.Errorf("truncation not detected: %v", err)
	}
	if _, err := Download(strings.NewReader("x"), filepath.Join(d, "d"), 5, 100, nil); err == nil {
		t.Error("declared size above limit must fail before downloading")
	}
	var last int64
	Download(strings.NewReader(strings.Repeat("z", 1000)), filepath.Join(d, "e"), 0, 1000, func(done, total int64) {
		last = done
		if total != 1000 {
			t.Errorf("total %d", total)
		}
	})
	if last != 1000 {
		t.Errorf("progress ended at %d", last)
	}
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestDownloadErrorCleansUp(t *testing.T) {
	d := t.TempDir()
	if _, err := Download(errReader{}, filepath.Join(d, "x"), 0, 0, nil); err == nil {
		t.Fatal("expected error")
	}
	if _, err := os.Stat(filepath.Join(d, "x")); err == nil {
		t.Error("partial file left behind")
	}
}

func TestCacheLifecycle(t *testing.T) {
	home := t.TempDir()
	p := config.Paths{Cache: filepath.Join(home, "cache")}
	src := filepath.Join(home, "dl")
	res, err := Download(strings.NewReader("payload"), src, 0, 0, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := verify.Checksum{Algo: verify.SHA256, Hex: res.SHA256}
	if _, ok := Lookup(p, want, "tool.tgz"); ok {
		t.Fatal("cache should be empty")
	}
	cached, err := Store(p, res, "tool.tgz")
	if err != nil {
		t.Fatal(err)
	}
	if got, ok := Lookup(p, want, "tool.tgz"); !ok || got != cached {
		t.Fatalf("lookup %q %v", got, ok)
	}
	// Corrupt cache entries are detected and discarded, never trusted.
	os.WriteFile(cached, []byte("tampered"), 0o600)
	if _, ok := Lookup(p, want, "tool.tgz"); ok {
		t.Error("tampered cache entry must not be used")
	}
	if _, err := os.Stat(cached); err == nil {
		t.Error("tampered entry should be deleted")
	}
	// Hostile asset names cannot escape the cache.
	if got := CachePath(p, res.SHA256, "../../etc/passwd"); !strings.HasPrefix(got, p.Cache) {
		t.Errorf("escaped: %s", got)
	}
	// sha512 checksums are not cache keys.
	if _, ok := Lookup(p, verify.Checksum{Algo: verify.SHA512, Hex: strings.Repeat("0", 128)}, "x"); ok {
		t.Error("only sha256 is cacheable")
	}
	Store(p, Result{Path: src, SHA256: res.SHA256}, "tool.tgz")
	freed, err := TidyCache(p)
	if err != nil {
		t.Fatal(err)
	}
	_ = freed
	if _, err := os.Stat(filepath.Join(p.Cache, "downloads")); err == nil {
		t.Error("downloads dir should be gone")
	}
}

func TestHumanBytes(t *testing.T) {
	cases := map[int64]string{0: "0 B", 1023: "1023 B", 1024: "1.0 KiB", 3 << 20: "3.0 MiB", 5 << 30: "5.0 GiB"}
	for n, want := range cases {
		if got := HumanBytes(n); got != want {
			t.Errorf("%d -> %q want %q", n, got, want)
		}
	}
}

func TestCachePathStaysInCache(t *testing.T) {
	home := t.TempDir()
	p := config.Paths{Cache: filepath.Join(home, "cache")}
	root := filepath.Join(p.Cache, "downloads") + string(filepath.Separator)
	for _, c := range []struct{ hex, name string }{
		{"../../../etc", "passwd"}, {"..", ".."}, {hexSum("x"), "../../x"}, {"", ""}, {hexSum("x"), "..."},
		{strings.ToUpper(hexSum("x")), "a"}, {hexSum("x") + "/..", "a"},
	} {
		got := CachePath(p, c.hex, c.name)
		if !strings.HasPrefix(got, root) || strings.Count(got[len(root):], string(filepath.Separator)) != 1 {
			t.Errorf("CachePath(%q, %q) = %q escapes %s", c.hex, c.name, got, root)
		}
	}
	// A hostile checksum must never reach the cleanup in Lookup.
	victim := filepath.Join(home, "victim")
	if err := os.WriteFile(victim, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	rel, _ := filepath.Rel(filepath.Join(p.Cache, "downloads"), home)
	if _, ok := Lookup(p, verify.Checksum{Algo: verify.SHA256, Hex: rel}, "victim"); ok {
		t.Fatal("lookup accepted a hostile checksum")
	}
	if _, err := os.Stat(victim); err != nil {
		t.Fatalf("victim file was touched: %v", err)
	}
}
