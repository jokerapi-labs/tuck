# Hosts and credentials

Public repositories on GitHub need no setup. This guide covers everything
else: private repositories, GitHub Enterprise, GitLab (hosted or
self-managed), Gitea and Forgejo, several accounts on one host, and changing
which host a bare `owner/repo` means.

## Hosts and aliases

A package spec names its host with an alias prefix:

```sh
tuck in sharkdp/bat                 # the default host (github.com unless you change it)
tuck in gh:sharkdp/bat              # github.com, explicitly
tuck in gl:gitlab-org/cli           # gitlab.com (subgroups work: gl:group/sub/tool)
tuck in codeberg:owner/tool         # codeberg.org
tuck in gitea:owner/tool            # gitea.com
tuck in https://git.corp.example/team/tool   # a full URL works too
```

The builtin aliases are `gh`, `gl`, `codeberg` and `gitea`. Add your own for
any server. Tuck detects the type (GitHub, GitLab or Gitea/Forgejo) if you
leave out `--type`:

```sh
tuck host add work https://gitlab.corp.example
tuck host add ghe  https://github.corp.example --type github
tuck in work:platform/deploy-tool
tuck host list                      # every host, where it came from, which is default
```

You can have as many aliases as you like, including several for one server
(see [several accounts](#several-accounts-on-one-host)). Only `https://` is
accepted. For a trusted internal server without TLS, `--insecure` allows
`http://` for that alias, and `tuck doctor` keeps reminding you about it.

## The default host

A bare `owner/repo` resolves to the default host. Change it when most of your
tools come from somewhere other than GitHub:

```sh
tuck host default work              # bare owner/repo now means work:owner/repo
tuck host default                   # show it, and where the setting comes from
tuck host default --unset           # back to github.com
```

Precedence, highest first:

1. `--host` on the command
2. the `TUCK_DEFAULT_HOST` environment variable (one shell, one CI job)
3. `tuck host default`
4. `gh` (github.com)

Inside a project (a directory with `tuck.toml`), the project's own
`defaultHost` applies instead, and your personal default and `--host` are
ignored. That way a project resolves the same way on every teammate's machine
(see [Projects and CI](projects-and-ci.md)).

## One-off hosts

To install from a server once, without saving anything:

```sh
tuck in team/tool --host https://git.oneoff.example
tuck in team/tool --host https://git.oneoff.example --host-type gitea
tuck in team/tool --host work       # an existing alias, for this command only
```

Tuck records where each package came from, so `tuck up` keeps upgrading it from
the same server, even if you later point an alias somewhere else.

## Private repositories: personal access tokens

Give Tuck a personal access token (PAT) for the host:

```sh
tuck auth login gh                  # prompts for the token; input is hidden
tuck auth login work                # an alias you added
tuck auth login https://git.oneoff.example   # a host without an alias
```

Already signed in to the GitHub CLI? Reuse its token:

```sh
gh auth token | tuck auth login gh --with-token
```

`tuck auth login` checks the token with the host before saving it. It tells you
which account it belongs to, warns when the token has more power than Tuck
needs, and warns when it expires within two weeks. Then:

```sh
tuck in my-org/private-tool
tuck auth status                    # which hosts have tokens, and from where
tuck auth status --check            # also verify each one with its host
tuck auth logout work
```

### What scopes to grant

Grant only read access. Tuck never writes to a host.

| Host | Token | Scopes / permissions |
|---|---|---|
| GitHub | fine-grained (recommended) | the repositories you need; **Contents: Read-only** |
| GitHub | classic | `repo` (classic tokens cannot be narrower for private repos) |
| GitLab | personal, group or project token | `read_api` and `read_repository` |
| Gitea / Forgejo | access token | `read:repository` |

### Where tokens live and where they go

- Tokens saved with `tuck auth login` go into your OS keychain: macOS
  Keychain, Windows Credential Manager, or the Secret Service on Linux. They
  are never written to Tuck's files.
- A token is bound to its alias and server URL. It is only ever sent to that
  server. When a download redirects to another host (a CDN, object storage),
  the token is dropped before following the redirect.
- Tokens never appear in output, logs, `--verbose` traces or error messages.

### Environment variables

For CI, containers, or machines without a keychain, use environment variables.
Tuck looks for a token in this order and uses the first it finds:

1. the alias's own variable, set with `tuck host add <alias> <url> --token-env NAME`
2. a token saved with `tuck auth login <alias>`
3. `TUCK_TOKEN_<HOST>`: the host name in capitals with dots and dashes as
   underscores, e.g. `TUCK_TOKEN_GITLAB_CORP_EXAMPLE` for `gitlab.corp.example`
4. `GH_TOKEN` or `GITHUB_TOKEN` for github.com only, `GITLAB_TOKEN` for
   gitlab.com only, and `CODEBERG_TOKEN` for codeberg.org only
5. a token saved with `tuck auth login <url>`

A variable for one host is never sent to another. For example, `GITHUB_TOKEN`
is not used for your GitHub Enterprise server; give that server its own
`TUCK_TOKEN_…` or `--token-env`.

## Several accounts on one host

Add one alias per account, each with its own token:

```sh
tuck host add gh-work     https://github.com --token-env WORK_GH_TOKEN
tuck host add gh-personal https://github.com
tuck auth login gh-personal

tuck in gh-work:acme/internal-cli         # uses $WORK_GH_TOKEN
tuck in gh-personal:me/dotfiles-tool      # uses the keychain token
```

## Troubleshooting

| Symptom | Fix |
|---|---|
| `not found` for a repository you can open in a browser | it is private: `tuck auth login <alias>` |
| `401` / `bad credentials` | the token expired or was revoked: log in again |
| rate limited on GitHub | log in: authenticated requests get a far higher limit |
| `unknown host "x"` | `tuck host list`, then `tuck host add x <url>` |
| alias works for you but not for a teammate | declare it in the project's `tuck.toml` `[hosts]` |

`tuck doctor` shows the default host and its source, and for each host whether
a token was found and where. It never shows the token itself.
