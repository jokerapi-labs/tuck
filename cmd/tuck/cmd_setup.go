package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/spf13/cobra"

	"github.com/jokerapi-labs/tuck/internal/auth"
	"github.com/jokerapi-labs/tuck/internal/state"
	"github.com/jokerapi-labs/tuck/internal/ui"
)

const (
	rcBegin = "# >>> tuck >>>"
	rcEnd   = "# <<< tuck <<<"
)

func (a *app) cmdSetup() *cobra.Command {
	var shell string
	var noModify bool
	cmd := &cobra.Command{
		Use:   "setup",
		Short: "Get started: put Tuck's bin directory on PATH and check your setup",
		Example: `  tuck setup                     asks before changing your shell profile
  tuck setup --yes               no questions
  tuck setup --no-modify-path    only print what to add`,
		Long: `Prepare Tuck for use. It creates Tuck's directories, offers to add its bin
directory to your shell's PATH (asking first; it only ever appends one clearly
marked block, and running it again changes nothing), and tells you about
credentials, the default host and shell completions.`,
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			p := a.p
			if err := a.paths.EnsureDirs(); err != nil {
				return err
			}
			p.Successf("Tuck home: %s", a.paths.Home)

			if a.binOnPath() {
				p.Successf("%s is on your PATH", a.paths.Bin)
			} else if err := a.setupPath(shell, noModify); err != nil {
				return err
			}

			def, src := a.cfg.UserScope().Default()
			h, _ := a.cfg.Lookup(def)
			p.Successf("bare owner/repo installs from %s (%s, %s)", def, h.URL, src)
			p.Infof("  change it: tuck host default <alias>    add hosts: tuck host add <alias> <url>")

			if _, srcTok := a.eng.Auth.Token(a.eng.CredRef("gh", h)); srcTok != auth.SourceNone && def == "gh" {
				p.Successf("GitHub credentials found (%s)", srcTok)
			} else if def == "gh" {
				p.Infof("No GitHub token: public installs work, with GitHub's lower anonymous rate limit.")
				if _, err := exec.LookPath("gh"); err == nil {
					p.Infof("  reuse the GitHub CLI's login:  gh auth token | tuck auth login gh --with-token")
				} else {
					p.Infof("  for private repos or heavy use: tuck auth login gh")
				}
			}

			sh := detectShell(shell)
			switch sh {
			case "zsh":
				p.Infof("Shell completions (zsh): add to ~/.zshrc after compinit:  source <(tuck completion zsh)")
			case "bash":
				p.Infof("Shell completions (bash, needs bash-completion):  source <(tuck completion bash)")
			case "fish":
				p.Infof("Shell completions (fish):  tuck completion fish > ~/.config/fish/completions/tuck.fish")
			case "powershell":
				p.Infof("Shell completions (PowerShell):  tuck completion powershell | Out-String | Invoke-Expression")
			}
			p.Infof("\nYou're set. Try:\n  tuck search ripgrep\n  tuck in BurntSushi/ripgrep\n  tuck list")
			return nil
		},
	}
	cmd.Flags().StringVar(&shell, "shell", "", "shell to configure: zsh, bash, fish (default: from $SHELL)")
	cmd.Flags().BoolVar(&noModify, "no-modify-path", false, "only print what to add to your shell profile")
	return cmd
}

func (a *app) binOnPath() bool {
	for _, d := range filepath.SplitList(os.Getenv("PATH")) {
		if sameDir(d, a.paths.Bin) {
			return true
		}
	}
	return false
}

func detectShell(flag string) string {
	if flag != "" {
		return flag
	}
	if runtime.GOOS == "windows" {
		return "powershell"
	}
	return filepath.Base(os.Getenv("SHELL"))
}

