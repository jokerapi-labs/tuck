package engine

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jokerapi-labs/tuck/internal/assets"
	"github.com/jokerapi-labs/tuck/internal/config"
	"github.com/jokerapi-labs/tuck/internal/fetch"
	"github.com/jokerapi-labs/tuck/internal/platform"
	"github.com/jokerapi-labs/tuck/internal/project"
	"github.com/jokerapi-labs/tuck/internal/spec"
	"github.com/jokerapi-labs/tuck/internal/state"
	"github.com/jokerapi-labs/tuck/internal/verify"
	"github.com/jokerapi-labs/tuck/internal/version"
)

// SpecFor builds the spec text for a tuck.toml entry.
func SpecFor(tool, ref string) string {
	if ref == "" || ref == "latest" {
		return tool
	}
	return tool + "@" + ref
}

// LockOpts configures `tuck lock`.
type LockOpts struct {
	AllowUnverified bool
	// Only restricts locking to these tool specs (empty = all).
	Only []string
}

// LockResult is the outcome for one tool.
type LockResult struct {
	Tool     string
	Tag      string
	Warnings []string
	Err      error
}

// Lock resolves every tool in the project file for every platform and writes
// tuck.lock next to it. Existing entries for tools not being re-locked are kept.
func (e *Engine) Lock(ctx context.Context, pf *project.File, lockPath string, o LockOpts) ([]LockResult, error) {
	lock, err := project.LoadLock(lockPath)
	if err != nil {
		if !project.IsMissing(err) {
			return nil, err
		}
		lock = project.NewLock()
	}
	only := map[string]bool{}
	for _, n := range o.Only {
		only[n] = true
	}
	var results []LockResult
	failed := false
	for _, tool := range pf.ToolNames() {
		if len(only) > 0 && !only[tool] {
			continue
		}
		res := LockResult{Tool: tool}
		entry, key, warns, err := e.lockTool(ctx, tool, pf.Tools[tool], pf.Platforms, o)
		res.Warnings = warns
		if err != nil {
			res.Err, failed = err, true
		} else {
			res.Tag = entry.Tag
			lock.Tools[key] = entry
		}
		results = append(results, res)
	}
	if failed {
		return results, errors.New("lock not written: fix the errors above")
	}
	// Drop entries whose tool left tuck.toml.
	wanted := map[string]bool{}
	for _, tool := range pf.ToolNames() {
		for k, v := range lock.Tools {
			if v.Spec == tool {
				wanted[k] = true
			}
		}
	}
	for k := range lock.Tools {
		if !wanted[k] {
			delete(lock.Tools, k)
		}
	}
	return results, lock.Save(lockPath)
}

func (e *Engine) lockTool(ctx context.Context, tool, ref string, platforms []string, o LockOpts) (project.ToolLock, string, []string, error) {
	var warns []string
	s, err := spec.Parse(SpecFor(tool, ref))
	if err != nil {
		return project.ToolLock{}, "", nil, err
	}
	if s.Ref.Kind == spec.RefCommit {
		return project.ToolLock{}, "", nil, ErrCommitRef
	}
	sel, err := e.SelectHost(ctx, s)
	if err != nil {
		return project.ToolLock{}, "", nil, err
	}
	if err := e.portable(sel); err != nil {
		return project.ToolLock{}, "", nil, err
	}
	target, err := e.TargetFor(sel)
	if err != nil {
		return project.ToolLock{}, "", nil, err
	}
	target.Spec = s
	entry := project.ToolLock{Spec: tool, Ref: ref, Host: sel.Host.URL, Type: sel.Host.Type, Path: sel.Path, Platforms: map[string]project.PlatformLock{}}
	if entry.Ref == "" {
		entry.Ref = "latest"
	}
	// Resolve the release once. Which platforms it publishes for does not
	// matter here: a tool may lack builds for any of them, including the
	// first one listed.
	base, err := e.resolvePlan(ctx, target, s.Ref, PlanOpts{AllowUnverified: o.AllowUnverified})
	if err != nil {
		return entry, "", warns, err
	}
	key := base.Target.Key
	entry.Tag, entry.Commit, entry.RepoID = base.Tag, base.Commit, base.RepoID
	warns = append(warns, base.Warnings...)
	for _, pk := range platforms {
		pl, ok := platform.Parse(pk)
		if !ok {
			return entry, "", warns, fmt.Errorf("unknown platform %q in tuck.toml", pk)
		}
		plan, err := e.BuildPlan(ctx, s, PlanOpts{Platform: &pl, AllowUnverified: o.AllowUnverified, Base: base})
		if err != nil {
			if isNoAsset(err) {
				warns = append(warns, fmt.Sprintf("%s: no asset for %s (skipped)", tool, pk))
				continue
			}
			var amb *assets.AmbiguousError
			if errors.As(err, &amb) {
				warns = append(warns, fmt.Sprintf("%s: %s has several candidate assets (%s); skipped, so `tuck sync` will not install it there",
					tool, pk, strings.Join(amb.Candidates, ", ")))
				continue
			}
			// Anything else (no checksum, sources that disagree, a failed
			// download) must not silently drop a platform from the lock.
			return entry, "", warns, fmt.Errorf("%w\n(while locking %s)", err, pk)
		}
		if entry.Bins == nil {
			entry.Bins = plan.Bins
		}
		pLock := project.PlatformLock{Asset: plan.Asset.Name, URL: plan.Asset.URL, Trust: plan.Trust, Size: plan.Asset.Size}
		if plan.Checksum != nil {
			pLock.Checksum = plan.Checksum.String()
		} else {
			sum, err := e.hashAsset(ctx, plan)
			if err != nil {
				return entry, "", warns, err
			}
			pLock.Checksum = "sha256:" + sum
		}
		entry.Platforms[pk] = pLock
		warns = append(warns, plan.Warnings...)
	}
	if len(entry.Platforms) == 0 {
		return entry, "", warns, fmt.Errorf("no platform could be locked (tried %s; see the warnings above)", strings.Join(platforms, ", "))
	}
	return entry, key, warns, nil
}

