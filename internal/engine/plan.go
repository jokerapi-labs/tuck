package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/url"
	"path"
	"sort"
	"strings"

	"github.com/jokerapi-labs/tuck/internal/assets"
	"github.com/jokerapi-labs/tuck/internal/manifest"
	"github.com/jokerapi-labs/tuck/internal/platform"
	"github.com/jokerapi-labs/tuck/internal/provider"
	"github.com/jokerapi-labs/tuck/internal/spec"
	"github.com/jokerapi-labs/tuck/internal/state"
	"github.com/jokerapi-labs/tuck/internal/verify"
	"github.com/jokerapi-labs/tuck/internal/version"
)

// PlanOpts tunes plan construction.
type PlanOpts struct {
	AssetGlob       string
	Bins            []string
	AllowUnverified bool
	// Platform overrides the current platform (used by `tuck lock`).
	Platform *platform.Platform
	// Expect, when set, requires the plan to match a lock entry exactly.
	Expect *Expectation
	// SkipRepoID avoids the extra API call for the repository ID (it is
	// fetched at install time instead).
	SkipRepoID bool
	// Base reuses target, release, commit, repo ID and manifest from an earlier
	// plan for the same spec (used by `tuck lock` across platforms).
	Base *Plan
}

// Expectation is what a lockfile says an install must be.
type Expectation struct {
	URL      string
	Size     int64
	Bins     []string
	Tag      string
	Commit   string
	Asset    string
	Checksum verify.Checksum
	Trust    int
	RepoID   string
}

// Plan is everything decided before touching the machine. It is shown to the
// user before any install, and is what the lockfile records.
type Plan struct {
	Target   Target
	Release  provider.Release
	Tag      string
	Commit   string
	RepoID   string
	Platform platform.Platform
	Asset    provider.Asset
	Rosetta  bool
	Checksum *verify.Checksum // nil only for trust tier 0
	Trust    int
	// ChecksumFrom names the file the checksum came from, for display.
	ChecksumFrom string
	Manifest     *manifest.Manifest
	Bins         []string
	AssetGlob    string
	Warnings     []string
}

// UnverifiedError means no integrity source exists for the asset.
type UnverifiedError struct{ Asset, Label string }

func (e *UnverifiedError) Error() string {
	return fmt.Sprintf("%s publishes no checksum for %s, so Tuck cannot verify the download.\n"+
		"Ask the author to publish a checksums file, or pass --allow-unverified to install anyway (trust tier 0).", e.Label, e.Asset)
}

// BuildPlan resolves a spec to an installable plan without changing the system.
func (e *Engine) BuildPlan(ctx context.Context, s spec.Spec, o PlanOpts) (*Plan, error) {
	p := &Plan{Platform: e.Platform, AssetGlob: o.AssetGlob}
	if o.Platform != nil {
		p.Platform = *o.Platform
	}
	if b := o.Base; b != nil {
		p.Target, p.Release, p.Tag, p.Commit, p.RepoID, p.Manifest = b.Target, b.Release, b.Tag, b.Commit, b.RepoID, b.Manifest
		return e.finishPlan(ctx, p, o)
	}
	t, err := e.ResolveTarget(ctx, s)
	if err != nil {
		return nil, err
	}
	return e.BuildPlanFor(ctx, t, s.Ref, o)
}

// BuildPlanFor plans an install for an already resolved target.
func (e *Engine) BuildPlanFor(ctx context.Context, t Target, ref spec.Ref, o PlanOpts) (*Plan, error) {
	if o.Expect != nil && o.Expect.URL != "" && !t.Authenticated && lockURLOwned(t, o.Expect) {
		p := &Plan{Platform: e.Platform, AssetGlob: o.AssetGlob, Target: t}
		if o.Platform != nil {
			p.Platform = *o.Platform
		}
		return e.expectedPlan(ctx, p, o)
	}
	p, err := e.resolvePlan(ctx, t, ref, o)
	if err != nil {
		return nil, err
	}
	return e.finishPlan(ctx, p, o)
}

