package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jokerapi-labs/tuck/internal/config"
	"github.com/jokerapi-labs/tuck/internal/engine"
	"github.com/jokerapi-labs/tuck/internal/project"
	"github.com/jokerapi-labs/tuck/internal/spec"
)

func (a *app) loadProject() (*project.File, string, string, error) {
	cwd, err := os.Getwd()
	if err != nil {
		return nil, "", "", err
	}
	path, err := project.Find(cwd)
	if err != nil {
		return nil, "", "", err
	}
	f, err := project.Load(path)
	if err != nil {
		return nil, "", "", err
	}
	if err := a.useProjectScope(f); err != nil {
		return nil, "", "", err
	}
	return f, path, filepath.Join(f.Dir, project.LockName), nil
}

// useProjectScope makes the engine resolve against tuck.toml's hosts and
// default host instead of the user's.
func (a *app) useProjectScope(f *project.File) error {
	sc, err := a.cfg.ProjectScope(f.ConfigHosts(), f.DefaultHost)
	if err != nil {
		return err
	}
	a.eng.Scope = sc
	a.eng.Override = nil
	return nil
}

// projectTool turns what the user typed into a portable tuck.toml entry. A
// spec that relies on a personal alias, a --host, or an unregistered URL is
// rewritten as alias:path, and the host is declared under [hosts] so that
// teammates and CI resolve it identically.
func (a *app) projectTool(cmd *cobra.Command, f *project.File, s spec.Spec, hf *hostFlags) (string, error) {
	ctx := cmd.Context()
	base := s
	base.Ref = spec.Ref{}
	if s.Kind == spec.KindShort && hf.host == "" {
		if ud, _ := a.cfg.UserScope().Default(); ud != "gh" && f.DefaultHost == "" {
			a.p.Infof("note: in a project, bare owner/repo means %s (tuck.toml defaultHost), not your personal default %s", "gh", ud)
		}
		return base.String(), nil
	}
	// Already portable: a builtin host or one tuck.toml declares.
	if hf.host == "" {
		if err := a.useProjectScope(f); err != nil {
			return "", err
		}
		if sel, err := a.eng.SelectHost(ctx, s); err == nil && (sel.Alias == "" || a.eng.Scope.Origin(sel.Alias) != config.OriginUser) && sel.Alias != "" {
			return sel.Alias + ":" + sel.Path, nil
		}
	}
	// Resolve the host the way the user meant it: their own scope and --host.
	user := a.cfg.UserScope()
	saved := a.eng.Scope
	a.eng.Scope = user
	defer func() { a.eng.Scope = saved }()
	if err := hf.apply(a); err != nil {
		return "", err
	}
	sel, err := a.eng.SelectHost(ctx, s)
	a.eng.Override = nil
	if err != nil {
		return "", err
	}
	if sel.Alias != "" && user.Origin(sel.Alias) == config.OriginBuiltin {
		return sel.Alias + ":" + sel.Path, nil
	}
	if sel.Host.Insecure {
		return "", fmt.Errorf("%s uses plain http; project files only allow https hosts", sel.Host.URL)
	}
	alias := sel.Alias
	if alias == "" {
		alias = deriveAlias(sel.Host.URL)
	}
	for i := 2; ; i++ {
		ph, inProject := f.Hosts[alias]
		uh, inUser := a.cfg.Hosts[alias]
		if (!inProject || ph.URL == sel.Host.URL) && (!inUser || uh.URL == sel.Host.URL) {
			break
		}
		alias = fmt.Sprintf("%s-%d", deriveAlias(sel.Host.URL), i)
	}
	if f.Hosts == nil {
		f.Hosts = map[string]project.HostDef{}
	}
	if _, ok := f.Hosts[alias]; !ok {
		f.Hosts[alias] = project.HostDef{Type: sel.Host.Type, URL: sel.Host.URL}
		a.p.Infof("declared host %s = %s (%s) in tuck.toml", alias, sel.Host.URL, sel.Host.Type)
	}
	return alias + ":" + sel.Path, nil
}

