package main

import (
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/spf13/cobra"
	"golang.org/x/term"

	"github.com/jokerapi-labs/tuck/internal/auth"
	"github.com/jokerapi-labs/tuck/internal/config"
)

func (a *app) cmdHost() *cobra.Command {
	host := &cobra.Command{Use: "host", Short: "Manage Git host aliases"}

	var typ string
	var insecure bool
	add := &cobra.Command{
		Use:   "add <alias> <url>",
		Short: "Add a host alias (e.g. a self-hosted GitLab)",
		Example: `  tuck host add work https://gitlab.company.com --type gitlab
  tuck auth login work
  tuck in work:team/internal-cli`,
		Args: cobra.ExactArgs(2),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			alias, raw := args[0], strings.TrimRight(args[1], "/")
			if typ == "" {
				if u, err := url.Parse(raw); err == nil {
					switch u.Host {
					case "github.com":
						typ = "github"
					case "gitlab.com":
						typ = "gitlab"
					}
				}
			}
			if typ == "" {
				return usagef("--type github|gitlab is required for %s", raw)
			}
			if err := a.cfg.AddHost(alias, config.Host{Type: typ, URL: raw, Insecure: insecure}); err != nil {
				return err
			}
			if err := a.cfg.Save(a.paths); err != nil {
				return err
			}
			a.p.Successf("added host %s → %s (%s)", alias, raw, typ)
			a.p.Infof("next: tuck auth login %s   (needed for private repositories)", alias)
			return nil
		},
	}
	add.Flags().StringVar(&typ, "type", "", "host type: github or gitlab (GitHub Enterprise, GitLab self-managed)")
	add.Flags().BoolVar(&insecure, "insecure", false, "allow plain http:// for a trusted internal host")

	list := &cobra.Command{
		Use:   "list",
		Short: "List configured hosts",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			type row struct {
				Alias   string `json:"alias"`
				Type    string `json:"type"`
				URL     string `json:"url"`
				Builtin bool   `json:"builtin"`
				Default bool   `json:"default"`
			}
			var rows []row
			var trs [][]string
			for _, h := range a.cfg.Aliases() {
				r := row{h.Name, h.Host.Type, h.Host.URL, h.Builtin, h.Name == a.cfg.Default()}
				rows = append(rows, r)
				note := ""
				if r.Builtin {
					note = "builtin"
				}
				if r.Default {
					note = strings.TrimSpace(note + " default")
				}
				trs = append(trs, []string{h.Name, h.Host.Type, h.Host.URL, note})
			}
			if a.p.JSON {
				return a.p.PrintJSON(rows)
			}
			a.p.Table([]string{"ALIAS", "TYPE", "URL", ""}, trs)
			return nil
		},
	}

	remove := &cobra.Command{
		Use:     "remove <alias>",
		Aliases: []string{"rm"},
		Short:   "Remove a host alias",
		Args:    cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			if err := a.cfg.RemoveHost(args[0]); err != nil {
				return err
			}
			if err := a.cfg.Save(a.paths); err != nil {
				return err
			}
			a.p.Successf("removed host %s (stored credentials, if any, remain; run `tuck auth logout %s` first next time)", args[0], args[0])
			return nil
		},
	}

	def := &cobra.Command{
		Use:   "default <alias>",
		Short: "Set the host used for bare owner/repo specs",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			if _, ok := a.cfg.Lookup(args[0]); !ok {
				return fmt.Errorf("unknown host %q", args[0])
			}
			a.cfg.DefaultHost = args[0]
			if err := a.cfg.Save(a.paths); err != nil {
				return err
			}
			a.p.Successf("bare owner/repo now resolves on %s", args[0])
			return nil
		},
	}
	host.AddCommand(add, list, remove, def)
	return host
}

