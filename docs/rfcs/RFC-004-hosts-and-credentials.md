# RFC-004: Hosts and credentials

- **Status:** Draft (implemented in `internal/config`, `internal/auth`, `internal/engine/hosts.go`, `internal/provider`)
- **Date:** 2026-10-18
- **Depends on:** RFC-001

## Summary

A host is a Git server Tuck can install from, named by an alias. This RFC
covers the builtin and user aliases, the default host, one-off hosts, how a
server's type is detected, and how credentials are found, bound and
transmitted. The goal is that any number of servers and accounts can be used
side by side, and that a token can never reach a server it was not given for.

## 1. Aliases

An alias matches `^[a-z][a-z0-9-]{1,39}$`.

| Builtin | Server | Type |
|---|---|---|
| `gh` | https://github.com | github |
| `gl` | https://gitlab.com | gitlab |
| `codeberg` | https://codeberg.org | gitea |
| `gitea` | https://gitea.com | gitea |

`bb` is reserved and currently an error. Builtins cannot be redefined. Users
may add any number of aliases, including several for one server.

User aliases live in `config.json` (in `TUCK_HOME`, or at `TUCK_CONFIG`):

```json
{
  "version": 1,
  "defaultHost": "work",
  "hosts": {
    "work":     { "type": "gitlab", "url": "https://gitlab.corp.example" },
    "gh-work":  { "type": "github", "url": "https://github.com", "tokenEnv": "WORK_GH_TOKEN" },
    "lab":      { "type": "gitea",  "url": "http://git.lab.internal", "insecure": true }
  }
}
```

The file is validated strictly: unknown fields, an unknown `version`, invalid
aliases or URLs, and a `defaultHost` that names no host are errors. It holds
no secrets, and is written atomically with mode 0600.

### URL rules

Host URLs are normalized: the scheme and host are lowercased and any trailing
`/` is removed. They are rejected if they contain user info, a query, a
fragment or `..`. The scheme MUST be `https`, unless the alias sets
`insecure` (user configuration only). A path is allowed, for servers under a
prefix (`https://example.com/gitlab`).

## 2. Choosing the host for a spec

- `alias:path` uses that alias.
- A full URL uses the visible alias whose URL is the longest prefix of it. On
  a tie the preferred alias wins (the one from `--host`), then the default,
  then a builtin. If none matches, the URL is a one-off host (§3).
- A bare `owner/repo` uses the **default host**.

**Default host** precedence, highest first:

1. `--host <alias|url>` on the command;
2. `TUCK_DEFAULT_HOST`;
3. `defaultHost` in `config.json`;
4. `gh`.

**Inside a project**, the default is `tuck.toml`'s `defaultHost` (else `gh`),
and items 1–3 do not apply. Visible aliases are the builtins, the project's
`[hosts]`, and the user's aliases. A project alias that names a different URL
than a user alias of the same name is an error, never resolved silently.

Each installed package records the alias, server URL, type and path it
resolved to. Upgrades use the recorded server, not the alias, so re-pointing an
alias never redirects existing installs.

## 3. One-off hosts and type detection

A URL with no matching alias, or `--host <url>`, is used for one command
without being saved. Its type is `--host-type` if given. Otherwise it is
detected with anonymous requests (no credentials are ever sent while
detecting), in this order:

Well-known servers (`github.com`, `gitlab.com`, `codeberg.org`, `gitea.com`)
are recognized by name. Others are probed in this order:

1. **Gitea / Forgejo:** `GET /api/v1/version` returns JSON with a `version`.
2. **GitHub Enterprise:** `GET /api/v3/meta` carries an `X-GitHub-Request-Id`
   or `X-GitHub-Enterprise-Version` header (even on a 401).
3. **GitLab:** `GET /api/v4/version` carries `X-Gitlab-*` headers, returns
   `401 {"message":"401 Unauthorized"}`, or returns 200 with a `revision`.

If none of these match, detection fails, and the user is asked for
`--host-type`.

## 4. Credentials

### Lookup

For a host reached through alias `A` with URL `U`, the first token found is
used:

1. the environment variable named by `A`'s `tokenEnv` (user config only);
2. the OS keychain, account `U#A` (`tuck auth login A`);
3. `TUCK_TOKEN_<HOST>`, where `<HOST>` is `U`'s host name uppercased, with
   `.` and `-` replaced by `_` (`gitlab.corp.example` →
   `TUCK_TOKEN_GITLAB_CORP_EXAMPLE`);
4. `GH_TOKEN` or `GITHUB_TOKEN` only when `U` is `https://github.com`,
   `GITLAB_TOKEN` only for `https://gitlab.com`, and `CODEBERG_TOKEN` only for
   `https://codeberg.org`;
5. the OS keychain, account `U` (`tuck auth login <url>`).

Keychain service: `tuck`. Tokens MUST NOT be written to any Tuck file, and MUST
NOT appear in output, logs or errors.

### Binding

- A credential is bound to a server URL, and an alias's credential to that
  alias and URL. Re-pointing alias `A` to another URL does not carry its token
  along.
- Project files (`tuck.toml`) cannot set `tokenEnv` or `insecure`. A project
  can declare where a host is, never which credential it gets.
- A host-specific environment variable (item 4) is never used for any other
  server, including GitHub Enterprise.

### Transmission

| Type | Header |
|---|---|
| github | `Authorization: Bearer <token>` |
| gitlab | `PRIVATE-TOKEN: <token>` |
| gitea | `Authorization: token <token>` |

- A token is attached only to requests whose host is the server's own API or
  web host. GitHub.com's API is `api.github.com`; Enterprise uses
  `<url>/api/v3`.
- On every redirect that changes `host:port`, credentials are removed.
  Redirects from `https` to `http` are refused, and redirects are capped at 10.
- Tokens are never embedded in URLs. On GitHub, private release assets are
  downloaded through the API's asset endpoint, with the token in a header.

### Verification

`tuck auth login` checks a new token with the host before saving it. It
reports the account, warns about scopes beyond read access, and warns about
expiry within 14 days. `--no-verify` saves without checking, for offline use.
`tuck auth status --check` re-verifies saved tokens.

## 5. Security considerations

- **Credential theft by configuration:** only the user's own configuration can
  choose a credential source (`tokenEnv`) or allow plaintext (`insecure`).
  Shared, committed files cannot.
- **Confused deputy via aliases:** conflicting alias definitions are errors,
  and installs record server URLs rather than trusting alias names later.
- **Detection leaks:** type detection is anonymous, so probing an unknown URL
  never discloses a token.
- **Plaintext:** `insecure` hosts are reported by `tuck doctor` on every run.
