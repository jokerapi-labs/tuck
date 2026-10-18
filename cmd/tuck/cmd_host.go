package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/jokerapi-labs/tuck/internal/auth"
	"github.com/jokerapi-labs/tuck/internal/config"
	"github.com/jokerapi-labs/tuck/internal/engine"
	"github.com/jokerapi-labs/tuck/internal/provider"
	"github.com/jokerapi-labs/tuck/internal/state"
)

// hostFlags are --host/--host-type on commands that take package specs.
type hostFlags struct{ host, typ string }

func (h *hostFlags) register(cmd *cobra.Command) {
	cmd.Flags().StringVar(&h.host, "host", "", "host for bare owner/repo in this command: an alias, or a URL for a one-off host (e.g. https://git.corp.example)")
	cmd.Flags().StringVar(&h.typ, "host-type", "", "type of a one-off --host URL: github, gitlab or gitea (detected if omitted)")
	_ = cmd.RegisterFlagCompletionFunc("host", func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
		return completeAliases()
	})
	_ = cmd.RegisterFlagCompletionFunc("host-type", cobra.FixedCompletions(config.Types, cobra.ShellCompDirectiveNoFileComp))
}

// apply sets the engine override. It must run after a.init().
func (h *hostFlags) apply(a *app) error {
	if h.host == "" {
		if h.typ != "" {
			return usagef("--host-type needs --host <url>")
		}
		return nil
	}
	if strings.Contains(h.host, "://") {
		if h.typ != "" && !config.ValidType(h.typ) {
			return usagef("--host-type must be one of %s", strings.Join(config.Types, ", "))
		}
		norm, err := config.NormalizeURL(h.host, false)
		if err != nil {
			return usagef("--host: %v", err)
		}
		a.eng.Override = &engine.HostOverride{Host: config.Host{Type: h.typ, URL: norm}}
		return nil
	}
	if h.typ != "" {
		return usagef("--host-type only applies to a --host URL; %q is an alias", h.host)
	}
	if _, ok := a.eng.Scope.Lookup(h.host); !ok {
		return usagef("unknown host %q; see `tuck host list`, or pass a URL", h.host)
	}
	a.eng.Override = &engine.HostOverride{Alias: h.host}
	return nil
}