// rcFile returns the profile to edit and the block to put in it.
func rcFile(shell, bin string) (string, string, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return "", "", err
	}
	switch shell {
	case "zsh":
		dir := os.Getenv("ZDOTDIR")
		if dir == "" {
			dir = home
		}
		return filepath.Join(dir, ".zshrc"), "export PATH=" + shellQuote(bin) + `:"$PATH"`, nil
	case "bash":
		rc := filepath.Join(home, ".bashrc")
		if runtime.GOOS == "darwin" { // Terminal.app starts login shells
			rc = filepath.Join(home, ".bash_profile")
		}
		return rc, "export PATH=" + shellQuote(bin) + `:"$PATH"`, nil
	case "fish":
		return filepath.Join(home, ".config", "fish", "conf.d", "tuck.fish"), "set -gx PATH " + fishQuote(bin) + " $PATH", nil
	}
	return "", "", fmt.Errorf("unsupported shell %q", shell)
}

func fishQuote(s string) string {
	return "'" + strings.NewReplacer(`\`, `\\`, `'`, `\'`).Replace(s) + "'"
}

func (a *app) setupPath(shell string, noModify bool) error {
	p := a.p
	sh := detectShell(shell)
	if isWindows() {
		return a.setupWindowsPath(noModify)
	}
	rc, line, err := rcFile(sh, a.paths.Bin)
	if err != nil {
		p.Warnf("%s is not on your PATH, and Tuck does not know how to configure %q. Add this to your shell profile:\n  %s", a.paths.Bin, sh, pathLine(a.paths.Bin))
		return nil
	}
	if noModify {
		p.Infof("Add this to %s:\n  %s", rc, line)
		return nil
	}
	if b, err := os.ReadFile(rc); err == nil && strings.Contains(string(b), rcBegin) {
		p.Successf("%s already sets up Tuck; open a new terminal (or `source %s`)", rc, rc)
		return nil
	}
	if !p.Interactive() && !p.Yes {
		p.Infof("%s is not on your PATH. Add this to %s (or re-run with --yes to let Tuck do it):\n  %s", a.paths.Bin, rc, line)
		return nil
	}
	ok, err := p.Confirm(fmt.Sprintf("Add %s to PATH in %s?", a.paths.Bin, rc))
	if err != nil && !errors.Is(err, ui.ErrNeedsConfirmation) {
		return err
	}
	if !ok {
		p.Infof("Skipped. Add this yourself:\n  %s", line)
		return nil
	}
	if err := appendBlock(rc, line); err != nil {
		return fmt.Errorf("could not update %s: %w", rc, err)
	}
	p.Successf("added Tuck to PATH in %s; open a new terminal (or `source %s`)", rc, rc)
	return nil
}

// winPathScript prepends $env:TUCK_SETUP_DIR to the user's Path in the
// registry. It keeps the value's REG_EXPAND_SZ type and unexpanded entries
// (unlike [Environment]::SetEnvironmentVariable, which flattens them), and
// the directory arrives through the environment, never inside the script.
const winPathScript = `$ErrorActionPreference = 'Stop'
$d = $env:TUCK_SETUP_DIR
$k = (Get-Item -Path 'HKCU:').OpenSubKey('Environment', $true)
try {
  $p = [string]$k.GetValue('Path', '', [Microsoft.Win32.RegistryValueOptions]::DoNotExpandEnvironmentNames)
  if (($p -split ';') -notcontains $d) {
    $parts = @($d) + @($p -split ';' | Where-Object { $_ })
    $joined = $parts -join ';'
    $k.SetValue('Path', $joined, [Microsoft.Win32.RegistryValueKind]::ExpandString)
    # Setting any user variable broadcasts the change to new terminals.
    [Environment]::SetEnvironmentVariable('TUCK_SETUP_DIR', '1', 'User')
    [Environment]::SetEnvironmentVariable('TUCK_SETUP_DIR', $null, 'User')
  }
} finally { $k.Close() }`

func (a *app) setupWindowsPath(noModify bool) error {
	p, bin := a.p, a.paths.Bin
	manual := "add " + bin + " to your user Path (Settings > System > About > Advanced system settings > Environment Variables)"
	if noModify {
		p.Infof("%s is not on your PATH. To fix it, %s, or run `tuck setup` without --no-modify-path.", bin, manual)
		return nil
	}
	if !p.Interactive() && !p.Yes {
		p.Infof("%s is not on your PATH. Re-run with --yes to let Tuck add it, or %s.", bin, manual)
		return nil
	}
	ok, err := p.Confirm(fmt.Sprintf("Add %s to your user PATH?", bin))
	if err != nil && !errors.Is(err, ui.ErrNeedsConfirmation) {
		return err
	}
	if !ok {
		p.Infof("Skipped. To do it yourself, %s.", manual)
		return nil
	}
	ps := filepath.Join(os.Getenv("SystemRoot"), "System32", "WindowsPowerShell", "v1.0", "powershell.exe")
	if _, err := os.Stat(ps); err != nil {
		if ps, err = exec.LookPath("powershell.exe"); err != nil {
			return fmt.Errorf("PowerShell not found; %s", manual)
		}
	}
	c := exec.Command(ps, "-NoProfile", "-NonInteractive", "-Command", winPathScript)
	c.Env = append(os.Environ(), "TUCK_SETUP_DIR="+bin)
	if out, err := c.CombinedOutput(); err != nil {
		return fmt.Errorf("could not update your PATH (%v): %s\n%s", err, strings.TrimSpace(string(out)), manual)
	}
	p.Successf("added %s to your user PATH; open a new terminal", bin)
	p.Infof("  for this terminal only:  %s", pathLine(bin))
	return nil
}

// appendBlock appends a marked block, creating the file (and for fish its
// directory) if needed, and keeps existing permissions.
func appendBlock(path, line string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	defer f.Close()
	_, err = fmt.Fprintf(f, "\n%s\n%s\n%s\n", rcBegin, line, rcEnd)
	return err
}

func (a *app) cmdWhich() *cobra.Command {
	return &cobra.Command{
		Use:               "which <command>",
		Short:             "Show which package provides a command and where its file is",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeBins,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			st, err := state.Load(a.paths)
			if err != nil {
				return err
			}
			name := strings.TrimSuffix(args[0], ".exe")
			pkg, ok := st.BinOwner(name)
			if !ok {
				if p, err := exec.LookPath(args[0]); err == nil {
					return fmt.Errorf("%s is not managed by Tuck (it is %s)", args[0], p)
				}
				return fmt.Errorf("%s is not managed by Tuck", args[0])
			}
			var file string
			for _, b := range pkg.Current.Bins {
				if b.Name == name {
					file = filepath.Join(a.paths.Store, filepath.FromSlash(pkg.Current.StoreDir), filepath.FromSlash(b.Path))
				}
			}
			if a.p.JSON {
				return a.p.PrintJSON(map[string]string{"command": name, "package": pkg.Spec, "version": pkg.Current.Tag, "file": file})
			}
			a.p.Printf("%s  %s %s\n  %s\n", name, pkg.Spec, pkg.Current.Tag, file)
			return nil
		},
	}
}

