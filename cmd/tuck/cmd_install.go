package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jokerapi-labs/tuck/internal/engine"
	"github.com/jokerapi-labs/tuck/internal/install"
	"github.com/jokerapi-labs/tuck/internal/spec"
	"github.com/jokerapi-labs/tuck/internal/state"
	"github.com/jokerapi-labs/tuck/internal/ui"
)

func (a *app) pathHint() {
	if a.p.JSON || a.p.Quiet {
		return
	}
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if sameDir(d, a.paths.Bin) {
			return
		}
	}
	if isWindows() {
		a.p.Warnf("%s is not on your PATH yet. Run `tuck setup` to add it (for this terminal only:  %s)", a.paths.Bin, pathLine(a.paths.Bin))
		return
	}
	a.p.Warnf("%s is not on your PATH yet. Run `tuck setup` to add it, or add it yourself:\n  %s", a.paths.Bin, pathLine(a.paths.Bin))
}

func (a *app) cmdIn() *cobra.Command {
	var hf hostFlags
	var (
		asset           string
		bins            []string
		allowUnverified bool
		force           bool
		dryRun          bool
		pin             bool
	)
	cmd := &cobra.Command{
		Use:     "in <package>...",
		Aliases: []string{"install"},
		Short:   "Install packages",
		Example: `  tuck in BurntSushi/ripgrep                    latest release from GitHub
  tuck in sharkdp/bat sharkdp/fd                 several at once
  tuck in junegunn/fzf@0.55.0 --pin              an exact version, kept by 'tuck up'
  tuck in gl:gitlab-org/cli                      from GitLab
  tuck in work:platform/deploy-tool              from a host alias (tuck host add)
  tuck in team/tool --host https://git.corp.example   one-off host, nothing saved
  tuck in cli/cli --asset '*linux*amd64.tar.gz'  choose the asset yourself
  tuck in owner/tool --dry-run                   show the plan only`,
		Long: `Install one or more packages. A package is a Git repository with release
artifacts:

  tuck in sharkdp/bat                 owner/repo on the default host (GitHub)
  tuck in sharkdp/bat@0.24.0          an exact version
  tuck in gl:group/sub/tool           GitLab (subgroups allowed)
  tuck in work:team/tool              a host alias from 'tuck host add'
  tuck in https://git.example.com/team/tool.git
  tuck in team/tool --host https://git.example.com   a host just this once

Tuck shows the source, resolved commit, asset and checksum before installing.
Private repositories need a token: see 'tuck auth --help'.`,
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) > 1 && (asset != "" || len(bins) > 0) {
				return usagef("--asset and --bin apply to a single package")
			}
			if err := a.init(); err != nil {
				return err
			}
			if err := hf.apply(a); err != nil {
				return err
			}
			var first error
			for _, arg := range args {
				s, err := a.parseSpec(arg)
				if err != nil {
					return err
				}
				if err := a.installOne(cmd, s, engine.PlanOpts{AssetGlob: asset, Bins: bins, AllowUnverified: allowUnverified}, force, dryRun, pin); err != nil {
					if first == nil {
						first = err
					}
					if len(args) > 1 {
						a.p.Errorf(fmt.Sprintf("%s: %v", arg, err))
					}
				}
			}
			if first != nil && len(args) > 1 {
				return silent(first)
			}
			return first
		},
	}
	f := cmd.Flags()
	f.StringVar(&asset, "asset", "", "choose the release asset by glob (e.g. '*linux*musl*')")
	f.StringSliceVar(&bins, "bin", nil, "executable(s) to expose, by name or path inside the archive")
	f.BoolVar(&allowUnverified, "allow-unverified", false, "install even if the release publishes no checksum (trust tier 0)")
	f.BoolVar(&force, "force", false, "reinstall, take over a bin name, or accept a changed repository ID")
	f.BoolVar(&dryRun, "dry-run", false, "show the plan without installing")
	f.BoolVar(&pin, "pin", false, "pin to this exact version so `tuck up` leaves it alone")
	hf.register(cmd)
	return cmd
}

// parseSpec parses a package spec and turns common mistakes into guidance.
func (a *app) parseSpec(arg string) (spec.Spec, error) {
	s, err := spec.Parse(arg)
	if err == nil {
		return s, nil
	}
	name := strings.SplitN(arg, "@", 2)[0]
	if !strings.ContainsAny(name, "/:") && name != "" {
		if st, lerr := state.Load(a.paths); lerr == nil {
			if p, ferr := st.Find(name); ferr == nil {
				return s, usagef("%s is already installed as %s; upgrade it with `tuck up %s`", name, p.Spec, name)
			}
		}
		return s, usagef("%q is not a package spec: Tuck installs from owner/repo (there is no central registry).\nFind it with:  tuck search %s", arg, name)
	}
	return s, usagef("%v", err)
}

