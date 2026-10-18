package engine

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/jokerapi-labs/tuck/internal/install"
	"github.com/jokerapi-labs/tuck/internal/provider"
	"github.com/jokerapi-labs/tuck/internal/spec"
	"github.com/jokerapi-labs/tuck/internal/state"
	"github.com/jokerapi-labs/tuck/internal/version"
)

// Audit severities. Critical and high findings make `tuck audit` fail.
const (
	SevCritical = "critical"
	SevHigh     = "high"
	SevWarn     = "warn"
	SevInfo     = "info"
)

// Finding is one audit result.
type Finding struct {
	Package  string `json:"package"`
	Version  string `json:"version"`
	Severity string `json:"severity"`
	Kind     string `json:"kind"` // modified | link | unverified | identity | advisory | outdated | unchecked
	Detail   string `json:"detail"`
	Hint     string `json:"hint,omitempty"`
}

// Failing reports whether a finding should fail the audit.
func (f Finding) Failing() bool { return f.Severity == SevCritical || f.Severity == SevHigh }

// Audit checks installed packages. Locally: executables still match the hash
// recorded at install, links point into the store, and installs are
// verified. Online (unless offline): the repository is still the one that
// was installed, no published security advisory covers the installed
// version, and whether a newer release exists.
func (e *Engine) Audit(ctx context.Context, names []string, offline bool) ([]Finding, error) {
	st, err := state.Load(e.Paths)
	if err != nil {
		return nil, err
	}
	pkgs := st.Sorted()
	if len(names) > 0 {
		pkgs = nil
		for _, n := range names {
			p, err := st.Find(n)
			if err != nil {
				return nil, err
			}
			pkgs = append(pkgs, p)
		}
	}
	var out []Finding
	for _, p := range pkgs {
		add := func(sev, kind, detail, hint string) {
			out = append(out, Finding{p.Spec, p.Current.Tag, sev, kind, detail, hint})
		}
		reinstall := fmt.Sprintf("tuck in %s@%s --force", p.Spec, p.Current.Tag)
		dir := filepath.Join(e.Paths.Store, filepath.FromSlash(p.Current.StoreDir))
		for _, b := range p.Current.Bins {
			file := filepath.Join(dir, filepath.FromSlash(b.Path))
			switch got, err := fileSHA256(file); {
			case err != nil:
				add(SevHigh, "modified", fmt.Sprintf("%s is missing from the store: %v", b.Name, err), reinstall)
			case b.SHA256 == "":
				add(SevInfo, "unchecked", fmt.Sprintf("%s was installed before Tuck recorded executable hashes", b.Name), reinstall)
			case got != b.SHA256:
				add(SevCritical, "modified", fmt.Sprintf("%s changed after it was installed (sha256 %s, expected %s)", b.Name, short(got), short(b.SHA256)), "investigate how it changed, then "+reinstall)
			}
			if ok, why := install.LinkOK(e.Paths, b.Name, file); !ok {
				add(SevHigh, "link", fmt.Sprintf("%s: %s", b.Name, why), reinstall)
			}
		}
		if p.Current.Trust == state.T0 {
			add(SevWarn, "unverified", "installed without a checksum (trust tier 0)", "ask the publisher for a checksums file, then reinstall")
		}
		if offline {
			continue
		}
		e.auditOnline(ctx, p, add)
	}
	return out, nil
}

func (e *Engine) auditOnline(ctx context.Context, p state.Package, add func(sev, kind, detail, hint string)) {
	t, err := e.PackageTarget(p)
	if err != nil {
		add(SevWarn, "unchecked", "cannot reach its host: "+firstLine(err), "")
		return
	}
	if p.RepoID != "" {
		id, err := t.Provider.RepoID(ctx, t.Repo)
		switch {
		case err == nil && id != p.RepoID:
			add(SevHigh, "identity", fmt.Sprintf("the repository now has ID %s, but %s when installed: it was transferred, or deleted and recreated", id, p.RepoID),
				"check who owns "+t.Repo.String()+" now before upgrading")
		case errors.Is(err, provider.ErrNotFound):
			add(SevWarn, "identity", "the repository no longer exists or is no longer accessible", "")
		case err != nil:
			add(SevWarn, "unchecked", "repository identity: "+firstLine(err), "")
		}
	}
	if al, ok := t.Provider.(provider.AdvisoryLister); ok {
		advs, err := al.Advisories(ctx, t.Repo)
		if err != nil && !errors.Is(err, provider.ErrNotFound) {
			add(SevWarn, "unchecked", "advisories: "+firstLine(err), "")
		}
		for _, a := range advs {
			affected, known := false, len(a.Vulnerable) > 0
			for _, r := range a.Vulnerable {
				in, ok := version.InRange(p.Current.Tag, r)
				if !ok {
					known = false
				}
				affected = affected || in
			}
			fix := ""
			if len(a.Patched) > 0 {
				fix = "fixed in " + strings.Join(a.Patched, ", ") + "; "
			}
			switch {
			case affected:
				add(advisorySeverity(a.Severity), "advisory", fmt.Sprintf("%s (%s): %s", a.ID, a.Severity, a.Summary), fix+"upgrade: tuck up "+p.Spec+"  "+a.URL)
			case !known:
				add(SevWarn, "advisory", fmt.Sprintf("%s (%s) may affect %s: %s", a.ID, a.Severity, p.Current.Tag, a.Summary), fix+a.URL)
			}
		}
	}
	if p.Pinned == "" {
		if res, err := e.ResolveVersion(ctx, t, spec.Ref{Kind: spec.RefLatest}); err == nil {
			cur, nw := version.Parse(p.Current.Tag), version.Parse(res.Tag)
			if res.Tag != p.Current.Tag && (!cur.Valid || !nw.Valid || version.Compare(nw, cur) > 0) {
				add(SevInfo, "outdated", "newer release "+res.Tag+" is available", "tuck up "+p.Spec)
			}
		}
	}
}

func advisorySeverity(s string) string {
	switch strings.ToLower(s) {
	case "critical":
		return SevCritical
	case "high", "medium", "moderate":
		return SevHigh
	}
	return SevWarn
}
