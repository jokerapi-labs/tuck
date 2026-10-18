package main

import (
	"fmt"
	"runtime"

	"github.com/spf13/cobra"

	"github.com/jokerapi-labs/tuck/internal/config"
	"github.com/jokerapi-labs/tuck/internal/engine"
	"github.com/jokerapi-labs/tuck/internal/ui"
)

// testEngineHook lets in-process tests swap the HTTP client and keychain.
// It is only ever set from _test.go files.
var testEngineHook func(*engine.Engine)

// app carries state shared by commands.
type app struct {
	p     *ui.Printer
	paths config.Paths
	cfg   *config.Config
	eng   *engine.Engine
	ready bool
}

// init resolves paths and config on first use so --help and --version are
// instant and never touch the disk.
func (a *app) init() error {
	if a.ready {
		return nil
	}
	paths, err := config.ResolvePaths()
	if err != nil {
		return err
	}
	cfg, err := config.Load(paths)
	if err != nil {
		return err
	}
	a.paths, a.cfg = paths, cfg
	a.eng = engine.New(paths, cfg)
	a.eng.Log = a.p.Logf
	if testEngineHook != nil {
		testEngineHook(a.eng)
	}
	a.ready = true
	return nil
}

func newRoot(p *ui.Printer) *cobra.Command {
	a := &app{p: p}
	var noColor bool
	root := &cobra.Command{
		Use:   "tuck",
		Short: "Your tools. Tucked in.",
		Long: `Tuck installs developer tools straight from Git repositories and release
artifacts, from any Git host, verified.

  tuck setup                   first run: put Tuck on your PATH
  tuck search ripgrep          find a package
  tuck in BurntSushi/ripgrep   install (verified)
  tuck up                      upgrade everything
  tuck out ripgrep             uninstall

Packages are Git repositories with release artifacts, on GitHub, GitLab,
Gitea/Forgejo or your own server (see 'tuck host --help'). Private repositories
need a token ('tuck auth --help'). Executables are linked into ~/.tuck/bin
(override with TUCK_HOME).`,
		SilenceUsage:  true,
		SilenceErrors: true,
		Version:       buildVersion(),
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			if noColor {
				p.Color = false
			}
			if p.JSON {
				p.Quiet = true // keep stdout machine-readable; errors still go to stderr
			}
		},
	}
	root.SetVersionTemplate(fmt.Sprintf("tuck %s (commit %s, built %s, %s/%s, %s)\n", buildVersion(), commit, date, runtime.GOOS, runtime.GOARCH, runtime.Version()))
	f := root.PersistentFlags()
	f.BoolVar(&p.JSON, "json", false, "machine-readable JSON output")
	f.BoolVarP(&p.Yes, "yes", "y", false, "assume yes for prompts (non-interactive)")
	f.BoolVarP(&p.Quiet, "quiet", "q", false, "only print errors and results")
	f.BoolVarP(&p.Verbose, "verbose", "v", false, "print diagnostic detail (secrets are redacted)")
	f.BoolVar(&noColor, "no-color", false, "disable colored output")

	groups := []struct {
		id, title string
		cmds      []*cobra.Command
	}{
		{"start", "Getting started:", []*cobra.Command{a.cmdSetup(), a.cmdSearch(), a.cmdPeek()}},
		{"tools", "Install and manage tools:", []*cobra.Command{
			a.cmdIn(), a.cmdOut(), a.cmdUp(), a.cmdList(), a.cmdWhich(),
			a.cmdPin(), a.cmdUnpin(), a.cmdRollback(), a.cmdAudit(),
		}},
		{"project", "Projects (tuck.toml and tuck.lock):", []*cobra.Command{a.cmdAdd(), a.cmdLock(), a.cmdSync()}},
		{"hosts", "Hosts and credentials:", []*cobra.Command{a.cmdHost(), a.cmdAuth()}},
		{"author", "For package authors:", []*cobra.Command{a.cmdInit(), a.cmdValidate()}},
		{"maint", "Maintenance:", []*cobra.Command{a.cmdDoctor(), a.cmdTidy(), a.cmdCache(), a.cmdSelfUpdate(), a.cmdVersion()}},
	}
	for _, g := range groups {
		root.AddGroup(&cobra.Group{ID: g.id, Title: g.title})
		for _, c := range g.cmds {
			c.GroupID = g.id
			root.AddCommand(c)
		}
	}
	root.AddCommand(envTopic())
	root.SetHelpCommandGroupID("maint")
	root.SetCompletionCommandGroupID("maint")
	return root
}