// shadowWarnings reports executables with the same name elsewhere on PATH,
// both ones the new link hides and ones that hide it.
func (a *app) shadowWarnings(names []string) {
	if a.p.JSON || a.p.Quiet {
		return
	}
	dirs := filepath.SplitList(os.Getenv("PATH"))
	ours := -1
	for i, d := range dirs {
		if sameDir(d, a.paths.Bin) {
			ours = i
			break
		}
	}
	for _, n := range names {
		for i, d := range dirs {
			if i == ours || sameDir(d, a.paths.Bin) {
				continue
			}
			p := filepath.Join(d, n+install.ExeSuffix())
			if fi, err := os.Stat(p); err != nil || fi.IsDir() || fi.Mode()&0o111 == 0 && !isWindows() {
				continue
			}
			if ours >= 0 && i > ours {
				a.p.Warnf("%s now takes precedence over %s", n, p)
			} else if ours >= 0 {
				a.p.Warnf("%s comes earlier on PATH, so it runs instead of Tuck's %s", p, n)
			}
			break
		}
	}
}

func sameDir(a, b string) bool {
	if a == b {
		return true
	}
	ra, err1 := filepath.EvalSymlinks(a)
	rb, err2 := filepath.EvalSymlinks(b)
	return err1 == nil && err2 == nil && ra == rb
}

type installJSON struct {
	Package  string   `json:"package"`
	Source   string   `json:"source"`
	Tag      string   `json:"tag"`
	Commit   string   `json:"commit"`
	Asset    string   `json:"asset"`
	Checksum string   `json:"checksum,omitempty"`
	Trust    int      `json:"trust"`
	Bins     []string `json:"bins,omitempty"`
	Status   string   `json:"status"` // installed | already-installed | planned
	Warnings []string `json:"warnings,omitempty"`
}

func (a *app) installOne(cmd *cobra.Command, s spec.Spec, po engine.PlanOpts, force, dryRun, pin bool) error {
	t, err := a.eng.ResolveTarget(cmd.Context(), s)
	if err != nil {
		return err
	}
	return a.installTarget(cmd, t, s.Ref, po, force, dryRun, pin)
}

func (a *app) installTarget(cmd *cobra.Command, t engine.Target, ref spec.Ref, po engine.PlanOpts, force, dryRun, pin bool) error {
	ctx := cmd.Context()
	plan, err := a.eng.BuildPlanFor(ctx, t, ref, po)
	if err != nil {
		return err
	}
	out := installJSON{Package: plan.Target.Label, Source: plan.Target.Repo.String(), Tag: plan.Tag, Commit: plan.Commit,
		Asset: plan.Asset.Name, Trust: plan.Trust, Warnings: plan.Warnings}
	if plan.Checksum != nil {
		out.Checksum = plan.Checksum.String()
	}

	st, err := state.Load(a.paths)
	if err != nil {
		return err
	}
	if cur, ok := st.Packages[plan.Target.Key]; ok && cur.Current.Tag == plan.Tag && !force {
		out.Status = "already-installed"
		for _, b := range cur.Current.Bins {
			out.Bins = append(out.Bins, b.Name)
		}
		if a.p.JSON {
			return a.p.PrintJSON(out)
		}
		a.p.Successf("%s %s is already installed (use --force to reinstall)", plan.Target.Label, plan.Tag)
		return nil
	}

	a.showPlan("Installing", plan)
	if dryRun {
		out.Status = "planned"
		if a.p.JSON {
			return a.p.PrintJSON(out)
		}
		a.p.Infof("dry run: nothing installed")
		return nil
	}
	if plan.Trust == state.T0 {
		a.p.Warnf("this download cannot be verified")
	}
	ok, err := a.p.Confirm(fmt.Sprintf("Install %s %s?", plan.Target.Label, plan.Tag))
	if err != nil {
		return err
	}
	if !ok {
		a.p.Infof("cancelled")
		return errSilent
	}
	pkg, err := a.eng.Execute(ctx, plan, engine.ExecOpts{Force: force, Pin: pin, Progress: a.p.Progress(plan.Asset.Name)})
	if err != nil {
		return err
	}
	var names []string
	for _, b := range pkg.Current.Bins {
		names = append(names, b.Name)
	}
	out.Status, out.Bins = "installed", names
	if a.p.JSON {
		return a.p.PrintJSON(out)
	}
	a.p.Successf("installed %s %s → %s", plan.Target.Label, plan.Tag, joinBins(names))
	a.shadowWarnings(names)
	if plan.Manifest != nil && plan.Manifest.Notes != "" {
		a.p.Infof("%s", plan.Manifest.Notes) // displayed, never executed
	}
	a.pathHint()
	return nil
}

