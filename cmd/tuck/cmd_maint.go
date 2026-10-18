package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jokerapi-labs/tuck/internal/engine"
	"github.com/jokerapi-labs/tuck/internal/extract"
	"github.com/jokerapi-labs/tuck/internal/fetch"
	"github.com/jokerapi-labs/tuck/internal/install"
	"github.com/jokerapi-labs/tuck/internal/manifest"
	"github.com/jokerapi-labs/tuck/internal/spec"
	vers "github.com/jokerapi-labs/tuck/internal/version"
)

func (a *app) cmdTidy() *cobra.Command {
	return &cobra.Command{
		Use:   "tidy",
		Short: "Clean cached downloads and unused package versions",
		Args:  cobra.NoArgs,
		RunE:  a.runTidy,
	}
}

func (a *app) runTidy(cmd *cobra.Command, args []string) error {
	if err := a.init(); err != nil {
		return err
	}
	r, err := a.eng.Tidy()
	if err != nil {
		return err
	}
	if a.p.JSON {
		return a.p.PrintJSON(map[string]any{"cacheBytesFreed": r.CacheBytes, "removed": r.Dirs})
	}
	a.p.Successf("freed %s of cached downloads, removed %d unused version(s)", fetch.HumanBytes(r.CacheBytes), len(r.Dirs))
	return nil
}

func (a *app) cmdCache() *cobra.Command {
	c := &cobra.Command{Use: "cache", Short: "Manage the download cache"}
	c.AddCommand(&cobra.Command{Use: "clean", Short: "Same as `tuck tidy`", Args: cobra.NoArgs, RunE: a.runTidy})
	return c
}

func (a *app) cmdDoctor() *cobra.Command {
	var offline bool
	cmd := &cobra.Command{
		Use:   "doctor",
		Short: "Diagnose installation and configuration problems",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			checks := a.eng.Doctor(cmd.Context(), offline)
			if a.p.JSON {
				if err := a.p.PrintJSON(checks); err != nil {
					return err
				}
			}
			bad := false
			for _, c := range checks {
				if c.Status == "fail" {
					bad = true
				}
				if a.p.JSON {
					continue
				}
				mark := a.p.Green("ok  ")
				switch c.Status {
				case "warn":
					mark = a.p.Yellow("warn")
				case "fail":
					mark = a.p.Red("FAIL")
				}
				a.p.Printf("%s  %-28s %s\n", mark, c.Name, c.Detail)
				if c.Hint != "" {
					a.p.Printf("      %s\n", a.p.Dim("→ "+c.Hint))
				}
			}
			if bad {
				return errSilent
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&offline, "offline", false, "skip network checks")
	return cmd
}

func (a *app) cmdValidate() *cobra.Command {
	return &cobra.Command{
		Use:   "validate [path]",
		Short: "Validate a tuck.json manifest",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			path := manifest.FileName
			if len(args) == 1 {
				path = args[0]
				if fi, err := os.Stat(path); err == nil && fi.IsDir() {
					path = filepath.Join(path, manifest.FileName)
				}
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return fmt.Errorf("cannot read %s: %w", path, err)
			}
			m, err := manifest.Parse(data)
			if err != nil {
				return fmt.Errorf("%s is invalid:\n%v", path, err)
			}
			var notes []string
			if m.Description == "" {
				notes = append(notes, "no description")
			}
			if m.License == "" {
				notes = append(notes, "no license")
			}
			if len(m.Bin) == 0 {
				notes = append(notes, "no \"bin\": Tuck will look for an executable named like the repository")
			}
			if m.Checksums == "" {
				notes = append(notes, "no \"checksums\": Tuck will look for a checksums file next to each asset, and refuse unverified installs")
			}
			if len(m.Assets) == 0 {
				notes = append(notes, "no \"assets\": Tuck will pick assets by name heuristics")
			}
			if a.p.JSON {
				return a.p.PrintJSON(map[string]any{"valid": true, "path": path, "notes": notes})
			}
			a.p.Successf("%s is valid", path)
			for _, n := range notes {
				a.p.Warnf("%s", n)
			}
			return nil
		},
	}
}

