// Package extract unpacks release archives safely.
//
// Archives are untrusted input. Extraction rejects path traversal, absolute
// paths, links that point outside the destination, special files, and archives
// that exceed size or file-count limits. Only the executable bit of file modes
// is preserved.
package extract

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"compress/bzip2"
	"compress/gzip"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/ulikunitz/xz"
)

// Limits bound extraction to defeat decompression bombs.
type Limits struct {
	MaxTotalBytes int64 // across all files
	MaxFileBytes  int64 // any single file
	MaxFiles      int
}

// DefaultLimits are generous for real tools and tight enough to stop bombs.
var DefaultLimits = Limits{MaxTotalBytes: 2 << 30, MaxFileBytes: 1 << 30, MaxFiles: 50000}

// ErrUnsafe wraps rejections of hostile archive content.
var ErrUnsafe = errors.New("unsafe archive")

func unsafef(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrUnsafe, fmt.Sprintf(format, a...))
}

// Extract unpacks src into dest (which must exist and be empty or fresh),
// choosing the format from name's extension. Bare executables and single-file
// .gz are copied to dest under their own (de-suffixed) name.
func Extract(src, name, dest string, lim Limits) error {
	if lim == (Limits{}) {
		lim = DefaultLimits
	}
	root, err := filepath.EvalSymlinks(dest)
	if err != nil {
		return err
	}
	w := &writer{root: root, lim: lim, windows: runtime.GOOS == "windows"}
	if err := w.extract(src, name); err != nil {
		return err
	}
	return w.checkLinks()
}

func (w *writer) extract(src, name string) error {
	lower := strings.ToLower(name)
	switch {
	case strings.HasSuffix(lower, ".zip"):
		return w.zip(src)
	case strings.HasSuffix(lower, ".tar.gz"), strings.HasSuffix(lower, ".tgz"):
		return w.tarFile(src, func(r io.Reader) (io.Reader, error) { return gzip.NewReader(r) })
	case strings.HasSuffix(lower, ".tar.bz2"), strings.HasSuffix(lower, ".tbz2"):
		return w.tarFile(src, func(r io.Reader) (io.Reader, error) { return bzip2.NewReader(r), nil })
	case strings.HasSuffix(lower, ".tar.xz"), strings.HasSuffix(lower, ".txz"):
		return w.tarFile(src, newXZ)
	case strings.HasSuffix(lower, ".tar"):
		return w.tarFile(src, func(r io.Reader) (io.Reader, error) { return r, nil })
	case strings.HasSuffix(lower, ".gz"):
		return w.single(src, name, func(r io.Reader) (io.Reader, error) { return gzip.NewReader(r) })
	case strings.HasSuffix(lower, ".bz2"):
		return w.single(src, name, func(r io.Reader) (io.Reader, error) { return bzip2.NewReader(r), nil })
	case strings.HasSuffix(lower, ".xz"):
		return w.single(src, name, newXZ)
	default:
		return w.raw(src, w.exeName(filepath.Base(name)))
	}
}

// maxXZDict limits the memory an .xz file can make the decoder use. `xz -9`
// needs 64 MiB.
const maxXZDict = 128 << 20

func newXZ(r io.Reader) (io.Reader, error) {
	return xz.ReaderConfig{SingleStream: true, DictCap: maxXZDict}.NewReader(bufio.NewReader(r))
}

// exeName gives a bare executable the ".exe" Windows needs to run it
// (kind-windows-amd64 -> kind-windows-amd64.exe).
func (w *writer) exeName(name string) string {
	if w.windows && !strings.HasSuffix(strings.ToLower(name), ".exe") {
		return name + ".exe"
	}
	return name
}

type writer struct {
	// windows applies Windows' extra path rules (set from runtime.GOOS;
	// tests may set it to check the rules on any OS).
	windows bool
	root    string
	lim     Limits
	files   int
	bytes   int64
	links   []string // symlinks created, checked once extraction ends
}

func (w *writer) inside(p string) bool {
	return p == w.root || strings.HasPrefix(p, w.root+string(filepath.Separator))
}

// target validates an archive entry name and returns its absolute destination.
func (w *writer) target(name string) (string, error) {
	n := strings.ReplaceAll(name, "\\", "/")
	if n == "" || strings.HasPrefix(n, "/") || (len(n) >= 2 && n[1] == ':') {
		return "", unsafef("absolute path %q", name)
	}
	for _, part := range strings.Split(n, "/") {
		if part == ".." {
			return "", unsafef("path traversal in %q", name)
		}
		if w.windows {
			if err := windowsName(part); err != nil {
				return "", unsafef("%q: %v", name, err)
			}
		}
	}
	clean := filepath.Join(w.root, filepath.FromSlash(n))
	if clean != w.root && !strings.HasPrefix(clean, w.root+string(filepath.Separator)) {
		return "", unsafef("path escapes destination: %q", name)
	}
	return clean, nil
}