func (a *app) cmdAuth() *cobra.Command {
	authCmd := &cobra.Command{Use: "auth", Short: "Manage credentials for Git hosts"}

	var withToken bool
	login := &cobra.Command{
		Use:   "login <alias>",
		Short: "Store a token for a host in the OS keychain",
		Long: `Store a personal access token for a host. The token goes to your OS keychain,
never to a config file.

Use the least privilege that works:
  GitHub  fine-grained token with "Contents: Read-only" (and Metadata) on the
          repositories you need, or a classic token with the 'repo' scope for private repos
  GitLab  a token with the 'read_api' and 'read_repository' scopes

Instead of storing a token you can set TUCK_TOKEN_<HOST>, GITHUB_TOKEN or GITLAB_TOKEN.`,
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			h, ok := a.cfg.Lookup(args[0])
			if !ok {
				return fmt.Errorf("unknown host %q; add it with `tuck host add`", args[0])
			}
			var tok string
			switch {
			case withToken:
				b, err := io.ReadAll(io.LimitReader(os.Stdin, 4096))
				if err != nil {
					return err
				}
				tok = strings.TrimSpace(string(b))
			case term.IsTerminal(int(os.Stdin.Fd())):
				fmt.Fprintf(a.p.Err, "Token for %s (input hidden): ", h.URL)
				b, err := term.ReadPassword(int(os.Stdin.Fd()))
				fmt.Fprintln(a.p.Err)
				if err != nil {
					return err
				}
				tok = strings.TrimSpace(string(b))
			default:
				return usagef("no terminal to prompt on; pipe the token and pass --with-token")
			}
			if tok == "" || strings.ContainsAny(tok, " \t\r\n") {
				return usagef("the token is empty or contains whitespace")
			}
			if err := a.eng.Auth.Save(h.URL, tok); err != nil {
				return fmt.Errorf("could not store the token in the OS keychain: %w\nSet TUCK_TOKEN_%s in your environment instead", err, envKey(h.URL))
			}
			a.p.Successf("stored a token for %s in the OS keychain", h.URL)
			return nil
		},
	}
	login.Flags().BoolVar(&withToken, "with-token", false, "read the token from stdin")

	status := &cobra.Command{
		Use:   "status",
		Short: "Show which hosts have credentials (never prints secrets)",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			type row struct {
				Alias  string `json:"alias"`
				URL    string `json:"url"`
				Source string `json:"source"`
			}
			var rows []row
			var trs [][]string
			for _, h := range a.cfg.Aliases() {
				_, src := a.eng.Auth.Token(h.Host.URL, h.Host.Type)
				s := string(src)
				if src == auth.SourceNone {
					s = "not logged in"
				}
				rows = append(rows, row{h.Name, h.Host.URL, s})
				trs = append(trs, []string{h.Name, h.Host.URL, s})
			}
			if a.p.JSON {
				return a.p.PrintJSON(rows)
			}
			a.p.Table([]string{"ALIAS", "URL", "CREDENTIALS"}, trs)
			return nil
		},
	}

	logout := &cobra.Command{
		Use:   "logout <alias>",
		Short: "Remove the stored token for a host",
		Long:  "Remove the token from the OS keychain. Also revoke it at the provider (GitHub/GitLab token settings) if it may have been exposed; environment variables are not touched.",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := a.init(); err != nil {
				return err
			}
			h, ok := a.cfg.Lookup(args[0])
			if !ok {
				return fmt.Errorf("unknown host %q", args[0])
			}
			if err := a.eng.Auth.Remove(h.URL); err != nil {
				return err
			}
			a.p.Successf("removed the stored token for %s. Revoke it at the provider if it may have leaked.", h.URL)
			return nil
		},
	}
	authCmd.AddCommand(login, status, logout)
	return authCmd
}

func envKey(hostURL string) string {
	u, err := url.Parse(hostURL)
	h := hostURL
	if err == nil && u.Hostname() != "" {
		h = u.Hostname()
	}
	return strings.NewReplacer(".", "_", "-", "_").Replace(strings.ToUpper(h))
}