// deriveAlias makes an alias from a host URL: git.corp.example -> git-corp-example.
func deriveAlias(hostURL string) string {
	u, _ := url.Parse(hostURL)
	h := "host"
	if u != nil {
		h = strings.ToLower(u.Hostname())
	}
	var b strings.Builder
	for _, r := range h {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			b.WriteRune(r)
		} else if b.Len() > 0 && !strings.HasSuffix(b.String(), "-") {
			b.WriteRune('-')
		}
	}
	out := strings.Trim(b.String(), "-")
	if len(out) > 36 {
		out = strings.Trim(out[:36], "-")
	}
	if out == "" || out[0] < 'a' || out[0] > 'z' || len(out) < 2 || spec.IsReservedAlias(out) {
		out = "h-" + out
	}
	return out
}

func (a *app) cmdAdd() *cobra.Command {
	var noLock bool
	var hf hostFlags
	cmd := &cobra.Command{
		Use:   "add <package>",
		Short: "Add a tool to this project's tuck.toml",
		Long: `Record a tool (optionally with @version) in tuck.toml, creating it if needed,
and update tuck.lock. Teammates and CI then run 'tuck sync'.

A tool from your own host alias or a --host is written as alias:path and the
host is declared in tuck.toml, so the project works on every machine.`,
		Example: `  tuck add sharkdp/bat
  tuck add BurntSushi/ripgrep@14.1.0
  tuck add work:platform/deployer            copies your 'work' host into tuck.toml
  tuck add team/tool --host https://git.corp.example`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			s, err := spec.Parse(args[0])
			if err != nil {
				return usagef("%v", err)
			}
			if s.Ref.Kind == spec.RefCommit {
				return engine.ErrCommitRef
			}
			ref := "latest"
			if s.Ref.Kind == spec.RefTag {
				ref = s.Ref.Value
			}

			cwd, _ := os.Getwd()
			path, ferr := project.Find(cwd)
			var f *project.File
			if ferr != nil && !errors.Is(ferr, project.ErrNoProject) {
				return ferr
			}
			if ferr != nil {
				path = filepath.Join(cwd, project.ConfigName)
				f = &project.File{Tools: map[string]string{}, Platforms: project.DefaultPlatforms, Dir: cwd}
			} else if f, err = project.Load(path); err != nil {
				return err
			}
			tool, err := a.projectTool(cmd, f, s, &hf)
			if err != nil {
				return err
			}
			if err := a.useProjectScope(f); err != nil {
				return err
			}
			f.Tools[tool] = ref
			// Lock before saving: a tool that cannot be locked must not be
			// left in tuck.toml, where it would break everyone's frozen sync.
			if !noLock {
				if err := a.runLock(cmd, f, filepath.Join(f.Dir, project.LockName), []string{tool}, false); err != nil {
					a.p.Infof("%s was not added to %s", tool, path)
					return err
				}
			}
			if err := f.Save(path); err != nil {
				return err
			}
			a.p.Successf("added %s = %q to %s", tool, ref, path)
			return nil
		},
	}
	cmd.Flags().BoolVar(&noLock, "no-lock", false, "do not update tuck.lock")
	hf.register(cmd)
	return cmd
}

func (a *app) runLock(cmd *cobra.Command, f *project.File, lockPath string, only []string, allowUnverified bool) error {
	results, err := a.eng.Lock(cmd.Context(), f, lockPath, engine.LockOpts{AllowUnverified: allowUnverified, Only: only})
	for _, r := range results {
		for _, w := range r.Warnings {
			a.p.Warnf("%s", w)
		}
		if r.Err != nil {
			a.p.Errorf(fmt.Sprintf("%s: %v", r.Tool, r.Err))
		} else {
			a.p.Successf("locked %s at %s", r.Tool, r.Tag)
		}
	}
	if err != nil {
		var cause error
		for _, r := range results {
			if r.Err != nil {
				cause = r.Err
				break
			}
		}
		return silent(cause)
	}
	a.p.Infof("wrote %s", lockPath)
	return nil
}

func (a *app) cmdLock() *cobra.Command {
	var allowUnverified bool
	cmd := &cobra.Command{
		Use:   "lock [tool]...",
		Short: "Resolve tuck.toml into tuck.lock",
		Example: `  tuck lock             resolve every tool
  tuck lock ripgrep     re-resolve one tool (e.g. after changing its version)`,
		Long: "Resolve every tool in tuck.toml to an exact tag, commit and per-platform artifact checksum, and write tuck.lock. Commit tuck.lock to your repository.",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			f, _, lockPath, err := a.loadProject()
			if err != nil {
				return err
			}
			return a.runLock(cmd, f, lockPath, args, allowUnverified)
		},
	}
	cmd.Flags().BoolVar(&allowUnverified, "allow-unverified", false, "hash unverifiable artifacts by downloading them (trust tier 0)")
	return cmd
}