func (a *app) cmdOut() *cobra.Command {
	return &cobra.Command{
		Use:               "out <package>...",
		ValidArgsFunction: completeInstalled,
		Aliases:           []string{"uninstall", "remove", "rm"},
		Short:             "Uninstall packages managed by Tuck",
		Example: `  tuck out ripgrep
  tuck out sharkdp/bat sharkdp/fd --yes`,
		Long: "Remove a package's executables and files from Tuck's managed directory. This only affects this machine; it never touches the remote repository.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			var first error
			for _, name := range args {
				st, err := state.Load(a.paths)
				if err != nil {
					return err
				}
				pkg, err := st.Find(name)
				if err != nil {
					if first == nil {
						first = err
					}
					a.p.Errorf(err.Error())
					continue
				}
				ok, err := a.p.Confirm(fmt.Sprintf("Remove %s %s?", pkg.Spec, pkg.Current.Tag))
				if err != nil {
					return err
				}
				if !ok {
					a.p.Infof("skipped %s", pkg.Spec)
					continue
				}
				if _, err := a.eng.Remove(name); err != nil {
					if first == nil {
						first = err
					}
					a.p.Errorf(err.Error())
					continue
				}
				if a.p.JSON {
					_ = a.p.PrintJSON(map[string]string{"package": pkg.Spec, "status": "removed"})
				} else {
					a.p.Successf("removed %s", pkg.Spec)
				}
			}
			if first != nil {
				return silent(first)
			}
			return nil
		},
	}
}

type updateJSON struct {
	Package string `json:"package"`
	From    string `json:"from"`
	To      string `json:"to,omitempty"`
	Status  string `json:"status"`
	Error   string `json:"error,omitempty"`
}

func (a *app) cmdUp() *cobra.Command {
	var check bool
	cmd := &cobra.Command{
		Use:               "up [package]...",
		ValidArgsFunction: completeInstalled,
		Aliases:           []string{"upgrade"},
		Short:             "Upgrade installed packages",
		Example: `  tuck up                 upgrade everything (asks first)
  tuck up --check         only list what would change
  tuck up ripgrep --yes   one package, no prompt`,
		Long: "Upgrade the named packages, or all of them, to the newest release. Shows the planned changes first. Pinned packages are skipped.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			ctx := cmd.Context()
			results, err := a.eng.CheckUpdates(ctx, args)
			if err != nil {
				return err
			}
			if len(results) == 0 {
				a.p.Infof("nothing installed")
				if a.p.JSON {
					return a.p.PrintJSON([]updateJSON{})
				}
				return nil
			}
			var todo []engine.UpdateResult
			var js []updateJSON
			var rows [][]string
			failed := false
			var firstErr error
			for _, r := range results {
				j := updateJSON{Package: r.Pkg.Spec, From: r.From, To: r.To, Status: r.Status}
				if r.Err != nil {
					j.Error = errText(r.Err)
					failed = true
					if firstErr == nil {
						firstErr = r.Err
					}
				}
				js = append(js, j)
				note := r.Status
				switch r.Status {
				case engine.StatusAvailable:
					todo = append(todo, r)
					note = a.p.Green("update available")
				case engine.StatusPinned:
					note = a.p.Dim("pinned at " + r.To)
				case engine.StatusError:
					note = a.p.Red(firstLine(errText(r.Err)))
				}
				to := r.To
				if r.Status == engine.StatusCurrent || r.Status == engine.StatusPinned {
					to = ""
				}
				rows = append(rows, []string{r.Pkg.Spec, r.From, to, note})
			}
			if !a.p.JSON {
				a.p.Table([]string{"PACKAGE", "CURRENT", "LATEST", "STATUS"}, rows)
			}
			if check || len(todo) == 0 {
				if a.p.JSON {
					return a.p.PrintJSON(js)
				}
				if len(todo) == 0 && !failed {
					a.p.Successf("everything is up to date")
				}
				if failed {
					return silent(firstErr)
				}
				return nil
			}
			for _, r := range todo {
				if r.Plan.Trust == state.T0 {
					a.p.Warnf("%s: installing without verification (trust tier 0)", r.Pkg.Spec)
				}
				for _, w := range r.Plan.Warnings {
					a.p.Warnf("%s: %s", r.Pkg.Spec, w)
				}
			}
			ok, err := a.p.Confirm(fmt.Sprintf("Upgrade %d package(s)?", len(todo)))
			if err != nil {
				return err
			}
			if !ok {
				a.p.Infof("cancelled")
				return errSilent
			}
			for i, r := range todo {
				_, err := a.eng.Execute(ctx, r.Plan, engine.ExecOpts{Progress: a.p.Progress(r.Plan.Asset.Name)})
				if err != nil {
					failed = true
					if firstErr == nil {
						firstErr = err
					}
					a.p.Errorf(fmt.Sprintf("%s: %v", r.Pkg.Spec, err))
					for k := range js {
						if js[k].Package == r.Pkg.Spec {
							js[k].Status, js[k].Error = engine.StatusError, errText(err)
						}
					}
					continue
				}
				for k := range js {
					if js[k].Package == r.Pkg.Spec {
						js[k].Status = "upgraded"
					}
				}
				a.p.Successf("%s %s → %s", r.Pkg.Spec, r.From, r.To)
				_ = i
			}
			if a.p.JSON {
				_ = a.p.PrintJSON(js)
			}
			if failed {
				return silent(firstErr)
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&check, "check", false, "only report available upgrades")
	return cmd
}

func firstLine(s string) string { return strings.SplitN(s, "\n", 2)[0] }

// errText is an error message safe for any output, including --json.
func errText(err error) string { return ui.Redact(err.Error()) }

func (a *app) cmdList() *cobra.Command {
	return &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List installed packages",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			pkgs, err := a.eng.List()
			if err != nil {
				return err
			}
			if a.p.JSON {
				if pkgs == nil {
					pkgs = []state.Package{}
				}
				return a.p.PrintJSON(pkgs)
			}
			if len(pkgs) == 0 {
				a.p.Infof("nothing installed yet. Try: tuck in sharkdp/bat")
				return nil
			}
			var rows [][]string
			for _, p := range pkgs {
				var names []string
				for _, b := range p.Current.Bins {
					names = append(names, b.Name)
				}
				pin := ""
				if p.Pinned != "" {
					pin = "pinned"
				}
				rows = append(rows, []string{p.Spec, p.Current.Tag, trustShort(p.Current.Trust), joinBins(names), pin})
			}
			a.p.Table([]string{"PACKAGE", "VERSION", "TRUST", "BINARIES", ""}, rows)
			return nil
		},
	}
}