func (a *app) cmdHost() *cobra.Command {
	host := &cobra.Command{
		Use:   "host",
		Short: "Manage Git hosts: aliases, the default host, self-hosted instances",
		Long: `Tuck knows these hosts out of the box:

  gh        https://github.com     (the default for bare owner/repo)
  gl        https://gitlab.com
  codeberg  https://codeberg.org
  gitea     https://gitea.com

Add your own, as many as you like, including several for the same server
(say, personal and work accounts on github.com):

  tuck host add work https://github.example.com     GitHub Enterprise
  tuck host add corp https://git.corp.example        type detected automatically
  tuck host add mywork https://github.com --token-env WORK_GITHUB_TOKEN

Then install with the alias as a prefix (tuck in work:team/tool), make it the
default (tuck host default work), or use a host once without adding it
(tuck in team/tool --host https://git.corp.example).`,
	}

	var typ, tokenEnv string
	var insecure, makeDefault, force bool
	add := &cobra.Command{
		Use:   "add <alias> <url>",
		Short: "Add a host alias (GitHub Enterprise, self-hosted GitLab, Gitea, Forgejo...)",
		Example: `  tuck host add work https://gitlab.company.com
  tuck host add ghe https://github.example.com --type github --default
  tuck host add personal https://github.com --token-env PERSONAL_GH_TOKEN`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			alias := args[0]
			norm, err := config.NormalizeURL(args[1], insecure)
			if err != nil {
				return usagef("%v", err)
			}
			if old, ok := a.cfg.Hosts[alias]; ok && !force && old.URL != norm {
				return fmt.Errorf("alias %q already points to %s; pass --force to replace it", alias, old.URL)
			}
			if typ == "" {
				a.p.Infof("detecting the type of %s ...", norm)
				t, err := a.eng.DetectType(cmd.Context(), norm)
				if err != nil {
					return err
				}
				typ = t
				a.p.Infof("detected %s", typ)
			}
			if err := a.cfg.AddHost(alias, config.Host{Type: typ, URL: norm, Insecure: insecure, TokenEnv: tokenEnv}); err != nil {
				return err
			}
			if makeDefault {
				a.cfg.DefaultHost = alias
			}
			if err := a.cfg.Save(a.paths); err != nil {
				return err
			}
			if a.p.JSON {
				return a.p.PrintJSON(map[string]any{"alias": alias, "type": typ, "url": norm, "default": makeDefault})
			}
			a.p.Successf("added host %s → %s (%s)", alias, norm, typ)
			if insecure {
				a.p.Warnf("%s uses plain http: downloads are only as trustworthy as your network", alias)
			}
			if makeDefault {
				a.p.Successf("bare owner/repo now resolves on %s", alias)
			}
			a.p.Infof("next:\n  tuck auth login %s      only needed for private repositories\n  tuck in %s:owner/repo", alias, alias)
			return nil
		},
	}
	add.Flags().StringVar(&typ, "type", "", "host type: github, gitlab or gitea (detected if omitted)")
	add.Flags().StringVar(&tokenEnv, "token-env", "", "environment variable holding this alias's token (for several accounts on one host)")
	add.Flags().BoolVar(&insecure, "insecure", false, "allow plain http:// for a trusted internal host")
	add.Flags().BoolVar(&makeDefault, "default", false, "also make this the default host for bare owner/repo")
	add.Flags().BoolVar(&force, "force", false, "replace an existing alias")
	_ = add.RegisterFlagCompletionFunc("type", cobra.FixedCompletions(config.Types, cobra.ShellCompDirectiveNoFileComp))

	list := &cobra.Command{
		Use:     "list",
		Aliases: []string{"ls"},
		Short:   "List hosts and show which one is the default",
		Args:    cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			def, src := a.eng.Scope.Default()
			type row struct {
				Alias    string `json:"alias"`
				Type     string `json:"type"`
				URL      string `json:"url"`
				Origin   string `json:"origin"`
				Default  bool   `json:"default"`
				TokenEnv string `json:"tokenEnv,omitempty"`
				Insecure bool   `json:"insecure,omitempty"`
			}
			var rows []row
			var trs [][]string
			for _, e := range a.eng.Scope.Entries() {
				r := row{e.Alias, e.Host.Type, e.Host.URL, string(e.Origin), e.Alias == def, e.Host.TokenEnv, e.Host.Insecure}
				rows = append(rows, r)
				var notes []string
				if r.Default {
					notes = append(notes, a.p.Green("default"))
				}
				if r.TokenEnv != "" {
					notes = append(notes, "token from $"+r.TokenEnv)
				}
				if r.Insecure {
					notes = append(notes, a.p.Yellow("insecure"))
				}
				trs = append(trs, []string{e.Alias, e.Host.Type, e.Host.URL, string(e.Origin), strings.Join(notes, ", ")})
			}
			if a.p.JSON {
				return a.p.PrintJSON(map[string]any{"default": def, "defaultSource": src, "hosts": rows})
			}
			a.p.Table([]string{"ALIAS", "TYPE", "URL", "ORIGIN", ""}, trs)
			a.p.Infof("\nbare owner/repo resolves on %s (%s)", def, src)
			return nil
		},
	}

	remove := &cobra.Command{
		Use:               "remove <alias>",
		Aliases:           []string{"rm"},
		Short:             "Remove a host alias and its stored token",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeUserAliases,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			alias := args[0]
			h, ok := a.cfg.Hosts[alias]
			if err := a.cfg.RemoveHost(alias); err != nil {
				return err
			}
			if err := a.cfg.Save(a.paths); err != nil {
				return err
			}
			if ok {
				if err := a.eng.Auth.Remove(auth.Ref{URL: h.URL, Alias: alias}); err != nil {
					a.p.Warnf("could not remove the stored token for %s: %v", alias, err)
				}
			}
			a.p.Successf("removed host %s (and its stored token, if any)", alias)
			if n := packagesOnHost(a, h.URL); n > 0 {
				a.p.Infof("%d installed package(s) came from %s; they keep working and upgrade from %s directly", n, alias, h.URL)
			}
			return nil
		},
	}

	var unset bool
	def := &cobra.Command{
		Use:   "default [alias]",
		Short: "Show or set the host used for bare owner/repo",
		Example: `  tuck host default              show it and where it comes from
  tuck host default work         bare owner/repo now installs from "work"
  tuck host default --unset      back to github.com
  TUCK_DEFAULT_HOST=work tuck in team/tool    for one command or CI job`,
		Long: `Show or set the default host for bare owner/repo specs.

The default is chosen in this order: --host on the command, the
TUCK_DEFAULT_HOST environment variable, this setting, then gh (github.com).
Inside a project, tuck.toml's own defaultHost applies instead, so a project
resolves the same way on every machine.`,
		Args:              cobra.MaximumNArgs(1),
		ValidArgsFunction: completeAliasesArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			switch {
			case unset:
				a.cfg.DefaultHost = ""
			case len(args) == 1:
				if _, ok := a.cfg.Lookup(args[0]); !ok {
					return fmt.Errorf("unknown host %q; add it with `tuck host add`", args[0])
				}
				a.cfg.DefaultHost = args[0]
			default:
				d, src := a.cfg.UserScope().Default()
				if a.p.JSON {
					return a.p.PrintJSON(map[string]string{"default": d, "source": src})
				}
				a.p.Printf("%s (%s)\n", d, src)
				return nil
			}
			if err := a.cfg.Save(a.paths); err != nil {
				return err
			}
			d, src := a.cfg.UserScope().Default()
			a.p.Successf("bare owner/repo now resolves on %s", a.cfg.Default())
			if src == config.DefaultHostEnv {
				a.p.Warnf("%s is set in your environment and overrides this (currently %s)", config.DefaultHostEnv, d)
			}
			return nil
		},
	}
	def.Flags().BoolVar(&unset, "unset", false, "go back to the builtin default (gh)")
	host.AddCommand(add, list, remove, def)
	return host
}

