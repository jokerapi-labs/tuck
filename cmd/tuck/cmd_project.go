package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"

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
	return f, path, filepath.Join(f.Dir, project.LockName), nil
}

func (a *app) cmdAdd() *cobra.Command {
	var noLock bool
	cmd := &cobra.Command{
		Use:   "add <package>",
		Short: "Add a tool to this project's tuck.toml",
		Long:  "Record a tool (optionally with @version) in tuck.toml, creating it if needed, and update tuck.lock. Teammates and CI then run `tuck sync`.",
		Args:  cobra.ExactArgs(1),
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
			base := s
			base.Ref = spec.Ref{}
			tool := base.String()

			cwd, _ := os.Getwd()
			path, ferr := project.Find(cwd)
			var f *project.File
			if ferr != nil {
				path = filepath.Join(cwd, project.ConfigName)
				f = &project.File{Tools: map[string]string{}, Platforms: project.DefaultPlatforms, Dir: cwd}
			} else if f, err = project.Load(path); err != nil {
				return err
			}
			f.Tools[tool] = ref
			if err := f.Save(path); err != nil {
				return err
			}
			a.p.Successf("added %s = %q to %s", tool, ref, path)
			if noLock {
				return nil
			}
			return a.runLock(cmd, f, filepath.Join(f.Dir, project.LockName), []string{tool}, false)
		},
	}
	cmd.Flags().BoolVar(&noLock, "no-lock", false, "do not update tuck.lock")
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
		Long:  "Resolve every tool in tuck.toml to an exact tag, commit and per-platform artifact checksum, and write tuck.lock. Commit tuck.lock to your repository.",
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
			if probs := engine.CheckLock(f, lock); len(probs) > 0 {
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
					out = append(out, js{r.Tool, r.Tag, "error", r.Err.Error()})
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