func (a *app) cmdPin() *cobra.Command {
	return &cobra.Command{
		Use:               "pin <package> [version]",
		ValidArgsFunction: completeInstalled,
		Short:             "Pin a package so `tuck up` leaves it alone",
		Example: `  tuck pin ripgrep            keep the installed version
  tuck pin ripgrep 14.1.0     install and keep 14.1.0`,
		Long: "Pin an installed package at its current version, or install and pin a specific version.",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			st, err := state.Load(a.paths)
			if err != nil {
				return err
			}
			pkg, err := st.Find(args[0])
			if err != nil {
				return err
			}
			if len(args) == 2 && args[1] != pkg.Current.Tag && strings.TrimPrefix(args[1], "v") != strings.TrimPrefix(pkg.Current.Tag, "v") {
				ref, err := spec.Parse("x/y@" + args[1])
				if err != nil {
					return usagef("invalid version %q", args[1])
				}
				t, err := a.eng.PackageTarget(pkg)
				if err != nil {
					return err
				}
				return a.installTarget(cmd, t, ref.Ref, engine.PlanOpts{AssetGlob: pkg.AssetGlob, Bins: pkg.WantBins, AllowUnverified: pkg.Current.Trust == state.T0}, true, false, true)
			}
			pkg, err = a.eng.SetPin(args[0], pkg.Current.Tag)
			if err != nil {
				return err
			}
			a.p.Successf("pinned %s at %s", pkg.Spec, pkg.Pinned)
			return nil
		},
	}
}

func (a *app) cmdUnpin() *cobra.Command {
	return &cobra.Command{
		Use:               "unpin <package>",
		ValidArgsFunction: completeInstalled,
		Short:             "Remove a version pin",
		Args:              cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			pkg, err := a.eng.SetPin(args[0], "")
			if err != nil {
				return err
			}
			a.p.Successf("unpinned %s", pkg.Spec)
			return nil
		},
	}
}

func (a *app) cmdRollback() *cobra.Command {
	return &cobra.Command{
		Use:               "rollback <package>",
		ValidArgsFunction: completeInstalled,
		Short:             "Switch back to the previously installed version",
		Example: `  tuck rollback ripgrep
  tuck unpin ripgrep          resume upgrades later`,
		Long: "Switch to the previous version still kept in the store and pin it, so the next `tuck up` does not undo the rollback. Run `tuck unpin` to resume upgrades.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			pkg, err := a.eng.Rollback(args[0])
			if err != nil {
				return err
			}
			a.p.Successf("%s is now %s (pinned; `tuck unpin %s` to resume upgrades)", pkg.Spec, pkg.Current.Tag, args[0])
			return nil
		},
	}
}