func packagesOnHost(a *app, url string) int {
	st, err := state.Load(a.paths)
	if err != nil {
		return 0
	}
	n := 0
	for _, p := range st.Packages {
		if p.HostURL == url {
			n++
		}
	}
	return n
}

// loginTarget resolves `tuck auth login <alias|url>` to a host and whose
// credentials to store.
func (a *app) loginTarget(ctx context.Context, arg string) (config.Host, auth.Ref, error) {
	if strings.Contains(arg, "://") {
		norm, err := config.NormalizeURL(arg, false)
		if err != nil {
			return config.Host{}, auth.Ref{}, usagef("%v", err)
		}
		h := config.Host{URL: norm}
		for _, e := range a.eng.Scope.Entries() {
			if e.Host.URL == norm {
				h.Type = e.Host.Type
			}
		}
		if h.Type == "" {
			t, err := a.eng.DetectType(ctx, norm)
			if err != nil {
				return h, auth.Ref{}, err
			}
			h.Type = t
		}
		return h, auth.Ref{URL: norm}, nil
	}
	h, ok := a.eng.Scope.Lookup(arg)
	if !ok {
		return h, auth.Ref{}, fmt.Errorf("unknown host %q; add it with `tuck host add`, or log in to a URL", arg)
	}
	return h, a.eng.CredRef(arg, h), nil
}