func completeBins(_ *cobra.Command, args []string, _ string) ([]string, cobra.ShellCompDirective) {
	a := completionApp()
	if a == nil || len(args) > 0 {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	st, err := state.Load(a.paths)
	if err != nil {
		return nil, cobra.ShellCompDirectiveNoFileComp
	}
	var out []string
	for _, p := range st.Sorted() {
		for _, b := range p.Current.Bins {
			out = append(out, b.Name+"\t"+p.Spec)
		}
	}
	return out, cobra.ShellCompDirectiveNoFileComp
}

func envTopic() *cobra.Command {
	return &cobra.Command{
		Use:   "environment",
		Short: "Environment variables Tuck reads",
		Long: `Environment variables:

  TUCK_HOME             where Tuck keeps everything (default ~/.tuck)
  TUCK_CONFIG           config file (default $TUCK_HOME/config.json)
  TUCK_DEFAULT_HOST     host for bare owner/repo in this shell or CI job,
                        overriding 'tuck host default' (not inside a project)
  TUCK_TOKEN_<HOST>     token for one host, e.g. TUCK_TOKEN_GITLAB_CORP_EXAMPLE
                        (dots and dashes become underscores)
  GH_TOKEN, GITHUB_TOKEN    tokens for github.com only
  GITLAB_TOKEN              token for gitlab.com only
  CODEBERG_TOKEN            token for codeberg.org only
  NO_COLOR              disable colors
  HTTPS_PROXY, NO_PROXY standard proxy settings

An alias added with --token-env NAME reads its token from $NAME first.
Tokens are only ever sent to the host they belong to.`,
	}
}
