# RFC-001: Package spec grammar

- **Status:** Draft (implemented in `internal/spec`, 100+ table-driven cases plus a fuzz target)
- **Date:** 2026-10-16

## Summary

A package spec names a Git repository and an optional version. It must be unambiguous to parse, safe to pass to Git and HTTP clients, and the same on every platform. Tuck has no global package namespace, so the owner is always explicit.

## Grammar

```
spec    := url [ "@" ref ]
         | scp  [ "@" ref ]
         | prefix ":" path [ "@" ref ]
         | owner "/" repo [ "@" ref ]

url     := ("https" | "http" | "ssh" | "git") "://" authority "/" path
scp     := user "@" host ":" path                # git@github.com:owner/repo
prefix  := [a-z][a-z0-9-]+                        # 2+ chars; builtin host or user alias
path    := segment ( "/" segment )*
segment := [A-Za-z0-9_][A-Za-z0-9._-]*            # not "." or ".."; trailing ".git" stripped
ref     := "latest" | "#" hex{7,40} | tag
tag     := [A-Za-z0-9][A-Za-z0-9._+/@-]*          # no "..", "@{", "//", trailing "/", ".", ".lock"
```

## Forms

| Form | Example | Notes |
|---|---|---|
| Bare | `sharkdp/bat@0.24.0` | Exactly `owner/repo`. Resolved against the default host (`gh` unless configured). |
| Prefixed | `gl:group/sub/repo@1.2` | Builtins: `gh`, `gl`, `gitea`, `codeberg`, `bb`. Otherwise a user alias from `tuck host add`. `gh:` paths are exactly 2 segments. |
| URL | `https://git.example.com/team/tool.git@v2` | `https`, `http`, `ssh`, `git`. `http` parses but is rejected by install policy unless the host is explicitly trusted. |
| scp-like | `git@github.com:owner/repo` | Normalized to the same canonical identity as the ssh URL form. |

## Rules

1. **Detection order:** contains `://` → URL; matches `user@host:path` → scp-like; contains `:` → prefixed; otherwise bare.
2. **Ref separator** is the **first** `@` after the path start (after the authority for URLs, so `git@host` userinfo is never a ref). Repository paths cannot contain `@`, but tags can (`pkg@1.2.0` in monorepos), so everything after the first `@` is the ref.
3. **Refs:** `latest` is resolved at install time and never stored as a version. `#abc1234` pins a commit (lowercased on parse). Anything else is a tag/version string; whether it is semver is decided by the resolver, not the parser.
4. **Reserved prefixes:** builtins and URL-scheme names (`http`, `https`, `ssh`, `git`, `file`, `ftp`) cannot be aliases. A single-letter prefix is rejected so Windows drive letters (`c:/…`) are never read as hosts.
5. **Security:**
   - No whitespace or control characters anywhere.
   - Path segments may not be `.`/`..` or start with `-` (prevents traversal and Git option injection).
   - URLs may not embed credentials (password or token userinfo) or contain a query or fragment. Only `ssh://user@host` userinfo is allowed.
   - Schemes such as `file` are rejected.
6. **Normalization:** `.git` suffix stripped, trailing slash removed, scheme lowercased, commit lowercased. `String()` output is a fixed point of `Parse` (fuzz-checked).
7. **Case:** the parser preserves case. Providers decide case-sensitivity (GitHub is case-insensitive; GitLab paths are case-sensitive for lookup) when building the canonical identity.

## Out of scope for the parser

Alias lookup, host type, default-host choice, ref resolution, and provider-specific path rules (e.g. GitLab subgroup limits) are the resolver's job.

## Open items

- Whether to accept `owner/repo#subdir` for monorepo subpackages (deferred; no use case before v0.3).
- Version ranges (`@^1.2`) belong to the lockfile RFC, not this one.