// resolvePlan does the platform-independent half of planning: the release,
// tag, commit, repository ID and manifest. finishPlan then picks the asset and
// checksum for one platform; `tuck lock` reuses one resolved plan (as
// PlanOpts.Base) for every platform it locks.
func (e *Engine) resolvePlan(ctx context.Context, t Target, ref spec.Ref, o PlanOpts) (*Plan, error) {
	p := &Plan{Platform: e.Platform, AssetGlob: o.AssetGlob, Target: t}
	if o.Platform != nil {
		p.Platform = *o.Platform
	}
	if o.Expect != nil {
		ref = spec.Ref{Kind: spec.RefTag, Value: o.Expect.Tag}
	}
	res, err := e.ResolveVersion(ctx, t, ref)
	if err != nil {
		return nil, err
	}
	p.Release, p.Tag, p.Commit = res.Release, res.Tag, res.Commit
	if o.Expect != nil && o.Expect.Commit != "" && !strings.EqualFold(o.Expect.Commit, res.Commit) {
		return nil, fmt.Errorf("tag %s of %s now points to commit %s, but the lockfile recorded %s.\n"+
			"The tag was moved. Refusing to install; investigate, then run `tuck lock` to accept the change.",
			res.Tag, t.Label, short(res.Commit), short(o.Expect.Commit))
	}

	if !o.SkipRepoID {
		if id, err := t.Provider.RepoID(ctx, t.Repo); err == nil {
			p.RepoID = id
		} else {
			e.Log("repo id lookup failed: %v", err)
		}
	}
	if o.Expect != nil && o.Expect.RepoID != "" && p.RepoID != "" && o.Expect.RepoID != p.RepoID {
		return nil, fmt.Errorf("%s now has repository ID %s, but the lockfile recorded %s: the repository was transferred or recreated", t.Label, p.RepoID, o.Expect.RepoID)
	}

	if err := e.loadManifest(ctx, p); err != nil {
		return nil, err
	}
	return p, nil
}

// finishPlan selects the asset and integrity source once the release is known.
func (e *Engine) finishPlan(ctx context.Context, p *Plan, o PlanOpts) (*Plan, error) {
	if len(o.Bins) > 0 {
		p.Bins = o.Bins
	} else if p.Manifest != nil {
		p.Bins = p.Manifest.Bin
	}

	if err := e.selectAsset(p, o); err != nil {
		return nil, err
	}

	if o.Expect != nil {
		if o.Expect.Asset != "" && o.Expect.Asset != p.Asset.Name {
			return nil, fmt.Errorf("lockfile expects asset %s but the release now selects %s", o.Expect.Asset, p.Asset.Name)
		}
		c := o.Expect.Checksum
		p.Checksum, p.Trust, p.ChecksumFrom = &c, o.Expect.Trust, "lockfile"
		return p, nil
	}

	if err := e.findChecksum(ctx, p, o); err != nil {
		return nil, err
	}
	return p, nil
}

// lockURLOwned reports whether a lockfile's download URL is the repository's
// own release download for the locked tag and asset. Only then may sync
// download from it without asking the host what the release contains;
// otherwise an edited lockfile could fetch "the locked version" from
// anywhere. (Any other URL falls back to full resolution, which uses the
// release's real asset and still enforces the locked checksum.)
func lockURLOwned(t Target, x *Expectation) bool {
	u, err := url.Parse(x.URL)
	if err != nil || u.User != nil || u.RawQuery != "" || u.Fragment != "" || x.Tag == "" || x.Asset == "" {
		return false
	}
	base, err := url.Parse(t.Host.URL)
	if err != nil || !strings.EqualFold(u.Scheme, base.Scheme) || !strings.EqualFold(u.Host, base.Host) {
		return false
	}
	if path.Clean(u.Path) != u.Path || strings.Contains(x.Asset, "/") {
		return false
	}
	prefix := strings.TrimRight(base.Path, "/") + "/" + t.Repo.Path + "/"
	switch t.Host.Type {
	case "github": // paths are case-insensitive on GitHub
		return strings.EqualFold(u.Path, prefix+"releases/download/"+x.Tag+"/"+x.Asset)
	case "gitea":
		return u.Path == prefix+"releases/download/"+x.Tag+"/"+x.Asset
	case "gitlab": // direct asset links end in a path the publisher chose
		return strings.HasPrefix(u.Path, prefix+"-/releases/"+x.Tag+"/downloads/")
	}
	return false
}

