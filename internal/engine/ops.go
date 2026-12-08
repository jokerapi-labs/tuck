package engine

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/jokerapi-labs/tuck/internal/auth"
	"github.com/jokerapi-labs/tuck/internal/config"
	"github.com/jokerapi-labs/tuck/internal/fetch"
	"github.com/jokerapi-labs/tuck/internal/install"
	"github.com/jokerapi-labs/tuck/internal/spec"
	"github.com/jokerapi-labs/tuck/internal/state"
	"github.com/jokerapi-labs/tuck/internal/version"
)

// Update statuses.
const (
	StatusAvailable = "available"
	StatusCurrent   = "up-to-date"
	StatusPinned    = "pinned"
	StatusError     = "error"
)

// UpdateResult is the outcome of checking one package for a newer version.
type UpdateResult struct {
	Pkg    state.Package
	From   string
	To     string
	Status string
	Err    error
	Plan   *Plan // set when Status == StatusAvailable
}

// CheckUpdates determines what `tuck up` would change. It touches nothing.
// names empty means every installed package.
func (e *Engine) CheckUpdates(ctx context.Context, names []string) ([]UpdateResult, error) {
	st, err := state.Load(e.Paths)
	if err != nil {
		return nil, err
	}
	var pkgs []state.Package
	if len(names) == 0 {
		pkgs = st.Sorted()
	} else {
		for _, n := range names {
			p, err := st.Find(n)
			if err != nil {
				return nil, err
			}
			pkgs = append(pkgs, p)
		}
	}
	var out []UpdateResult
	for _, p := range pkgs {
		r := UpdateResult{Pkg: p, From: p.Current.Tag}
		if p.Pinned != "" {
			r.Status, r.To = StatusPinned, p.Pinned
			out = append(out, r)
			continue
		}
		t, err := e.PackageTarget(p)
		if err != nil {
			r.Status, r.Err = StatusError, fmt.Errorf("cannot re-resolve %s: %w", p.Spec, err)
			out = append(out, r)
			continue
		}
		plan, err := e.BuildPlanFor(ctx, t, spec.Ref{Kind: spec.RefLatest}, PlanOpts{AssetGlob: p.AssetGlob, Bins: p.WantBins, AllowUnverified: p.Current.Trust == state.T0, SkipRepoID: true})
		if err != nil {
			r.Status, r.Err = StatusError, err
			out = append(out, r)
			continue
		}
		r.To = plan.Tag
		cur, nw := version.Parse(p.Current.Tag), version.Parse(plan.Tag)
		switch {
		case plan.Tag == p.Current.Tag:
			r.Status = StatusCurrent
		case cur.Valid && nw.Valid && version.Compare(nw, cur) <= 0:
			r.Status = StatusCurrent // never downgrade
		default:
			r.Status, r.Plan = StatusAvailable, plan
		}
		out = append(out, r)
	}
	return out, nil
}

// List returns installed packages.
func (e *Engine) List() ([]state.Package, error) {
	st, err := state.Load(e.Paths)
	if err != nil {
		return nil, err
	}
	return st.Sorted(), nil
}

// TidyResult reports what Tidy removed.
type TidyResult struct {
	CacheBytes int64
	Dirs       []string
}

// Tidy deletes cached downloads, interrupted staging directories, and store
// versions no longer referenced by state.
func (e *Engine) Tidy() (TidyResult, error) {
	var r TidyResult
	lock, err := stateLock(e)
	if err != nil {
		return r, err
	}
	defer lock.Release()
	st, err := state.Load(e.Paths)
	if err != nil {
		return r, err
	}
	if r.CacheBytes, err = fetch.TidyCache(e.Paths); err != nil {
		return r, err
	}
	_ = os.RemoveAll(filepath.Join(e.Paths.Cache, "tmp"))
	install.TidyBin(e.Paths)
	for _, p := range st.Packages {
		keep := map[string]bool{filepath.Base(p.Current.StoreDir): true}
		for _, h := range p.History {
			keep[filepath.Base(h.StoreDir)] = true
		}
		dir := filepath.Join(e.Paths.Store, filepath.FromSlash(p.Key))
		ents, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, en := range ents {
			if !keep[en.Name()] {
				if err := os.RemoveAll(filepath.Join(dir, en.Name())); err == nil {
					r.Dirs = append(r.Dirs, filepath.Join(p.Key, en.Name()))
				}
			}
		}
	}
	return r, nil
}

func stateLock(e *Engine) (*state.Lock, error) {
	if err := e.Paths.EnsureDirs(); err != nil {
		return nil, err
	}
	return state.Acquire(e.Paths, 30e9)
}

// Check is one doctor finding.
type Check struct {
	Name   string `json:"name"`
	Status string `json:"status"` // ok | warn | fail
	Detail string `json:"detail"`
	Hint   string `json:"hint,omitempty"`
}

