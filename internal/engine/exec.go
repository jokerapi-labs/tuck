package engine

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/jokerapi-labs/tuck/internal/extract"
	"github.com/jokerapi-labs/tuck/internal/fetch"
	"github.com/jokerapi-labs/tuck/internal/install"
	"github.com/jokerapi-labs/tuck/internal/state"
	"github.com/jokerapi-labs/tuck/internal/verify"
)

// ExecOpts controls installation.
type ExecOpts struct {
	// Force overwrites bin links owned by another package and accepts a
	// changed repository ID.
	Force    bool
	Progress fetch.Progress
	// Pin records the exact tag as pinned after installing.
	Pin bool
}

// maxHistory is how many previous versions stay in the store for rollback.
const maxHistory = 3

// Execute performs the installation described by plan. It is atomic: on any
// failure the previous installation (if any) remains in place.
func (e *Engine) Execute(ctx context.Context, plan *Plan, o ExecOpts) (*state.Package, error) {
	if err := e.Paths.EnsureDirs(); err != nil {
		return nil, err
	}
	lock, err := state.Acquire(e.Paths, 30*time.Second)
	if err != nil {
		return nil, err
	}
	defer lock.Release()
	st, err := state.Load(e.Paths)
	if err != nil {
		return nil, err
	}
	t := plan.Target
	existing, hasExisting := st.Packages[t.Key]
	if plan.RepoID == "" {
		if id, err := t.Provider.RepoID(ctx, t.Repo); err == nil {
			plan.RepoID = id
		} else {
			e.Log("repo id lookup failed: %v", err)
		}
	}

	if hasExisting && existing.RepoID != "" && plan.RepoID != "" && existing.RepoID != plan.RepoID && !o.Force {
		return nil, fmt.Errorf("%s has a different repository ID than when you installed it (%s, now %s).\n"+
			"It may have been transferred to a new owner or deleted and recreated. Re-run with --force if you trust it.", t.Label, existing.RepoID, plan.RepoID)
	}

	archive, sum, err := e.obtain(ctx, plan, o)
	if err != nil {
		return nil, err
	}

	rel := install.StoreRel(t.Key, plan.Tag)
	staging, final, err := install.Stage(e.Paths, rel)
	if err != nil {
		return nil, err
	}
	cleanup := func() { _ = os.RemoveAll(staging) }
	if err := extract.Extract(archive, plan.Asset.Name, staging, extract.Limits{}); err != nil {
		cleanup()
		return nil, fmt.Errorf("unpacking %s: %w", plan.Asset.Name, err)
	}
	bins, err := install.FindBins(staging, t.RepoName(), plan.Bins, e.Platform.OS)
	if err != nil {
		cleanup()
		return nil, err
	}
	for _, b := range bins {
		if owner, ok := st.BinOwner(b.Name); ok && owner.Key != t.Key && !o.Force {
			cleanup()
			return nil, fmt.Errorf("%q is already provided by %s; use --force to take it over", b.Name, owner.Spec)
		}
	}

	for i, b := range bins {
		h, err := fileSHA256(filepath.Join(staging, filepath.FromSlash(b.Path)))
		if err != nil {
			cleanup()
			return nil, err
		}
		bins[i].SHA256 = h
	}
	_, finalExisted := statDir(final)
	if err := install.Commit(staging, final); err != nil {
		cleanup()
		return nil, err
	}
	linker := e.linker(st)
	for _, b := range bins {
		target := filepath.Join(final, filepath.FromSlash(b.Path))
		if err := linker.Link(b.Name, target); err != nil {
			linker.Rollback()
			if !finalExisted {
				_ = os.RemoveAll(final)
			}
			return nil, err
		}
	}

	inst := state.Install{
		Tag: plan.Tag, Commit: plan.Commit, Asset: plan.Asset.Name, AssetURL: plan.Asset.URL,
		Trust: plan.Trust, StoreDir: rel, Bins: bins, Installed: time.Now().UTC(),
		Checksum: "sha256:" + sum,
	}
	if plan.Checksum != nil {
		inst.Checksum = plan.Checksum.String()
		if plan.Checksum.Algo != verify.SHA256 {
			inst.Checksum = plan.Checksum.String() // keep the algorithm the publisher used
		}
	}
	pkg := state.Package{
		Key: t.Key, Spec: t.Label, Alias: t.Alias, HostURL: t.Host.URL, Type: t.Host.Type, Path: t.Repo.Path,
		RepoID: plan.RepoID, Current: inst, AssetGlob: plan.AssetGlob, WantBins: plan.Bins,
	}
	if hasExisting {
		pkg.Pinned = existing.Pinned
		pkg.History = mergeHistory(existing, inst)
		// Unlink executables the new version no longer provides.
		for _, ob := range existing.Current.Bins {
			if !hasBin(bins, ob.Name) {
				_ = install.Unlink(e.Paths, ob.Name, e.binTarget(existing.Current, ob))
			}
		}
	}
	if o.Pin {
		pkg.Pinned = plan.Tag
	}
	st.Packages[t.Key] = pkg
	if err := st.Save(e.Paths); err != nil {
		linker.Rollback()
		return nil, fmt.Errorf("saving state: %w", err)
	}
	linker.Commit()
	e.pruneHistory(&pkg)
	st.Packages[t.Key] = pkg
	_ = st.Save(e.Paths)
	return &pkg, nil
}