// expectedPlan builds a plan straight from a lockfile entry without listing
// releases: the asset URL and checksum are already pinned, and the tag is
// verified against the locked commit over Git's protocol. For public
// repositories this uses no REST API calls.
func (e *Engine) expectedPlan(ctx context.Context, p *Plan, o PlanOpts) (*Plan, error) {
	x := o.Expect
	commit, err := p.Target.Provider.ResolveCommit(ctx, p.Target.Repo, x.Tag)
	if err != nil {
		return nil, fmt.Errorf("cannot verify tag %s of %s against the lockfile: %w", x.Tag, p.Target.Label, wrapAccess(err, p.Target))
	}
	if x.Commit != "" && !strings.EqualFold(x.Commit, commit) {
		return nil, fmt.Errorf("tag %s of %s now points to commit %s, but the lockfile recorded %s.\n"+
			"The tag was moved. Refusing to install; investigate, then run `tuck lock` to accept the change.",
			x.Tag, p.Target.Label, short(commit), short(x.Commit))
	}
	p.Tag, p.Commit, p.RepoID = x.Tag, commit, x.RepoID
	p.Asset = provider.Asset{Name: x.Asset, URL: x.URL, Size: x.Size}
	c := x.Checksum
	p.Checksum, p.Trust, p.ChecksumFrom = &c, x.Trust, "lockfile"
	p.Bins = x.Bins
	if len(o.Bins) > 0 {
		p.Bins = o.Bins
	}
	return p, nil
}

func (e *Engine) loadManifest(ctx context.Context, p *Plan) error {
	data, err := p.Target.Provider.ReadFile(ctx, p.Target.Repo, p.Commit, manifest.FileName)
	switch {
	case errors.Is(err, provider.ErrNotFound), errors.Is(err, provider.ErrUnsupported):
		return nil
	case err != nil:
		return wrapAccess(err, p.Target)
	}
	m, err := manifest.Parse(data)
	if err != nil {
		return fmt.Errorf("%s at %s has a problem: %w\n(Tuck will not fall back to guessing when a manifest is present but invalid.)", manifest.FileName, p.Tag, err)
	}
	if m.MinTuck != "" && version.Compare(version.Parse(Version), version.Parse(m.MinTuck)) < 0 && version.Parse(Version).Valid {
		return fmt.Errorf("this package requires tuck >= %s (you have %s); run `tuck self-update`", m.MinTuck, Version)
	}
	p.Manifest = m
	if m.Provenance != nil {
		// Never silently drop a guarantee the publisher asked for.
		p.Warnings = append(p.Warnings, fmt.Sprintf("the publisher declares %s provenance, which this version of Tuck does not verify yet; "+
			"the install is checksum-verified only. To check provenance yourself: gh attestation verify <file> --repo %s", m.Provenance.Type, p.Target.Repo.Path))
	}
	return nil
}

func (e *Engine) selectAsset(p *Plan, o PlanOpts) error {
	rel := p.Release
	if o.AssetGlob == "" && p.Manifest != nil && len(p.Manifest.Assets) > 0 {
		tpl, ok := p.Manifest.AssetFor(p.Platform)
		if !ok {
			var have []string
			for k := range p.Manifest.Assets {
				have = append(have, k)
			}
			return fmt.Errorf("%s does not publish for %s (manifest supports: %s)", p.Target.Label, p.Platform, strings.Join(sortedStrings(have), ", "))
		}
		name := manifest.Expand(tpl, p.Tag)
		for _, a := range rel.Assets {
			if a.Name == name {
				p.Asset = a
				return nil
			}
		}
		var names []string
		for _, a := range rel.Assets {
			names = append(names, a.Name)
		}
		return fmt.Errorf("manifest expects asset %q for %s but release %s has: %s", name, p.Platform, p.Tag, strings.Join(names, ", "))
	}
	sel, err := assets.Select(rel.Assets, p.Platform, assets.Options{Glob: o.AssetGlob, Name: p.Target.RepoName()})
	if err != nil {
		return err
	}
	p.Asset, p.Rosetta = sel.Asset, sel.Rosetta
	if p.Rosetta {
		p.Warnings = append(p.Warnings, fmt.Sprintf("no native %s build was published; using %s (runs under Rosetta 2)", p.Platform, p.Asset.Name))
	}
	return nil
}

