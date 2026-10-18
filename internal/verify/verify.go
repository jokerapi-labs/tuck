// Package verify finds and checks artifact checksums.
//
// A checksum from the same release proves the download was not corrupted or
// swapped in transit. It does not prove the publisher is trustworthy; that is
// what provenance (attestations) is for.
package verify

import (
	"crypto/sha256"
	"crypto/sha512"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"path"
	"regexp"
	"strings"

	"github.com/jokerapi-labs/tuck/internal/provider"
)

// Algo names a hash algorithm.
type Algo string

const (
	SHA256 Algo = "sha256"
	SHA512 Algo = "sha512"
)

// New returns a hasher for the algorithm.
func New(a Algo) (hash.Hash, error) {
	switch a {
	case SHA256:
		return sha256.New(), nil
	case SHA512:
		return sha512.New(), nil
	}
	return nil, fmt.Errorf("unsupported hash algorithm %q", a)
}

// Checksum is an expected digest.
type Checksum struct {
	Algo Algo
	Hex  string // lowercase
	// Source is the asset the digest came from, for display.
	Source string
}

func (c Checksum) String() string { return string(c.Algo) + ":" + c.Hex }

// ErrNoChecksum means the release publishes no checksum for the asset.
var ErrNoChecksum = errors.New("no checksum published for this asset")

// MismatchError is returned when a download does not match its checksum.
type MismatchError struct {
	Name      string
	Want, Got string
	Algo      Algo
}

func (e *MismatchError) Error() string {
	return fmt.Sprintf("%s checksum mismatch for %s: expected %s, got %s", e.Algo, e.Name, e.Want, e.Got)
}

// Source describes where to read a checksum from.
type Source struct {
	Asset   provider.Asset
	PerFile bool // the file covers only the target asset
}

var checksumFileRe = regexp.MustCompile(`(?i)(^|[._-])(checksums?|sha256sums?|sha512sums?|sha256|sha512)([._-]|$)`)

// FindSource locates the checksum file for target among the release assets.
// Per-asset files ("<target>.sha256") win over release-wide files.
func FindSource(all []provider.Asset, target string) (Source, bool) {
	lower := strings.ToLower(target)
	for _, a := range all {
		n := strings.ToLower(a.Name)
		for _, suf := range []string{".sha256", ".sha256sum", ".sha512", ".sha512sum"} {
			if n == lower+suf {
				return Source{Asset: a, PerFile: true}, true
			}
		}
	}
	var best *provider.Asset
	for i := range all {
		a := all[i]
		n := strings.ToLower(a.Name)
		if n == lower || strings.HasSuffix(n, ".sig") || strings.HasSuffix(n, ".asc") || strings.HasSuffix(n, ".pem") ||
			strings.HasSuffix(n, ".sigstore") || strings.HasSuffix(n, ".bundle") || strings.HasSuffix(n, ".minisig") {
			continue
		}
		if !checksumFileRe.MatchString(n) {
			continue
		}
		// Prefer sha256 over sha512 and plain "checksums" files; skip big binaries.
		if best == nil || prefer(a.Name, best.Name) {
			c := a
			best = &c
		}
	}
	if best != nil {
		return Source{Asset: *best}, true
	}
	return Source{}, false
}

func prefer(a, b string) bool {
	rank := func(s string) int {
		s = strings.ToLower(s)
		switch {
		case strings.Contains(s, "512"):
			return 1
		case strings.Contains(s, "256"):
			return 3
		}
		return 2
	}
	return rank(a) > rank(b)
}

var hexRe = regexp.MustCompile(`^[0-9a-fA-F]+$`)

// Parse extracts the digest for name from checksum file contents. It accepts
// GNU coreutils ("<hex>  <name>", "<hex> *<name>"), BSD ("SHA256 (name) = hex")
// and bare-digest files (only valid when perFile is true).
func Parse(data []byte, name string, perFile bool) (Checksum, error) {
	var bare *Checksum
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(strings.TrimRight(line, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		// BSD style
		if strings.Contains(line, "(") && strings.Contains(line, ") = ") {
			algo := strings.ToLower(strings.TrimSpace(line[:strings.Index(line, "(")]))
			fn := line[strings.Index(line, "(")+1 : strings.LastIndex(line, ") = ")]
			h := strings.TrimSpace(line[strings.LastIndex(line, ") = ")+4:])
			if matches(fn, name) {
				return build(Algo(algo), h)
			}
			continue
		}
		fields := strings.Fields(line)
		switch {
		case len(fields) == 1 && hexRe.MatchString(fields[0]):
			a := algoByLen(len(fields[0]))
			if a != "" {
				bare = &Checksum{Algo: a, Hex: strings.ToLower(fields[0])}
			}
		case len(fields) >= 2 && hexRe.MatchString(fields[0]):
			fn := strings.TrimPrefix(strings.Join(fields[1:], " "), "*")
			if matches(fn, name) {
				return build(algoByLen(len(fields[0])), fields[0])
			}
		}
	}
	if bare != nil && perFile {
		return *bare, nil
	}
	return Checksum{}, fmt.Errorf("%w: %s not listed", ErrNoChecksum, name)
}

func matches(listed, name string) bool {
	listed = strings.TrimPrefix(listed, "./")
	return listed == name || path.Base(listed) == name
}

func algoByLen(n int) Algo {
	switch n {
	case 64:
		return SHA256
	case 128:
		return SHA512
	}
	return ""
}

// ParseDigest parses "<algo>:<hex>" (as written in lockfiles), accepting
// only sha256 or sha512 with a hex digest of exactly the right length.
func ParseDigest(s string) (Checksum, error) {
	i := strings.Index(s, ":")
	if i < 0 {
		return Checksum{}, fmt.Errorf("malformed checksum %q", s)
	}
	return build(Algo(strings.ToLower(s[:i])), s[i+1:])
}

func build(a Algo, h string) (Checksum, error) {
	h = strings.ToLower(h)
	if a != SHA256 && a != SHA512 {
		return Checksum{}, fmt.Errorf("unsupported checksum algorithm %q", a)
	}
	if !hexRe.MatchString(h) || algoByLen(len(h)) != a {
		return Checksum{}, fmt.Errorf("malformed %s digest", a)
	}
	return Checksum{Algo: a, Hex: h}, nil
}

// Check hashes r and compares to want.
func Check(r io.Reader, name string, want Checksum) error {
	h, err := New(want.Algo)
	if err != nil {
		return err
	}
	if _, err := io.Copy(h, r); err != nil {
		return err
	}
	got := hex.EncodeToString(h.Sum(nil))
	if got != want.Hex {
		return &MismatchError{Name: name, Want: want.Hex, Got: got, Algo: want.Algo}
	}
	return nil
}

// Sum256 returns the lowercase hex SHA-256 of b.
func Sum256(b []byte) string {
	s := sha256.Sum256(b)
	return hex.EncodeToString(s[:])
}