// linker returns a Linker that may replace bin entries owned by any
// installed package (bin conflicts between packages are checked earlier).
func (e *Engine) linker(st *state.State) *install.Linker {
	l := install.NewLinker(e.Paths)
	l.Owned = func(name string) bool { _, ok := st.BinOwner(name); return ok }
	return l
}

// binTarget is the store file a package's bin entry points to.
func (e *Engine) binTarget(in state.Install, b state.Bin) string {
	return filepath.Join(e.Paths.Store, filepath.FromSlash(in.StoreDir), filepath.FromSlash(b.Path))
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func statDir(p string) (os.FileInfo, bool) {
	fi, err := os.Lstat(p)
	return fi, err == nil
}

func hasBin(bins []state.Bin, name string) bool {
	for _, b := range bins {
		if b.Name == name {
			return true
		}
	}
	return false
}

// mergeHistory pushes the previous current install onto history, dropping any
// entry for the tag being installed now.
func mergeHistory(old state.Package, now state.Install) []state.Install {
	var h []state.Install
	if old.Current.Tag != now.Tag {
		h = append(h, old.Current)
	}
	for _, i := range old.History {
		if i.Tag != now.Tag && (len(h) == 0 || i.Tag != h[0].Tag) {
			h = append(h, i)
		}
	}
	return h
}

// pruneHistory removes store directories beyond maxHistory and trims history.
func (e *Engine) pruneHistory(p *state.Package) {
	if len(p.History) <= maxHistory {
		return
	}
	for _, old := range p.History[maxHistory:] {
		if old.StoreDir != p.Current.StoreDir {
			_ = os.RemoveAll(filepath.Join(e.Paths.Store, old.StoreDir))
		}
	}
	p.History = p.History[:maxHistory]
}

// obtain returns a verified local copy of the asset and its SHA-256.
func (e *Engine) obtain(ctx context.Context, plan *Plan, o ExecOpts) (path, sha string, err error) {
	if plan.Checksum != nil {
		if p, ok := fetch.Lookup(e.Paths, *plan.Checksum, plan.Asset.Name); ok {
			e.Log("using cached %s", plan.Asset.Name)
			return p, plan.Checksum.Hex, nil
		}
	}
	rc, err := e.open(ctx, plan.Target, plan.Asset)
	if err != nil {
		return "", "", wrapAccess(err, plan.Target)
	}
	defer rc.Close()
	tmpDir := filepath.Join(e.Paths.Cache, "tmp")
	if err := os.MkdirAll(tmpDir, 0o700); err != nil {
		return "", "", err
	}
	tmp := filepath.Join(tmpDir, fmt.Sprintf("dl-%d-%d", os.Getpid(), time.Now().UnixNano()))
	res, err := fetch.Download(rc, tmp, 0, plan.Asset.Size, o.Progress)
	if err != nil {
		return "", "", err
	}
	if plan.Checksum != nil {
		f, oerr := os.Open(res.Path)
		if oerr != nil {
			_ = os.Remove(res.Path)
			return "", "", oerr
		}
		verr := verify.Check(f, plan.Asset.Name, *plan.Checksum)
		f.Close()
		if verr != nil {
			_ = os.Remove(res.Path)
			var mm *verify.MismatchError
			if errors.As(verr, &mm) {
				return "", "", fmt.Errorf("%w\nThe download does not match the published checksum. Nothing was installed.", verr)
			}
			return "", "", verr
		}
	}
	cached, err := fetch.Store(e.Paths, res, plan.Asset.Name)
	if err != nil {
		return "", "", err
	}
	return cached, res.SHA256, nil
}

// Remove uninstalls a package: unlinks its executables and deletes its store
// directory. It never touches remote repositories.
func (e *Engine) Remove(name string) (state.Package, error) {
	lock, err := state.Acquire(e.Paths, 30*time.Second)
	if err != nil {
		return state.Package{}, err
	}
	defer lock.Release()
	st, err := state.Load(e.Paths)
	if err != nil {
		return state.Package{}, err
	}
	pkg, err := st.Find(name)
	if err != nil {
		return state.Package{}, err
	}
	var problems []string
	for _, b := range pkg.Current.Bins {
		if err := install.Unlink(e.Paths, b.Name, e.binTarget(pkg.Current, b)); err != nil {
			problems = append(problems, err.Error())
		}
	}
	dir := filepath.Join(e.Paths.Store, filepath.FromSlash(pkg.Key))
	if !strings.HasPrefix(dir, e.Paths.Store+string(filepath.Separator)) {
		return pkg, fmt.Errorf("refusing to delete %s: outside the store", dir)
	}
	if err := os.RemoveAll(dir); err != nil {
		return pkg, err
	}
	pruneEmptyParents(filepath.Dir(dir), e.Paths.Store)
	delete(st.Packages, pkg.Key)
	if err := st.Save(e.Paths); err != nil {
		return pkg, err
	}
	if len(problems) > 0 {
		return pkg, fmt.Errorf("removed, with warnings: %s", strings.Join(problems, "; "))
	}
	return pkg, nil
}

// Rollback switches a package back to its previous installed version.
func (e *Engine) Rollback(name string) (state.Package, error) {
	lock, err := state.Acquire(e.Paths, 30*time.Second)
	if err != nil {
		return state.Package{}, err
	}
	defer lock.Release()
	st, err := state.Load(e.Paths)
	if err != nil {
		return state.Package{}, err
	}
	pkg, err := st.Find(name)
	if err != nil {
		return state.Package{}, err
	}
	if len(pkg.History) == 0 {
		return pkg, fmt.Errorf("%s has no previous version to roll back to", pkg.Spec)
	}
	prev := pkg.History[0]
	dir := filepath.Join(e.Paths.Store, prev.StoreDir)
	if _, err := os.Stat(dir); err != nil {
		return pkg, fmt.Errorf("previous version %s is no longer in the store (it was tidied); reinstall it with `tuck in %s@%s`", prev.Tag, pkg.Spec, prev.Tag)
	}
	linker := e.linker(st)
	for _, b := range prev.Bins {
		if err := linker.Link(b.Name, filepath.Join(dir, filepath.FromSlash(b.Path))); err != nil {
			linker.Rollback()
			return pkg, err
		}
	}
	for _, ob := range pkg.Current.Bins {
		if !hasBin(prev.Bins, ob.Name) {
			_ = install.Unlink(e.Paths, ob.Name, e.binTarget(pkg.Current, ob))
		}
	}
	cur := pkg.Current
	pkg.Current = prev
	pkg.History = append([]state.Install{cur}, pkg.History[1:]...)
	pkg.Pinned = prev.Tag // stay on the rolled-back version until the user unpins
	st.Packages[pkg.Key] = pkg
	if err := st.Save(e.Paths); err != nil {
		linker.Rollback()
		return pkg, err
	}
	linker.Commit()
	return pkg, nil
}

// SetPin pins or unpins a package without changing what is installed.
func (e *Engine) SetPin(name, tag string) (state.Package, error) {
	lock, err := state.Acquire(e.Paths, 30*time.Second)
	if err != nil {
		return state.Package{}, err
	}
	defer lock.Release()
	st, err := state.Load(e.Paths)
	if err != nil {
		return state.Package{}, err
	}
	pkg, err := st.Find(name)
	if err != nil {
		return state.Package{}, err
	}
	pkg.Pinned = tag
	st.Packages[pkg.Key] = pkg
	return pkg, st.Save(e.Paths)
}

// Download fetches and verifies a plan's asset into the cache without
// installing it (used by self-update). It returns the local path.
func (e *Engine) Download(ctx context.Context, plan *Plan, prog fetch.Progress) (string, error) {
	if err := e.Paths.EnsureDirs(); err != nil {
		return "", err
	}
	path, _, err := e.obtain(ctx, plan, ExecOpts{Progress: prog})
	return path, err
}

// pruneEmptyParents removes now-empty directories from dir up to (not
// including) root.
func pruneEmptyParents(dir, root string) {
	for dir != root && strings.HasPrefix(dir, root+string(filepath.Separator)) {
		if err := os.Remove(dir); err != nil { // fails if not empty
			return
		}
		dir = filepath.Dir(dir)
	}
}
