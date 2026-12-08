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
	"runtime"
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
		} else if short := stripPlatform(name); short != "" {
			name = short // shfmt_v3.15.0_darwin_arm64 (repo mvdan/sh) -> shfmt
		}
		return []state.Bin{{Name: name, Path: exes[0]}}, nil
	}
	// Several executables, but exactly one is the tool built for a platform
	// (yq_darwin_arm64 next to install-man-page.sh): that is the command.
	var built []string
	for _, e := range exes {
		if namesPlatform(e, repoName) {
			built = append(built, e)
		}
	}
	if len(built) == 1 {
		return []state.Bin{{Name: repoName, Path: built[0]}}, nil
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

// isPlatformSuffixed reports whether a lone binary looks like
// "<repo>-<os>-<arch>" or "<repo>_<...>", or "<repo>.<platform>"
// (direnv.darwin-arm64, mc.linux-amd64.RELEASE...). After a dot, the rest
// must name a platform, so a lone script such as "tool.sh" keeps its name.
func isPlatformSuffixed(rel, repo string) bool {
	b := strings.ToLower(filepath.Base(rel))
	r := strings.ToLower(repo)
	if strings.HasPrefix(b, r+"-") || strings.HasPrefix(b, r+"_") {
		return true
	}
	return strings.HasPrefix(b, r+".") && namesPlatform(rel, repo)
}

// namesPlatform reports whether a file is "<repo>" followed by a separator
// and a name that includes an OS or architecture (yq_darwin_arm64,
// direnv.darwin-arm64).
func namesPlatform(rel, repo string) bool {
	b := strings.TrimSuffix(strings.ToLower(filepath.Base(rel)), ".exe")
	r := strings.ToLower(repo)
	if len(b) <= len(r)+1 || !strings.HasPrefix(b, r) || !strings.ContainsRune("-_.", rune(b[len(r)])) {
		return false
	}
	for _, t := range strings.FieldsFunc(b[len(r)+1:], func(c rune) bool { return c == '.' || c == '-' || c == '_' }) {
		if platformWords[t] {
			return true
		}
	}
	return false
}

// stripPlatform cuts a binary's name before its first version or platform
// token when the rest names a platform: "shfmt_v3.15.0_darwin_arm64" gives
// "shfmt", "faas-cli-darwin-arm64" gives "faas-cli". It returns "" when the
// name has no platform in it or nothing would be left.
func stripPlatform(name string) string {
	isSep := func(c byte) bool { return c == '-' || c == '_' || c == '.' }
	lower := strings.ToLower(name)
	cut, hasPlatform, seenName := -1, false, false
	for i := 0; i < len(lower); {
		j := i
		for j < len(lower) && !isSep(lower[j]) {
			j++
		}
		t := lower[i:j]
		isVer := len(t) > 0 && (t[0] >= '0' && t[0] <= '9' || len(t) > 1 && t[0] == 'v' && t[1] >= '0' && t[1] <= '9')
		if platformWords[t] {
			hasPlatform = true
		}
		switch {
		case !isVer && !platformWords[t]:
			seenName = true
		case cut < 0 && seenName:
			cut = i - 1 // the separator before this token
		}
		i = j + 1
	}
	if !hasPlatform || cut <= 0 {
		return ""
	}
	return name[:cut]
}

// platformWords are OS and architecture names seen in release file names.
var platformWords = map[string]bool{
	"darwin": true, "macos": true, "osx": true, "linux": true, "windows": true, "win": true, "freebsd": true,
	"amd64": true, "x86": true, "x64": true, "arm64": true, "aarch64": true, "386": true, "i686": true, "arm": true, "universal": true,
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

// isLibrary reports whether a file name is a shared library or object file.
// Those often carry the exec bit or an ELF/Mach-O header (helix ships its
// tree-sitter grammars as runtime/grammars/*.so) but are never commands.
func isLibrary(path string) bool {
	b := strings.ToLower(filepath.Base(path))
	for _, ext := range []string{".so", ".dylib", ".dll", ".a", ".o", ".node", ".bundle"} {
		if strings.HasSuffix(b, ext) {
			return true
		}
	}
	return strings.Contains(b, ".so.") // libfoo.so.1.2
}

func isExecutable(path string, d fs.DirEntry, goos string) bool {
	if isLibrary(path) {
		return false
	}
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

// ExeSuffix is the file suffix executables carry on this OS.
func ExeSuffix() string {
	if runtime.GOOS == "windows" {
		return ".exe"
	}
	return ""
}

// BinPath is the file in bin/ for an executable name.
func BinPath(p config.Paths, name string) string { return filepath.Join(p.Bin, name+ExeSuffix()) }

// Linker creates bin/ entries and can revert them. On Unix an entry is a
// symlink into the store; on Windows, where symlinks need a privilege, it is
// a hard link (or a copy when the store is on another volume).
type Linker struct {
	binDir  string
	store   string
	changed []change
	// Owned reports whether an existing bin/ entry belongs to a package Tuck
	// installed. Entries that are not owned are never replaced.
	Owned func(name string) bool
}

type change struct {
	link string
	undo func()
	done func()
}

// NewLinker creates a Linker for p.Bin.
func NewLinker(p config.Paths) *Linker { return &Linker{binDir: p.Bin, store: p.Store} }

func validName(name string) error {
	if name == "" || strings.ContainsAny(name, `/\:*?"<>|`) || name == "." || name == ".." || strings.HasPrefix(name, "-") || strings.HasPrefix(name, ".") {
		return fmt.Errorf("invalid executable name %q", name)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("invalid executable name %q", name)
		}
	}
	return nil
}

// Link points bin/<name> at target, replacing an existing entry only if Tuck
// manages it. Changes are undone by Rollback and finalized by Commit.
func (l *Linker) Link(name, target string) error {
	if err := validName(name); err != nil {
		return err
	}
	if err := os.MkdirAll(l.binDir, 0o755); err != nil {
		return err
	}
	link := filepath.Join(l.binDir, name+ExeSuffix())
	exists := false
	if fi, err := os.Lstat(link); err == nil {
		exists = true
		if fi.IsDir() {
			return fmt.Errorf("%s is a directory", link)
		}
		if !managedEntry(link, fi, l.store) && (l.Owned == nil || !l.Owned(name)) {
			return fmt.Errorf("%s exists and is not managed by Tuck; remove it first", link)
		}
	}
	tmp := link + ".tuck-new"
	_ = os.Remove(tmp)
	if err := placeEntry(target, tmp); err != nil {
		return err
	}
	undo, done, err := replaceEntry(link, tmp, exists)
	if err != nil {
		_ = os.Remove(tmp)
		return err
	}
	l.changed = append(l.changed, change{link: link, undo: undo, done: done})
	return nil
}

// Rollback restores every entry changed through this Linker.
func (l *Linker) Rollback() {
	for i := len(l.changed) - 1; i >= 0; i-- {
		l.changed[i].undo()
	}
	l.changed = nil
}

// Commit discards what Rollback would need (old entries kept aside).
func (l *Linker) Commit() {
	for _, c := range l.changed {
		c.done()
	}
	l.changed = nil
}

// Unlink removes bin/<name> if it is Tuck's entry for target (or, with an
// empty target, any entry pointing into the store).
func Unlink(p config.Paths, name, target string) error {
	if err := validName(name); err != nil {
		return err
	}
	link := BinPath(p, name)
	fi, err := os.Lstat(link)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	ok := managedEntry(link, fi, p.Store)
	if !ok && target != "" {
		ok, _ = LinkOK(p, name, target)
	}
	if !ok {
		return fmt.Errorf("%s is not a Tuck-managed entry; leaving it", link)
	}
	return removeEntry(link)
}

// LinkOK reports whether bin/<name> is Tuck's entry for target.
func LinkOK(p config.Paths, name, target string) (bool, string) {
	link := BinPath(p, name)
	fi, err := os.Lstat(link)
	if err != nil {
		return false, "missing from " + p.Bin
	}
	return entryMatches(link, fi, target)
}

// TidyBin removes leftovers of interrupted or deferred replacements.
func TidyBin(p config.Paths) {
	ents, err := os.ReadDir(p.Bin)
	if err != nil {
		return
	}
	for _, e := range ents {
		if n := e.Name(); strings.HasSuffix(n, ".tuck-new") || strings.Contains(n, ".tuck-prev") {
			_ = os.Remove(filepath.Join(p.Bin, n))
		}
	}
}

// within reports whether path is inside dir.
func within(path, dir string) bool {
	rel, err := filepath.Rel(dir, path)
	return err == nil && rel != "." && !strings.HasPrefix(rel, "..") && !filepath.IsAbs(rel)
}