func isNoAsset(err error) bool {
	m := err.Error()
	var nm *assets.NoMatchError
	return errors.As(err, &nm) || strings.Contains(m, "does not publish for") || strings.Contains(m, "manifest expects asset")
}

func firstLine(err error) string { return strings.SplitN(err.Error(), "\n", 2)[0] }

// hashAsset downloads an asset only to compute its SHA-256 (tier-0 locking).
func (e *Engine) hashAsset(ctx context.Context, plan *Plan) (string, error) {
	rc, err := e.open(ctx, plan.Target, plan.Asset)
	if err != nil {
		return "", err
	}
	defer rc.Close()
	dir := filepath.Join(e.Paths.Cache, "tmp")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return "", err
	}
	tmp := filepath.Join(dir, fmt.Sprintf("hash-%d", os.Getpid()))
	res, err := fetch.Download(rc, tmp, 0, plan.Asset.Size, nil)
	if err != nil {
		return "", err
	}
	_ = os.Remove(res.Path)
	return res.SHA256, nil
}

// LockProblem describes how tuck.toml and tuck.lock disagree.
type LockProblem struct{ Tool, Reason string }

// portable refuses project tools that only resolve through the user's own
// aliases, which teammates and CI would not have.
func (e *Engine) portable(sel HostSel) error {
	if !e.Scope.IsProject() || sel.Alias == "" || e.Scope.Origin(sel.Alias) != config.OriginUser {
		return nil
	}
	return fmt.Errorf("%s: is your personal host alias; declare it in tuck.toml so everyone resolves it the same way:\n  [hosts.%s]\n  type = %q\n  url = %q", sel.Alias, sel.Alias, sel.Host.Type, sel.Host.URL)
}

// CheckLock verifies that every tool in the project file is satisfied by the
// lock, including that each tool still resolves to the host and repository
// the lock records. It uses no network.
func (e *Engine) CheckLock(ctx context.Context, pf *project.File, lock *project.Lock) []LockProblem {
	var probs []LockProblem
	for _, tool := range pf.ToolNames() {
		ref := pf.Tools[tool]
		var found *project.ToolLock
		for _, t := range lock.Tools {
			t := t
			if t.Spec == tool {
				found = &t
			}
		}
		var where string
		if s, err := spec.Parse(tool); err != nil {
			probs = append(probs, LockProblem{tool, err.Error()})
			continue
		} else if sel, err := e.SelectHost(ctx, s); err != nil {
			probs = append(probs, LockProblem{tool, firstLine(err)})
			continue
		} else if err := e.portable(sel); err != nil {
			probs = append(probs, LockProblem{tool, firstLine(err)})
			continue
		} else {
			where = state.Key(sel.Host.URL, sel.Host.Type, sel.Path)
		}
		switch {
		case found == nil:
			probs = append(probs, LockProblem{tool, "not in tuck.lock"})
		case found.Host != "" && state.Key(found.Host, found.Type, found.Path) != where:
			probs = append(probs, LockProblem{tool, fmt.Sprintf("tuck.lock has it from %s/%s, but tuck.toml now resolves it to %s", found.Host, found.Path, where)})
		case ref != "" && ref != "latest" && found.Ref != ref:
			probs = append(probs, LockProblem{tool, fmt.Sprintf("tuck.toml asks for %s but tuck.lock was made for %s", ref, found.Ref)})
		case ref != "" && ref != "latest" && !sameVersion(found.Tag, ref):
			probs = append(probs, LockProblem{tool, fmt.Sprintf("tuck.lock has %s, tuck.toml asks for %s", found.Tag, ref)})
		}
	}
	return probs
}

func sameVersion(tag, ref string) bool {
	if tag == ref {
		return true
	}
	a, b := version.Parse(tag), version.Parse(ref)
	return a.Valid && b.Valid && version.Compare(a, b) == 0 && a.Pre == b.Pre
}

// SyncResult is the outcome for one locked tool.
type SyncResult struct {
	Tool    string
	Tag     string
	Skipped bool // already installed exactly
	Err     error
}

