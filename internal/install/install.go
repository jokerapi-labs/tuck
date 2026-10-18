// Package install lays packages out in the managed directory and links their
// executables into bin/. Every step is staged and atomic; failures roll back.
package install

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/jokerapi-labs/tuck/internal/config"
	"github.com/jokerapi-labs/tuck/internal/state"
)

var unsafeChars = regexp.MustCompile(`[^A-Za-z0-9._+-]`)

// StoreRel is the store-relative directory for a package version.
func StoreRel(key, tag string) string {
	t := unsafeChars.ReplaceAllString(tag, "_")
	if t == "" || t == "." || t == ".." {
		t = "_"
	}
	return filepath.Join(filepath.FromSlash(key), t)
}

// Stage creates a fresh staging directory next to the final location.
func Stage(p config.Paths, rel string) (staging, final string, err error) {
	final = filepath.Join(p.Store, rel)
	if err := os.MkdirAll(filepath.Dir(final), 0o755); err != nil {
		return "", "", err
	}
	staging, err = os.MkdirTemp(filepath.Dir(final), ".staging-")
	if err != nil {
		return "", "", err
	}
	return staging, final, nil
}

// Commit moves staging into place. An existing directory for the same version
// is moved aside first and removed on success, so a failure leaves it intact.
func Commit(staging, final string) error {
	var aside string
	if _, err := os.Lstat(final); err == nil {
		aside = final + ".old"
		_ = os.RemoveAll(aside)
		if err := os.Rename(final, aside); err != nil {
			return err
		}
	}
	if err := os.Rename(staging, final); err != nil {
		if aside != "" {
			_ = os.Rename(aside, final)
		}
		return err
	}
	if aside != "" {
		_ = os.RemoveAll(aside)
	}
	return nil
}

// FindBins locates the executables to expose. wanted (from a manifest or
// --bin) are relative paths or base names inside root; otherwise the repo name
// is preferred, and a single unambiguous executable is accepted. It never
// guesses between several unrelated executables.
func FindBins(root, repoName string, wanted []string, goos string) ([]state.Bin, error) {
	exes, err := listExecutables(root, goos)
	if err != nil {
		return nil, err
	}
	if len(wanted) > 0 {
		var out []state.Bin
		for _, w := range wanted {
			w = filepath.ToSlash(w)
			var hit *string
			for i := range exes {
				if exes[i] == w || filepath.Base(exes[i]) == w || strings.TrimSuffix(filepath.Base(exes[i]), ".exe") == w {
					if hit != nil {
						return nil, fmt.Errorf("--bin %q matches several files in the archive (%s, %s); give a path", w, *hit, exes[i])
					}
					hit = &exes[i]
				}
			}
			if hit == nil {
				return nil, fmt.Errorf("executable %q not found in the archive; found: %s", w, listOrNone(exes))
			}
			out = append(out, state.Bin{Name: linkName(*hit), Path: *hit})
		}
		return out, nil
	}
	if len(exes) == 0 {
		return nil, errors.New("no executable found in the archive")
	}
	repo := strings.ToLower(repoName)
	var named []string
	for _, e := range exes {
		b := strings.ToLower(strings.TrimSuffix(filepath.Base(e), ".exe"))
		if b == repo {
			named = append(named, e)
		}
	}
	switch {
	case len(named) == 1:
		return []state.Bin{{Name: repoName, Path: named[0]}}, nil
	case len(named) > 1:
		return nil, fmt.Errorf("several executables named %q (%s); use --bin <path>", repoName, strings.Join(named, ", "))
	case len(exes) == 1:
		name := linkName(exes[0])
		if isPlatformSuffixed(exes[0], repoName) {
			name = repoName // jq-linux-amd64 -> jq
		}
		return []state.Bin{{Name: name, Path: exes[0]}}, nil
	}
	return nil, fmt.Errorf("found several executables (%s) and none is named %q; use --bin <name> to choose", strings.Join(exes, ", "), repoName)
}

func listOrNone(l []string) string {
	if len(l) == 0 {
		return "(none)"
	}
	return strings.Join(l, ", ")
}

func linkName(rel string) string {
	b := filepath.Base(rel)
	return strings.TrimSuffix(b, ".exe")
}

