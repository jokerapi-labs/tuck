//go:build windows

package install

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"time"
)

// placeEntry hard-links target (no privilege needed, no extra disk), or
// copies it when the store is on another volume.
func placeEntry(target, tmp string) error {
	if err := os.Link(target, tmp); err == nil {
		return nil
	}
	return copyFile(target, tmp)
}

func copyFile(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o755)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		os.Remove(dst)
		return err
	}
	return out.Close()
}

// replaceEntry moves the old entry aside (allowed even while it is running)
// and renames tmp into place. Commit deletes the old entry when possible;
// one still running is removed by a later `tuck tidy`.
func replaceEntry(link, tmp string, exists bool) (undo func(), done func(), err error) {
	aside := ""
	if exists {
		aside = fmt.Sprintf("%s.tuck-prev-%d", link, time.Now().UnixNano())
		if err := os.Rename(link, aside); err != nil {
			return nil, nil, fmt.Errorf("cannot replace %s (is it in use?): %w", link, err)
		}
	}
	if err := os.Rename(tmp, link); err != nil {
		if aside != "" {
			_ = os.Rename(aside, link)
		}
		return nil, nil, err
	}
	undo = func() {
		_ = os.Remove(link)
		if aside != "" {
			_ = os.Rename(aside, link)
		}
	}
	done = func() {
		if aside != "" {
			_ = os.Remove(aside)
		}
	}
	return undo, done, nil
}

// managedEntry: Windows entries are plain files; ownership comes from state
// (Linker.Owned) or from matching the store file (entryMatches).
func managedEntry(link string, fi os.FileInfo, store string) bool { return false }

func entryMatches(link string, fi os.FileInfo, target string) (bool, string) {
	ti, err := os.Stat(target)
	if err != nil {
		return false, "store file missing"
	}
	if os.SameFile(fi, ti) {
		return true, ""
	}
	if fi.Size() == ti.Size() && sameContent(link, target) {
		return true, ""
	}
	return false, "differs from the installed file " + target
}

func sameContent(a, b string) bool {
	h := func(p string) []byte {
		f, err := os.Open(p)
		if err != nil {
			return nil
		}
		defer f.Close()
		s := sha256.New()
		if _, err := io.Copy(s, f); err != nil {
			return nil
		}
		return s.Sum(nil)
	}
	x, y := h(a), h(b)
	return x != nil && string(x) == string(y)
}

func removeEntry(link string) error {
	if err := os.Remove(link); err == nil {
		return nil
	}
	// A running executable cannot be deleted, but it can be renamed.
	return os.Rename(link, fmt.Sprintf("%s.tuck-prev-%d", link, time.Now().UnixNano()))
}