// windowsName rejects path components Windows would reinterpret: alternate
// data streams ("file:stream"), device names (CON, NUL, COM1...), and
// trailing dots or spaces that Windows silently strips.
func windowsName(part string) error {
	if part == "" || part == "." {
		return nil
	}
	if strings.ContainsAny(part, `:*?"<>|`) {
		return fmt.Errorf("name not allowed on Windows")
	}
	if strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
		return fmt.Errorf("trailing dot or space")
	}
	base := strings.ToUpper(part)
	if i := strings.Index(base, "."); i >= 0 {
		base = base[:i]
	}
	switch base {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$":
		return fmt.Errorf("reserved device name")
	}
	if len(base) == 4 && (strings.HasPrefix(base, "COM") || strings.HasPrefix(base, "LPT")) && base[3] >= '0' && base[3] <= '9' {
		return fmt.Errorf("reserved device name")
	}
	return nil
}

// mkParents creates the parent directories of path one at a time, and never
// through a symlink. Where a symlink points can depend on entries that come
// later in the archive, so entries are only ever written below real
// directories.
func (w *writer) mkParents(path string) error {
	return w.mkDirs(filepath.Dir(path))
}

func (w *writer) mkDirs(dir string) error {
	rel, err := filepath.Rel(w.root, dir)
	if err != nil || !w.inside(dir) {
		return unsafef("path escapes destination")
	}
	cur := w.root
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if part == "." || part == "" {
			continue
		}
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		switch {
		case errors.Is(err, fs.ErrNotExist):
			if err := os.Mkdir(cur, 0o755); err != nil {
				return err
			}
		case err != nil:
			return err
		case fi.Mode()&os.ModeSymlink != 0:
			return unsafef("entry inside symlinked directory %s", filepath.Base(cur))
		case !fi.IsDir():
			return unsafef("entry inside file %s", filepath.Base(cur))
		}
	}
	return nil
}

// regularInside reports whether path is a regular file reached without
// following any symlink.
func (w *writer) regularInside(path string) bool {
	rel, err := filepath.Rel(w.root, path)
	if err != nil || !w.inside(path) {
		return false
	}
	cur := w.root
	parts := strings.Split(rel, string(filepath.Separator))
	for i, part := range parts {
		cur = filepath.Join(cur, part)
		fi, err := os.Lstat(cur)
		if err != nil || fi.Mode()&os.ModeSymlink != 0 {
			return false
		}
		if i == len(parts)-1 {
			return fi.Mode().IsRegular()
		}
	}
	return false
}

// checkLinks runs once every entry is in place, when symlink targets can no
// longer change. A link must resolve inside the destination; dangling links
// are removed.
func (w *writer) checkLinks() error {
	for _, l := range w.links {
		real, err := filepath.EvalSymlinks(l)
		if errors.Is(err, fs.ErrNotExist) {
			if err := os.Remove(l); err != nil && !errors.Is(err, fs.ErrNotExist) {
				return err
			}
			continue
		}
		if err != nil {
			return unsafef("symlink %s does not resolve: %v", filepath.Base(l), err)
		}
		if !w.inside(real) {
			return unsafef("symlink %s points outside the archive", filepath.Base(l))
		}
	}
	return nil
}

func (w *writer) count() error {
	w.files++
	if w.files > w.lim.MaxFiles {
		return unsafef("more than %d entries", w.lim.MaxFiles)
	}
	return nil
}

func exeMode(m fs.FileMode) fs.FileMode {
	if m&0o111 != 0 {
		return 0o755
	}
	return 0o644
}

func (w *writer) writeFile(path string, r io.Reader, mode fs.FileMode) error {
	if err := w.mkParents(path); err != nil {
		return err
	}
	// Never write through an existing symlink.
	if fi, err := os.Lstat(path); err == nil {
		if fi.Mode()&os.ModeSymlink != 0 {
			return unsafef("refusing to write through symlink %s", filepath.Base(path))
		}
		if fi.IsDir() {
			return unsafef("file entry collides with directory %s", filepath.Base(path))
		}
		_ = os.Remove(path) // duplicate entry: last one wins
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, exeMode(mode))
	if err != nil {
		return err
	}
	limit := w.lim.MaxFileBytes
	if rem := w.lim.MaxTotalBytes - w.bytes; rem < limit {
		limit = rem
	}
	n, err := io.Copy(f, io.LimitReader(r, limit+1))
	cerr := f.Close()
	if err != nil {
		return err
	}
	if cerr != nil {
		return cerr
	}
	w.bytes += n
	if n > limit {
		return unsafef("archive exceeds size limit (possible decompression bomb)")
	}
	return os.Chmod(path, exeMode(mode))
}