func (a *app) cmdSync() *cobra.Command {
	var frozen, force bool
	cmd := &cobra.Command{
		Use:   "sync [tool]...",
		Short: "Install exactly what tuck.lock records",
		Example: `  tuck sync                    on your machine
  tuck sync --frozen --yes     in CI`,
		Long: `Install the tools in tuck.lock for this platform, verifying each artifact
against the locked checksum and each tag against the locked commit.

With --frozen (use in CI), tuck.toml and tuck.lock must already agree; nothing
is re-resolved and tuck.lock is never modified.`,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			f, _, lockPath, err := a.loadProject()
			if err != nil {
				return err
			}
			lock, err := project.LoadLock(lockPath)
			if err != nil {
				if project.IsMissing(err) {
					if frozen {
						return fmt.Errorf("%s is missing; run `tuck lock` and commit it", lockPath)
					}
					if err := a.runLock(cmd, f, lockPath, nil, false); err != nil {
						return err
					}
					lock, err = project.LoadLock(lockPath)
				}
				if err != nil {
					return err
				}
			}
			if probs := a.eng.CheckLock(cmd.Context(), f, lock); len(probs) > 0 {
				if frozen {
					var lines []string
					for _, p := range probs {
						lines = append(lines, fmt.Sprintf("  %s: %s", p.Tool, p.Reason))
					}
					return fmt.Errorf("tuck.toml and tuck.lock disagree (--frozen):\n%s\nrun `tuck lock` and commit the result", strings.Join(lines, "\n"))
				}
				var stale []string
				for _, p := range probs {
					stale = append(stale, p.Tool)
				}
				a.p.Infof("updating tuck.lock for: %s", strings.Join(stale, ", "))
				if err := a.runLock(cmd, f, lockPath, stale, false); err != nil {
					return err
				}
				if lock, err = project.LoadLock(lockPath); err != nil {
					return err
				}
			}
			if pending := a.eng.SyncPending(lock, args); len(pending) > 0 && !a.p.JSON {
				a.p.Infof("tuck.lock will install:")
				for _, t := range pending {
					a.p.Infof("  %s %s  (%s/%s)", t.Spec, t.Tag, t.Host, t.Path)
				}
				// sync is declarative, so non-interactive runs (CI) proceed;
				// an interactive run of a freshly cloned project asks first.
				if a.p.Interactive() {
					ok, err := a.p.Confirm("Continue?")
					if err != nil {
						return err
					}
					if !ok {
						return errSilent
					}
				}
			}
			results := a.eng.Sync(cmd.Context(), lock, args, engine.ExecOpts{Force: force, Progress: a.p.Progress("downloading")})
			failed := false
			var firstErr error
			type js struct {
				Tool, Tag, Status, Error string
			}
			var out []js
			for _, r := range results {
				switch {
				case r.Err != nil:
					failed = true
					if firstErr == nil {
						firstErr = r.Err
					}
					a.p.Errorf(fmt.Sprintf("%s: %v", r.Tool, r.Err))
					out = append(out, js{r.Tool, r.Tag, "error", errText(r.Err)})
				case r.Skipped:
					a.p.Infof("%s %s already installed", r.Tool, r.Tag)
					out = append(out, js{r.Tool, r.Tag, "up-to-date", ""})
				default:
					a.p.Successf("installed %s %s", r.Tool, r.Tag)
					out = append(out, js{r.Tool, r.Tag, "installed", ""})
				}
			}
			if a.p.JSON {
				_ = a.p.PrintJSON(out)
			}
			if failed {
				return silent(firstErr)
			}
			a.pathHint()
			return nil
		},
	}
	cmd.Flags().BoolVar(&frozen, "frozen", false, "fail if tuck.lock is out of date; never re-resolve (for CI)")
	cmd.Flags().BoolVar(&force, "force", false, "take over bin names owned by another package")
	return cmd
}

var _ = errors.New