func (a *app) cmdInit() *cobra.Command {
	var force bool
	cmd := &cobra.Command{
		Use:   "init",
		Short: "Create a starter tuck.json for your repository",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if _, err := os.Stat(manifest.FileName); err == nil && !force {
				return fmt.Errorf("%s already exists (use --force to overwrite)", manifest.FileName)
			}
			cwd, _ := os.Getwd()
			name := strings.ToLower(filepath.Base(cwd))
			name = strings.Map(func(r rune) rune {
				if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
					return r
				}
				return '-'
			}, name)
			starter := fmt.Sprintf(`{
  "$schema": "https://tuck.jokerapi.com/schema/v1.json",
  "manifestVersion": 1,
  "name": %q,
  "description": "",
  "license": "",
  "bin": [%q],
  "assets": {
    "darwin-arm64": "%s_{version}_darwin_arm64.tar.gz",
    "darwin-x64": "%s_{version}_darwin_amd64.tar.gz",
    "linux-x64": "%s_{version}_linux_amd64.tar.gz",
    "linux-arm64": "%s_{version}_linux_arm64.tar.gz",
    "windows-x64": "%s_{version}_windows_amd64.zip"
  },
  "checksums": "%s_{version}_checksums.txt"
}
`, name, name, name, name, name, name, name, name)
			if err := os.WriteFile(manifest.FileName, []byte(starter), 0o644); err != nil {
				return err
			}
			a.p.Successf("wrote %s", manifest.FileName)
			a.p.Infof("Edit the asset names to match your release files ({version} is the tag without a leading v, {tag} is the full tag), then run `tuck validate`.")
			return nil
		},
	}
	cmd.Flags().BoolVar(&force, "force", false, "overwrite an existing tuck.json")
	return cmd
}

func (a *app) cmdVersion() *cobra.Command {
	return &cobra.Command{
		Use:   "version",
		Short: "Print version information",
		Args:  cobra.NoArgs,
		Run: func(cmd *cobra.Command, args []string) {
			if a.p.JSON {
				_ = a.p.PrintJSON(map[string]string{"version": buildVersion(), "commit": commit, "date": date,
					"os": runtime.GOOS, "arch": runtime.GOARCH, "go": runtime.Version()})
				return
			}
			a.p.Printf("tuck %s (commit %s, built %s, %s/%s, %s)\n", buildVersion(), commit, date, runtime.GOOS, runtime.GOARCH, runtime.Version())
		},
	}
}

func (a *app) cmdSelfUpdate() *cobra.Command {
	return &cobra.Command{
		Use:   "self-update",
		Short: "Update the tuck binary itself",
		Long:  "Download the latest tuck release, verify its checksum, and replace this binary. If you installed tuck with Homebrew or with Tuck itself, use that tool's upgrade command instead.",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			exe, err := os.Executable()
			if err != nil {
				return err
			}
			if exe, err = filepath.EvalSymlinks(exe); err != nil {
				return err
			}
			if isWindows() {
				_ = os.Remove(exe + ".old") // left by the previous update
			}
			switch {
			case strings.Contains(exe, "/Cellar/") || strings.Contains(exe, "/homebrew/") || strings.Contains(exe, "/Homebrew/"):
				return errors.New("tuck was installed with Homebrew; run `brew upgrade tuck`")
			case strings.HasPrefix(exe, a.paths.Store+string(filepath.Separator)):
				return errors.New("this tuck is managed by Tuck itself; run `tuck up jokerapi-labs/tuck`")
			}
			// Always github.com, whatever the user's default host is: a bare
			// spec on another host could be anyone's repository.
			s, _ := spec.Parse("gh:jokerapi-labs/tuck")
			plan, err := a.eng.BuildPlan(cmd.Context(), s, engine.PlanOpts{})
			if err != nil {
				return err
			}
			cur, nw := vers.Parse(engine.Version), vers.Parse(plan.Tag)
			if cur.Valid && nw.Valid && vers.Compare(nw, cur) <= 0 {
				a.p.Successf("tuck %s is up to date", engine.Version)
				return nil
			}
			a.showPlan("Updating", plan)
			ok, err := a.p.Confirm(fmt.Sprintf("Replace %s with %s?", exe, plan.Tag))
			if err != nil {
				return err
			}
			if !ok {
				return errSilent
			}
			archive, err := a.eng.Download(cmd.Context(), plan, a.p.Progress(plan.Asset.Name))
			if err != nil {
				return err
			}
			tmp, err := os.MkdirTemp(filepath.Dir(exe), ".tuck-update-")
			if err != nil {
				return fmt.Errorf("cannot write next to %s (try with sufficient permissions): %w", exe, err)
			}
			defer os.RemoveAll(tmp)
			if err := extract.Extract(archive, plan.Asset.Name, tmp, extract.Limits{}); err != nil {
				return err
			}
			bins, err := install.FindBins(tmp, "tuck", nil, runtime.GOOS)
			if err != nil {
				return err
			}
			newBin := filepath.Join(tmp, filepath.FromSlash(bins[0].Path))
			// Stage beside exe so the final rename stays on one filesystem.
			staged := filepath.Join(tmp, "tuck.next"+install.ExeSuffix())
			if err := copyExe(newBin, staged); err != nil {
				return err
			}
			if err := replaceExe(staged, exe); err != nil {
				_ = os.Remove(staged)
				return err
			}
			a.p.Successf("updated tuck to %s", plan.Tag)
			return nil
		},
	}
}

// copyExe copies src to a new file dst (which must not exist) as an
// executable.
func copyExe(src, dst string) error {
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
		return err
	}
	if err := out.Sync(); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}