func (w *writer) symlink(path, target string) error {
	if filepath.IsAbs(target) || strings.HasPrefix(strings.ReplaceAll(target, "\\", "/"), "/") {
		return unsafef("absolute symlink target %q", target)
	}
	resolved := filepath.Join(filepath.Dir(path), filepath.FromSlash(strings.ReplaceAll(target, "\\", "/")))
	if !w.inside(resolved) {
		return unsafef("symlink %q points outside the archive", target)
	}
	if err := w.mkParents(path); err != nil {
		return err
	}
	if fi, err := os.Lstat(path); err == nil && fi.IsDir() {
		return unsafef("symlink entry collides with directory %s", filepath.Base(path))
	}
	_ = os.Remove(path)
	err := os.Symlink(filepath.FromSlash(strings.ReplaceAll(target, "\\", "/")), path)
	if err != nil && w.windows {
		return nil // Windows needs a privilege for symlinks; archive links are only conveniences
	}
	if err == nil {
		w.links = append(w.links, path)
	}
	return err
}

func (w *writer) tarFile(src string, wrap func(io.Reader) (io.Reader, error)) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	r, err := wrap(f)
	if err != nil {
		return fmt.Errorf("reading archive: %w", err)
	}
	if c, ok := r.(io.Closer); ok {
		defer c.Close()
	}
	tr := tar.NewReader(r)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return fmt.Errorf("reading archive: %w", err)
		}
		if err := w.count(); err != nil {
			return err
		}
		switch h.Typeflag {
		case tar.TypeXGlobalHeader:
			continue
		case tar.TypeDir:
			p, err := w.target(h.Name)
			if err != nil {
				return err
			}
			if err := w.mkDirs(p); err != nil {
				return err
			}
		case tar.TypeReg, tar.TypeRegA:
			p, err := w.target(h.Name)
			if err != nil {
				return err
			}
			if err := w.writeFile(p, tr, fs.FileMode(h.Mode)); err != nil {
				return err
			}
		case tar.TypeSymlink:
			p, err := w.target(h.Name)
			if err != nil {
				return err
			}
			if err := w.symlink(p, h.Linkname); err != nil {
				return err
			}
		case tar.TypeLink:
			p, err := w.target(h.Name)
			if err != nil {
				return err
			}
			lt, err := w.target(h.Linkname)
			if err != nil {
				return err
			}
			// Materialize hard links as copies so they can't alias files
			// outside, and only of regular files already extracted.
			if !w.regularInside(lt) {
				return unsafef("hard link to missing or non-regular target %q", h.Linkname)
			}
			src, err := os.Open(lt)
			if err != nil {
				return unsafef("hard link to missing target %q", h.Linkname)
			}
			err = w.writeFile(p, src, fs.FileMode(h.Mode))
			src.Close()
			if err != nil {
				return err
			}
		default:
			return unsafef("unsupported entry type %q for %q", string(h.Typeflag), h.Name)
		}
	}
}

func (w *writer) zip(src string) error {
	zr, err := zip.OpenReader(src)
	if err != nil {
		return fmt.Errorf("reading archive: %w", err)
	}
	defer zr.Close()
	for _, zf := range zr.File {
		if err := w.count(); err != nil {
			return err
		}
		p, err := w.target(zf.Name)
		if err != nil {
			return err
		}
		mode := zf.Mode()
		switch {
		case mode.IsDir() || strings.HasSuffix(zf.Name, "/"):
			if err := w.mkDirs(p); err != nil {
				return err
			}
		case mode&fs.ModeSymlink != 0:
			rc, err := zf.Open()
			if err != nil {
				return err
			}
			b, err := io.ReadAll(io.LimitReader(rc, 4096))
			rc.Close()
			if err != nil {
				return err
			}
			if err := w.symlink(p, string(b)); err != nil {
				return err
			}
		case mode.IsRegular():
			rc, err := zf.Open()
			if err != nil {
				return err
			}
			err = w.writeFile(p, rc, mode)
			rc.Close()
			if err != nil {
				return err
			}
		default:
			return unsafef("unsupported entry type for %q", zf.Name)
		}
	}
	return nil
}

// single decompresses a one-file asset (tool.gz, tool_linux_amd64.bz2) to
// its name without the compression suffix.
func (w *writer) single(src, name string, dec func(io.Reader) (io.Reader, error)) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	r, err := dec(f)
	if err != nil {
		return fmt.Errorf("reading archive: %w", err)
	}
	if c, ok := r.(io.Closer); ok {
		defer c.Close()
	}
	base := filepath.Base(name)
	p, err := w.target(w.exeName(strings.TrimSuffix(base, filepath.Ext(base))))
	if err != nil {
		return err
	}
	return w.writeFile(p, r, 0o755)
}

func (w *writer) raw(src, name string) error {
	f, err := os.Open(src)
	if err != nil {
		return err
	}
	defer f.Close()
	p, err := w.target(name)
	if err != nil {
		return err
	}
	return w.writeFile(p, f, 0o755)
}