func (a *app) cmdAuth() *cobra.Command {
	authCmd := &cobra.Command{
		Use:   "auth",
		Short: "Manage credentials (personal access tokens) for private repositories",
		Long: `Public repositories need no credentials. For private ones, give Tuck a
personal access token (PAT) for the host. Tuck stores it in your OS keychain,
never in a file, sends it only to that host, and redacts it from all output.

Least privilege that works:
  GitHub   fine-grained token: Repository access to the repos you need,
           permission "Contents: Read-only" (Metadata is added automatically).
           Classic token: the 'repo' scope.
  GitLab   scopes 'read_api' and 'read_repository'.
  Gitea    scope 'read:repository'.

Tokens are looked up in this order:
  1. the alias's own variable (tuck host add --token-env NAME)
  2. a token saved with 'tuck auth login <alias>'
  3. TUCK_TOKEN_<HOST>, e.g. TUCK_TOKEN_GITLAB_CORP_EXAMPLE
  4. GH_TOKEN / GITHUB_TOKEN (github.com only), GITLAB_TOKEN (gitlab.com only),
     CODEBERG_TOKEN (codeberg.org only)
  5. a token saved with 'tuck auth login <url>'`,
	}

	var withToken, noVerify bool
	login := &cobra.Command{
		Use:   "login <alias|url>",
		Short: "Save a personal access token for a host in the OS keychain",
		Example: `  tuck auth login gh                                  prompts for the token (hidden)
  gh auth token | tuck auth login gh --with-token     reuse the GitHub CLI's token
  tuck auth login work --with-token < token.txt
  tuck auth login https://git.oneoff.example          a host without an alias`,
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeAliasesArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			ctx := cmd.Context()
			h, ref, err := a.loginTarget(ctx, args[0])
			if err != nil {
				return err
			}
			tok, err := a.readToken(withToken, h.URL)
			if err != nil {
				return err
			}
			var id provider.Identity
			if !noVerify {
				id, err = a.verifyToken(ctx, h, tok)
				if err != nil {
					return err
				}
			}
			if err := a.eng.Auth.Save(ref, tok); err != nil {
				return fmt.Errorf("could not store the token in the OS keychain: %w\nUse an environment variable instead: %s", err, auth.HostEnvName(h.URL))
			}
			who := ""
			if id.Login != "" {
				who = " as " + id.Login
			}
			if a.p.JSON {
				return a.p.PrintJSON(map[string]any{"host": h.URL, "alias": ref.Alias, "login": id.Login, "verified": !noVerify})
			}
			a.p.Successf("logged in to %s%s; the token is in your OS keychain", nameOf(ref), who)
			if ref.TokenEnv != "" && os.Getenv(ref.TokenEnv) != "" {
				a.p.Warnf("$%s is set and takes precedence over the saved token", ref.TokenEnv)
			}
			return nil
		},
	}
	login.Flags().BoolVar(&withToken, "with-token", false, "read the token from stdin")
	login.Flags().BoolVar(&noVerify, "no-verify", false, "save without checking the token with the host (offline)")

	var check bool
	status := &cobra.Command{
		Use:   "status",
		Short: "Show which hosts have credentials and where they come from (never prints tokens)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			type row struct {
				Alias  string `json:"alias"`
				URL    string `json:"url"`
				Source string `json:"source"`
				Login  string `json:"login,omitempty"`
				Valid  *bool  `json:"valid,omitempty"`
				Error  string `json:"error,omitempty"`
			}
			var rows []row
			var trs [][]string
			for _, e := range a.eng.Scope.Entries() {
				tok, src := a.eng.Auth.Token(a.eng.CredRef(e.Alias, e.Host))
				r := row{Alias: e.Alias, URL: e.Host.URL, Source: string(src)}
				cell := string(src)
				if src == auth.SourceNone {
					cell = a.p.Dim("none (public repositories only)")
				} else if check {
					id, err := a.verifyToken(cmd.Context(), e.Host, tok)
					ok := err == nil
					r.Valid = &ok
					if ok {
						r.Login = id.Login
						cell += a.p.Green("  ✓ " + id.Login)
					} else {
						r.Error = firstLine(errText(err))
						cell += a.p.Red("  ✗ " + r.Error)
					}
				}
				rows = append(rows, r)
				trs = append(trs, []string{e.Alias, e.Host.URL, cell})
			}
			if a.p.JSON {
				return a.p.PrintJSON(rows)
			}
			a.p.Table([]string{"ALIAS", "URL", "CREDENTIALS"}, trs)
			return nil
		},
	}
	status.Flags().BoolVar(&check, "check", false, "verify each token with its host")

	logout := &cobra.Command{
		Use:               "logout <alias|url>",
		Short:             "Remove a saved token",
		Long:              "Remove the token saved for an alias (or URL) from the OS keychain. If the token may have been exposed, also revoke it in the host's token settings. Environment variables are not touched.",
		Args:              cobra.ExactArgs(1),
		ValidArgsFunction: completeAliasesArg,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			var ref auth.Ref
			if strings.Contains(args[0], "://") {
				norm, err := config.NormalizeURL(args[0], true)
				if err != nil {
					return usagef("%v", err)
				}
				ref = auth.Ref{URL: norm}
			} else {
				h, ok := a.eng.Scope.Lookup(args[0])
				if !ok {
					return fmt.Errorf("unknown host %q", args[0])
				}
				ref = a.eng.CredRef(args[0], h)
			}
			if err := a.eng.Auth.Remove(ref); err != nil {
				return err
			}
			a.p.Successf("removed the saved token for %s. Revoke it at the host if it may have leaked.", nameOf(ref))
			if ref.Alias != "" && a.eng.Auth.HasHostToken(ref.URL) {
				a.p.Infof("a host-wide token for %s is also saved; remove it with `tuck auth logout %s`", ref.URL, ref.URL)
			}
			if _, src := a.eng.Auth.Token(ref); src != auth.SourceNone {
				a.p.Infof("still authenticated via %s", src)
			}
			return nil
		},
	}
	authCmd.AddCommand(login, status, logout)
	return authCmd
}

