//go:build !windows

package install

import (
	"os"
	"path/filepath"
)

func placeEntry(target, tmp string) error { return os.Symlink(target, tmp) }

// replaceEntry atomically renames tmp over link. Rollback recreates the
// previous symlink.
func replaceEntry(link, tmp string, exists bool) (undo func(), done func(), err error) {
	prev := ""
	if exists {
		prev, _ = os.Readlink(link)
	}
	if err := os.Rename(tmp, link); err != nil {
		return nil, nil, err
	}
	undo = func() {
		if prev == "" {
			_ = os.Remove(link)
			return
		}
		t := link + ".tuck-new"
		_ = os.Remove(t)
		if os.Symlink(prev, t) == nil {
			_ = os.Rename(t, link)
		}
	}
	return undo, func() {}, nil
}

// managedEntry: a symlink whose target lies inside the store.
func managedEntry(link string, fi os.FileInfo, store string) bool {
	if fi.Mode()&os.ModeSymlink == 0 {
		return false
	}
	t, err := os.Readlink(link)
	if err != nil {
		return false
	}
	if !filepath.IsAbs(t) {
		t = filepath.Join(filepath.Dir(link), t)
	}
	return within(filepath.Clean(t), store)
}

func entryMatches(link string, fi os.FileInfo, target string) (bool, string) {
	if fi.Mode()&os.ModeSymlink == 0 {
		return false, "not a symlink"
	}
	got, err := os.Readlink(link)
	if err != nil {
		return false, err.Error()
	}
	if got != target {
		return false, "points to " + got + ", expected " + target
	}
	if _, err := os.Stat(link); err != nil {
		return false, "broken link"
	}
	return true, ""
}

func removeEntry(link string) error { return os.Remove(link) }