// Doctor inspects the installation. offline skips network checks.
func (e *Engine) Doctor(ctx context.Context, offline bool) []Check {
	var out []Check
	add := func(name, status, detail, hint string) { out = append(out, Check{name, status, detail, hint}) }

	add("platform", "ok", e.Platform.String(), "")
	if err := e.Paths.EnsureDirs(); err != nil {
		add("home", "fail", fmt.Sprintf("%s: %v", e.Paths.Home, err), "check permissions or set TUCK_HOME")
	} else {
		add("home", "ok", e.Paths.Home, "")
	}

	onPath := false
	binReal, _ := filepath.EvalSymlinks(e.Paths.Bin)
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if d == e.Paths.Bin {
			onPath = true
		} else if r, err := filepath.EvalSymlinks(d); err == nil && r == binReal && binReal != "" {
			onPath = true
		}
	}
	if onPath {
		add("PATH", "ok", e.Paths.Bin+" is on PATH", "")
	} else {
		add("PATH", "warn", e.Paths.Bin+" is not on PATH", "run `tuck setup` to add it")
	}

	def, src := e.Scope.Default()
	if h, ok := e.Scope.Lookup(def); !ok {
		add("default host", "fail", fmt.Sprintf("%q (from %s) is not a known host", def, src), "add it with `tuck host add`, or change it with `tuck host default`")
	} else {
		add("default host", "ok", fmt.Sprintf("%s = %s (from %s)", def, h.URL, src), "")
	}
	for _, en := range e.Scope.Entries() {
		_, tsrc := e.Auth.Token(e.credRef(en.Alias, en.Host))
		if en.Origin == config.OriginBuiltin && tsrc == auth.SourceNone {
			continue // builtins without credentials are not worth a line
		}
		name := "host " + en.Alias
		detail := fmt.Sprintf("%s %s, ", en.Host.Type, en.Host.URL)
		if tsrc == auth.SourceNone {
			detail += "no token (anonymous)"
		} else {
			detail += "token from " + string(tsrc)
		}
		switch {
		case en.Host.Insecure:
			add(name, "warn", detail+", plain http allowed", "anyone on the network can read or alter traffic to this host; prefer https")
		default:
			add(name, "ok", detail, "")
		}
	}

	st, err := state.Load(e.Paths)
	if err != nil {
		add("state", "fail", err.Error(), "")
		return out
	}
	add("state", "ok", fmt.Sprintf("%d package(s) installed", len(st.Packages)), "")
	for _, p := range st.Sorted() {
		dir := filepath.Join(e.Paths.Store, p.Current.StoreDir)
		if _, err := os.Stat(dir); err != nil {
			add("package "+p.Spec, "fail", "store directory missing: "+dir, fmt.Sprintf("reinstall: tuck in %s@%s --force", p.Spec, p.Current.Tag))
			continue
		}
		bad := ""
		for _, b := range p.Current.Bins {
			if ok, why := install.LinkOK(e.Paths, b.Name, filepath.Join(dir, filepath.FromSlash(b.Path))); !ok {
				bad = b.Name + ": " + why
			}
		}
		if bad != "" {
			add("package "+p.Spec, "fail", bad, fmt.Sprintf("repair: tuck in %s@%s --force", p.Spec, p.Current.Tag))
		} else {
			add("package "+p.Spec, "ok", p.Current.Tag, "")
		}
	}
	if state.Busy(e.Paths) {
		add("lock", "warn", "another tuck process is changing installs right now", "")
	}
	if _, serr := e.Auth.Store.Get("https://tuck.invalid"); serr != nil {
		add("credentials", "warn", "OS keychain unavailable: "+serr.Error(), "set TUCK_TOKEN_<HOST> or GITHUB_TOKEN/GITLAB_TOKEN instead")
	} else {
		add("credentials", "ok", "OS keychain available", "")
	}
	if !offline {
		req, _ := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/rate_limit", nil)
		req.Header.Set("User-Agent", UserAgent())
		if tok, _ := e.Auth.Token(e.credRef("gh", config.Host{URL: "https://github.com"})); tok != "" {
			req.Header.Set("Authorization", "Bearer "+tok)
		}
		resp, err := e.HTTP.Do(req)
		switch {
		case err != nil:
			add("network", "warn", "cannot reach api.github.com: "+strings.Split(err.Error(), "?")[0], "check your connection or proxy settings")
		default:
			resp.Body.Close()
			status, detail, fix := rateLimitCheck(resp.Header.Get("X-RateLimit-Remaining"), resp.Header.Get("X-RateLimit-Limit"), resp.Header.Get("X-RateLimit-Reset"))
			add("network", status, detail, fix)
		}
	}
	return out
}

// rateLimitCheck turns GitHub's rate-limit headers into a doctor check. It
// warns when requests are used up or nearly so, since installs will then fail.
func rateLimitCheck(remaining, limit, reset string) (status, detail, fix string) {
	rem, rerr := strconv.Atoi(remaining)
	lim, lerr := strconv.Atoi(limit)
	if rerr != nil || lerr != nil || lim <= 0 {
		return "ok", "github reachable", ""
	}
	anon := lim <= 60
	detail = fmt.Sprintf("github reachable; %d of %d API requests left this hour", rem, lim)
	if anon {
		detail = fmt.Sprintf("github reachable; %d of %d anonymous API requests left this hour", rem, lim)
		fix = "authenticate for 5000 requests an hour: tuck auth login gh (or set GH_TOKEN)"
	}
	// An install takes about two requests; below ten, a few commands exhaust it.
	if rem >= 10 && rem*10 >= lim {
		return "ok", detail, fix
	}
	if secs, err := strconv.ParseInt(reset, 10, 64); err == nil && secs > 0 {
		detail += "; resets at " + time.Unix(secs, 0).Local().Format(time.Kitchen)
	}
	if !anon {
		fix = "wait for the reset; other tools using the same token share this limit"
	} else if rem == 0 {
		fix = "commands that need GitHub will fail until the reset; " + fix
	}
	return "warn", detail, fix
}