func nameOf(r auth.Ref) string {
	if r.Alias != "" {
		return r.Alias + " (" + r.URL + ")"
	}
	return r.URL
}

const maxToken = 4096

func (a *app) readToken(fromStdin bool, hostURL string) (string, error) {
	var raw []byte
	var err error
	in, isFile := a.p.In.(*os.File)
	switch {
	case fromStdin:
		raw, err = io.ReadAll(io.LimitReader(a.p.In, maxToken+1))
	case isFile && term.IsTerminal(int(in.Fd())):
		a.p.Eprintf("Token for %s (input hidden): ", hostURL)
		raw, err = term.ReadPassword(int(in.Fd()))
		a.p.Eprintf("\n")
	default:
		return "", usagef("no terminal to prompt on; pipe the token and pass --with-token")
	}
	if err != nil {
		return "", err
	}
	if len(raw) > maxToken {
		return "", usagef("the token is longer than %d bytes", maxToken)
	}
	tok := strings.TrimSpace(string(raw))
	if tok == "" || strings.ContainsAny(tok, " \t\r\n") {
		return "", usagef("the token is empty or contains whitespace")
	}
	for _, r := range tok {
		if r < 0x21 || r > 0x7e {
			return "", usagef("the token contains characters a token cannot have")
		}
	}
	return tok, nil
}

// verifyToken asks the host who the token belongs to and warns about
// expiry and scopes broader than Tuck needs.
func (a *app) verifyToken(ctx context.Context, h config.Host, tok string) (provider.Identity, error) {
	pv, err := a.eng.NewProvider(h, tok)
	if err != nil {
		return provider.Identity{}, err
	}
	idr, ok := pv.(provider.Identifier)
	if !ok {
		return provider.Identity{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	id, err := idr.Whoami(ctx)
	if err != nil {
		if errors.Is(err, provider.ErrUnauthorized) {
			return id, fmt.Errorf("%s rejected the token (it may be mistyped, expired or revoked); nothing was saved", h.URL)
		}
		return id, fmt.Errorf("could not check the token with %s: %w\n(pass --no-verify to save it anyway)", h.URL, err)
	}
	if extra := broadScopes(h.Type, id.Scopes); len(extra) > 0 {
		a.p.Warnf("this token can do more than Tuck needs (%s). A read-only token is safer; see `tuck auth --help`", strings.Join(extra, ", "))
	}
	if !id.Expires.IsZero() {
		if d := time.Until(id.Expires); d < 14*24*time.Hour {
			a.p.Warnf("this token expires %s", id.Expires.Local().Format("2006-01-02"))
		}
	}
	return id, nil
}

// broadScopes lists scopes beyond what installing from releases requires.
func broadScopes(hostType string, scopes []string) []string {
	var ok map[string]bool
	switch hostType {
	case "github":
		ok = map[string]bool{"repo": true, "public_repo": true, "read:org": true, "read:packages": true, "read:user": true, "user:email": true}
	case "gitlab":
		ok = map[string]bool{"read_api": true, "read_repository": true, "read_user": true, "read_registry": true}
	default:
		return nil
	}
	var extra []string
	for _, s := range scopes {
		if !ok[s] {
			extra = append(extra, s)
		}
	}
	return extra
}