// SyncPending lists the lock entries Sync would install (not already present).
func (e *Engine) SyncPending(lock *project.Lock, only []string) []project.ToolLock {
	pk := e.Platform.String()
	st, _ := state.Load(e.Paths)
	var out []project.ToolLock
	keys := make([]string, 0, len(lock.Tools))
	for k := range lock.Tools {
		keys = append(keys, k)
	}
	sortStrings(keys)
	for _, key := range keys {
		t := lock.Tools[key]
		if len(only) > 0 && !contains(only, t.Spec) {
			continue
		}
		pl, ok := t.Platforms[pk]
		if !ok {
			continue
		}
		if cur, ok := st.Packages[key]; ok && cur.Current.Tag == t.Tag && cur.Current.Commit == t.Commit && cur.Current.Checksum == pl.Checksum {
			continue
		}
		if t.Host == "" {
			t.Host, t.Path = "(unrecorded)", t.Spec
		}
		out = append(out, t)
	}
	return out
}

// Sync installs exactly what tuck.lock records for the current platform.
func (e *Engine) Sync(ctx context.Context, lock *project.Lock, only []string, o ExecOpts) []SyncResult {
	pk := e.Platform.String()
	st, _ := state.Load(e.Paths)
	var out []SyncResult
	keys := make([]string, 0, len(lock.Tools))
	for k := range lock.Tools {
		keys = append(keys, k)
	}
	sortStrings(keys)
	for _, key := range keys {
		t := lock.Tools[key]
		if len(only) > 0 && !contains(only, t.Spec) {
			continue
		}
		r := SyncResult{Tool: t.Spec, Tag: t.Tag}
		pl, ok := t.Platforms[pk]
		if !ok {
			r.Err = fmt.Errorf("tuck.lock has nothing for %s: either %s %s publishes no asset for it (`tuck lock` says so when it skips a platform), or %s is missing from `platforms` in tuck.toml (add it, then run `tuck lock`)", pk, t.Spec, t.Tag, pk)
			out = append(out, r)
			continue
		}
		if cur, ok := st.Packages[key]; ok && cur.Current.Tag == t.Tag && cur.Current.Commit == t.Commit && cur.Current.Checksum == pl.Checksum {
			r.Skipped = true
			out = append(out, r)
			continue
		}
		c, err := parseChecksum(pl.Checksum)
		if err != nil {
			r.Err = err
			out = append(out, r)
			continue
		}
		target, err := e.lockTarget(ctx, key, t)
		if err != nil {
			r.Err = err
			out = append(out, r)
			continue
		}
		plan, err := e.BuildPlanFor(ctx, target, spec.Ref{}, PlanOpts{Expect: &Expectation{
			Tag: t.Tag, Commit: t.Commit, Asset: pl.Asset, Checksum: c, Trust: pl.Trust, RepoID: t.RepoID,
			URL: pl.URL, Size: pl.Size, Bins: t.Bins,
		}, AllowUnverified: true})
		if err != nil {
			r.Err = err
			out = append(out, r)
			continue
		}
		if _, err := e.Execute(ctx, plan, o); err != nil {
			r.Err = err
		}
		out = append(out, r)
	}
	return out
}

// lockTarget builds the target a lock entry pins. The host comes from the
// lock itself; the spec is only consulted for the alias (credentials), and
// only when it still names the same host.
func (e *Engine) lockTarget(ctx context.Context, key string, t project.ToolLock) (Target, error) {
	s, err := spec.Parse(t.Spec)
	if err != nil {
		return Target{}, err
	}
	sel, selErr := e.SelectHost(ctx, s)
	if t.Host == "" { // lock written before hosts were recorded
		if selErr != nil {
			return Target{}, selErr
		}
	} else {
		if selErr != nil || state.Key(sel.Host.URL, sel.Host.Type, sel.Path) != state.Key(t.Host, t.Type, t.Path) {
			return Target{}, fmt.Errorf("tuck.lock pins %s/%s but %s does not resolve there; run `tuck lock`", t.Host, t.Path, t.Spec)
		}
	}
	if state.Key(sel.Host.URL, sel.Host.Type, sel.Path) != key {
		return Target{}, fmt.Errorf("tuck.lock entry %s does not match its tool %s; run `tuck lock`", key, t.Spec)
	}
	target, err := e.TargetFor(sel)
	target.Spec = s
	return target, err
}

// parseChecksum reads a lockfile checksum. tuck.lock is shared, reviewable
// input, so anything but a well-formed digest is rejected: the hex later
// names a cache path.
func parseChecksum(s string) (verify.Checksum, error) {
	c, err := verify.ParseDigest(s)
	if err != nil {
		return verify.Checksum{}, fmt.Errorf("tuck.lock: %w", err)
	}
	c.Source = "lockfile"
	return c, nil
}

func contains(l []string, s string) bool {
	for _, x := range l {
		if x == s {
			return true
		}
	}
	return false
}

func sortStrings(s []string) { sort.Strings(s) }
