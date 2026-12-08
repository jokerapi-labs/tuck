// Package fetch downloads artifacts to disk with size limits, hashing, and a
// checksum-addressed cache.
package fetch

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/jokerapi-labs/tuck/internal/config"
	"github.com/jokerapi-labs/tuck/internal/verify"
)

// DefaultMaxBytes is the largest artifact Tuck will download.
const DefaultMaxBytes int64 = 2 << 30

// Progress receives bytes written so far; total is -1 if unknown.
type Progress func(done, total int64)

// Result describes a completed download.
type Result struct {
	Path   string
	Size   int64
	SHA256 string // always computed, lowercase hex
	Cached bool
}

var safeName = regexp.MustCompile(`[^A-Za-z0-9._+-]`)

var sha256Re = regexp.MustCompile(`^[0-9a-f]{64}$`)

// CachePath is where an artifact with a known SHA-256 is stored. Both parts
// come from outside (release files, lockfiles), so the result always stays
// inside the cache: the hash must be 64 lowercase hex digits (anything else
// maps to a path that cannot exist), and the name is reduced to safe
// characters and is never "." or "..".
func CachePath(p config.Paths, sha256hex, assetName string) string {
	if !sha256Re.MatchString(sha256hex) {
		sha256hex = "invalid"
	}
	name := safeName.ReplaceAllString(filepath.Base(assetName), "_")
	if strings.Trim(name, ".") == "" {
		name = "asset"
	}
	return filepath.Join(p.Cache, "downloads", sha256hex, name)
}

// Lookup returns a cached artifact if present and its content still matches.
func Lookup(p config.Paths, want verify.Checksum, assetName string) (string, bool) {
	if want.Algo != verify.SHA256 || !sha256Re.MatchString(want.Hex) {
		return "", false
	}
	path := CachePath(p, want.Hex, assetName)
	f, err := os.Open(path)
	if err != nil {
		return "", false
	}
	err = verify.Check(f, assetName, want)
	f.Close() // before removing: Windows cannot delete an open file
	if err != nil {
		_ = os.Remove(path) // corrupt cache entry
		return "", false
	}
	return path, true
}

// Download streams r to dst, enforcing maxBytes, and returns its SHA-256.
// expectedSize (>0) is checked against what was received.
func Download(r io.Reader, dst string, maxBytes, expectedSize int64, prog Progress) (Result, error) {
	if maxBytes <= 0 {
		maxBytes = DefaultMaxBytes
	}
	if expectedSize > maxBytes {
		return Result{}, fmt.Errorf("artifact is %d bytes, larger than the %d byte limit", expectedSize, maxBytes)
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return Result{}, err
	}
	f, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return Result{}, err
	}
	h := sha256.New()
	pw := &progressWriter{prog: prog, total: expectedSize}
	n, err := io.Copy(io.MultiWriter(f, h, pw), io.LimitReader(r, maxBytes+1))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		_ = os.Remove(dst)
		return Result{}, fmt.Errorf("download failed: %w", err)
	}
	if n > maxBytes {
		_ = os.Remove(dst)
		return Result{}, fmt.Errorf("download exceeds the %d byte limit", maxBytes)
	}
	if expectedSize > 0 && n != expectedSize {
		_ = os.Remove(dst)
		return Result{}, fmt.Errorf("download truncated: got %d of %d bytes", n, expectedSize)
	}
	return Result{Path: dst, Size: n, SHA256: hex.EncodeToString(h.Sum(nil))}, nil
}

type progressWriter struct {
	prog        Progress
	done, total int64
}

func (w *progressWriter) Write(b []byte) (int, error) {
	w.done += int64(len(b))
	if w.prog != nil {
		t := w.total
		if t <= 0 {
			t = -1
		}
		w.prog(w.done, t)
	}
	return len(b), nil
}

// Store moves a verified download into the cache and returns the cached path.
func Store(p config.Paths, res Result, assetName string) (string, error) {
	dst := CachePath(p, res.SHA256, assetName)
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	if err := os.Rename(res.Path, dst); err != nil {
		// Cross-device: copy.
		in, oerr := os.Open(res.Path)
		if oerr != nil {
			return "", err
		}
		out, cerr := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
		if cerr != nil {
			in.Close()
			return "", cerr
		}
		_, cerr = io.Copy(out, in)
		in.Close() // before removing: Windows cannot delete an open file
		if cerr = errors.Join(cerr, out.Close()); cerr != nil {
			_ = os.Remove(dst)
			return "", cerr
		}
		_ = os.Remove(res.Path)
	}
	return dst, nil
}

// TidyCache removes cache entries; returns bytes freed.
func TidyCache(p config.Paths) (int64, error) {
	root := filepath.Join(p.Cache, "downloads")
	var freed int64
	_ = filepath.Walk(root, func(path string, info os.FileInfo, err error) error {
		if err == nil && !info.IsDir() {
			freed += info.Size()
		}
		return nil
	})
	if err := os.RemoveAll(root); err != nil && !errors.Is(err, os.ErrNotExist) {
		return 0, err
	}
	return freed, nil
}

// HumanBytes formats a size for display.
func HumanBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for m := n / unit; m >= unit; m /= unit {
		div *= unit
		exp++
	}
	return strings.TrimSpace(fmt.Sprintf("%.1f %ciB", float64(n)/float64(div), "KMGTPE"[exp]))
}