func (e *Engine) findChecksum(ctx context.Context, p *Plan, o PlanOpts) error {
	rel := p.Release
	var src verify.Source
	var found bool
	tier := state.T1
	if p.Manifest != nil && p.Manifest.Checksums != "" {
		name := manifest.Expand(p.Manifest.Checksums, p.Tag)
		for _, a := range rel.Assets {
			if a.Name == name {
				src = verify.Source{Asset: a, PerFile: strings.HasPrefix(strings.ToLower(name), strings.ToLower(p.Asset.Name)+".")}
				found, tier = true, state.T2
				break
			}
		}
		if !found {
			return fmt.Errorf("manifest declares checksums file %q but release %s does not have it", name, p.Tag)
		}
	} else {
		src, found = verify.FindSource(rel.Assets, p.Asset.Name)
	}
	hostDigest, hasHost := hostDigest(p.Asset)
	if found {
		data, err := e.readAsset(ctx, p, src.Asset)
		if err != nil {
			return fmt.Errorf("reading checksums file %s: %w", src.Asset.Name, err)
		}
		c, err := verify.Parse(data, p.Asset.Name, src.PerFile)
		switch {
		case err == nil:
			c.Source = src.Asset.Name
			if hasHost && c.Algo == hostDigest.Algo && c.Hex != hostDigest.Hex {
				return fmt.Errorf("integrity sources disagree for %s: %s says %s but the host reports %s for the asset.\n"+
					"Either the asset or the checksums file was modified after publishing. Refusing to install.",
					p.Asset.Name, src.Asset.Name, c.Hex, hostDigest.Hex)
			}
			p.Checksum, p.Trust, p.ChecksumFrom = &c, tier, src.Asset.Name
			return nil
		case errors.Is(err, verify.ErrNoChecksum):
			p.Warnings = append(p.Warnings, fmt.Sprintf("%s does not list %s", src.Asset.Name, p.Asset.Name))
		default:
			return fmt.Errorf("checksums file %s: %w", src.Asset.Name, err)
		}
	}
	if hasHost {
		hostDigest.Source = "host asset digest"
		p.Checksum, p.Trust, p.ChecksumFrom = &hostDigest, state.T1, "host-reported asset digest"
		return nil
	}
	if !o.AllowUnverified {
		return &UnverifiedError{Asset: p.Asset.Name, Label: p.Target.Label}
	}
	p.Trust = state.T0
	p.Warnings = append(p.Warnings, "no checksum available: installing unverified (trust tier 0)")
	return nil
}

// hostDigest parses the digest the host reports for an asset, if any.
func hostDigest(a provider.Asset) (verify.Checksum, bool) {
	i := strings.Index(a.Digest, ":")
	if i < 0 {
		return verify.Checksum{}, false
	}
	c := verify.Checksum{Algo: verify.Algo(strings.ToLower(a.Digest[:i])), Hex: strings.ToLower(a.Digest[i+1:])}
	if c.Algo != verify.SHA256 && c.Algo != verify.SHA512 {
		return verify.Checksum{}, false
	}
	if _, err := verify.Parse([]byte(c.Hex+"  x\n"), "x", false); err != nil {
		return verify.Checksum{}, false
	}
	return c, true
}

func (e *Engine) readAsset(ctx context.Context, p *Plan, a provider.Asset) ([]byte, error) {
	rc, err := e.open(ctx, p.Target, a)
	if err != nil {
		return nil, err
	}
	defer rc.Close()
	return io.ReadAll(io.LimitReader(rc, 4<<20))
}

func short(sha string) string {
	if len(sha) > 7 {
		return sha[:7]
	}
	return sha
}

func sortedStrings(in []string) []string {
	out := append([]string(nil), in...)
	sort.Strings(out)
	return out
}

// TrustLabel is the human name of a trust tier.
func TrustLabel(t int) string {
	switch t {
	case state.T1:
		return "T1 checksummed (publisher checksums file or host-reported digest)"
	case state.T2:
		return "T2 manifest-declared checksum"
	case state.T3:
		return "T3 attested provenance"
	}
	return "T0 UNVERIFIED (no integrity check beyond TLS)"
}