// isPlatformSuffixed reports whether a lone binary looks like "<repo>-<os>-<arch>".
func isPlatformSuffixed(rel, repo string) bool {
	b := strings.ToLower(filepath.Base(rel))
	return strings.HasPrefix(b, strings.ToLower(repo)+"-") || strings.HasPrefix(b, strings.ToLower(repo)+"_")
}

// listExecutables returns slash-separated relative paths of executable regular
// files up to depth 4, shallowest first.
func listExecutables(root, goos string) ([]string, error) {
	var out []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			if rel != "." && strings.Count(rel, string(filepath.Separator)) >= 4 {
				return filepath.SkipDir
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 || !d.Type().IsRegular() {
			return nil
		}
		if isExecutable(path, d, goos) {
			out = append(out, filepath.ToSlash(rel))
		}
		return nil
	})
	sort.SliceStable(out, func(i, j int) bool {
		di, dj := strings.Count(out[i], "/"), strings.Count(out[j], "/")
		if di != dj {
			return di < dj
		}
		return out[i] < out[j]
	})
	return out, err
}

func isExecutable(path string, d fs.DirEntry, goos string) bool {
	info, err := d.Info()
	if err != nil {
		return false
	}
	if goos == "windows" {
		return strings.HasSuffix(strings.ToLower(path), ".exe")
	}
	if info.Mode()&0o111 != 0 {
		return true
	}
	// Zip archives lose the exec bit; fall back to magic numbers.
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var b [4]byte
	if n, _ := f.Read(b[:]); n < 4 {
		return false
	}
	switch {
	case b[0] == 0x7f && b[1] == 'E' && b[2] == 'L' && b[3] == 'F':
		return true
	case b == [4]byte{0xcf, 0xfa, 0xed, 0xfe}, b == [4]byte{0xfe, 0xed, 0xfa, 0xcf}, b == [4]byte{0xca, 0xfe, 0xba, 0xbe}:
		return true
	}
	return false
}

// Linker creates and reverts bin/ symlinks.
type Linker struct {
	binDir  string
	changed []change
}

type change struct {
	link    string
	prev    string // previous symlink target; "" if none
	hadPrev bool
}

// NewLinker creates a Linker for p.Bin.
func NewLinker(p config.Paths) *Linker { return &Linker{binDir: p.Bin} }

// Link points bin/<name> at target, atomically replacing any existing Tuck
// symlink. It refuses to overwrite a regular file Tuck did not create.
func (l *Linker) Link(name, target string) error {
	if name == "" || strings.ContainsAny(name, `/\`) || name == "." || name == ".." {
		return fmt.Errorf("invalid executable name %q", name)
	}
	if err := os.MkdirAll(l.binDir, 0o755); err != nil {
		return err
	}
	link := filepath.Join(l.binDir, name)
	c := change{link: link}
	if fi, err := os.Lstat(link); err == nil {
		if fi.Mode()&os.ModeSymlink == 0 {
			return fmt.Errorf("%s exists and is not a Tuck-managed link; remove it first", link)
		}
		c.prev, _ = os.Readlink(link)
		c.hadPrev = true
	}
	tmp := link + ".tuck-new"
	_ = os.Remove(tmp)
	if err := os.Symlink(target, tmp); err != nil {
		return err
	}
	if err := os.Rename(tmp, link); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	l.changed = append(l.changed, c)
	return nil
}

// Rollback restores every link changed through this Linker.
func (l *Linker) Rollback() {
	for i := len(l.changed) - 1; i >= 0; i-- {
		c := l.changed[i]
		_ = os.Remove(c.link)
		if c.hadPrev {
			_ = os.Symlink(c.prev, c.link)
		}
	}
	l.changed = nil
}

// Unlink removes bin/<name> only if it is a symlink into the store.
func Unlink(p config.Paths, name string) error {
	link := filepath.Join(p.Bin, name)
	fi, err := os.Lstat(link)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if fi.Mode()&os.ModeSymlink == 0 {
		return fmt.Errorf("%s is not a Tuck-managed link; leaving it", link)
	}
	return os.Remove(link)
}
