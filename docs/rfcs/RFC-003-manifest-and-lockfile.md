# RFC-003: Manifest (tuck.json), project file (tuck.toml) and lockfile (tuck.lock)

- **Status:** Draft (implemented in `internal/manifest`, `internal/project`; JSON Schema in `schema/v1.json`)
- **Date:** 2026-10-18
- **Depends on:** RFC-001, RFC-002, RFC-004

## Summary

Three files make up the standard:

| File | Written by | Lives in | Purpose |
|---|---|---|---|
| `tuck.json` | a tool's publisher | the tool's repository root | how to find and verify the tool's artifacts |
| `tuck.toml` | a project's developers | a project's repository | which tools the project needs |
| `tuck.lock` | Tuck | next to `tuck.toml` | exactly what those resolved to |

All three are data. None can contain scripts or hooks, and clients MUST NOT
execute anything they contain.

## 1. tuck.json (manifest v1)

Read from the commit the release tag resolves to, at the repository root, at
most 256 KiB. JSON, validated against `schema/v1.json`. Unknown fields are
errors.

| Field | Type | Rules |
|---|---|---|
| `manifestVersion` | integer | required; `1` |
| `$schema` | string | optional; `https://tuck.jokerapi.com/schema/v1.json` |
| `name` | string | `^[a-z0-9][a-z0-9._-]*$` |
| `description`, `license`, `homepage` | string | informational |
| `tags` | string[] | informational |
| `bin` | string[] | paths inside the unpacked artifact; relative, no `.`, `..` or empty segments |
| `assets` | object | platform key → asset name template |
| `checksums` | string | checksums file name template |
| `provenance` | object | `{"type": "github-attestation" \| "sigstore"}` (RFC-002 §6) |
| `minTuck` | string | a version; older clients MUST refuse to install |
| `postInstallMessage` | string | shown after install, after sanitizing; never executed |

**Platform keys:** `<os>-<arch>`, where `os` is one of `darwin`, `linux`,
`windows` and `arch` is one of `x64` (alias `amd64`), `arm64` (alias
`aarch64`), `x86` (alias `386`).

**Templates** are file names, not paths. They may contain `{version}` (the tag
with one leading `v` removed) and `{tag}` (the tag as is). Any other `{...}`
is an error.

A manifest MUST NOT contain per-release checksums: it is committed before the
artifacts are built. Checksums come from the release (RFC-002 §3).

A present but invalid manifest is a hard error. Clients MUST NOT fall back to
heuristics.

## 2. tuck.toml (project file)

Found by walking up from the current directory. A `tuck.toml` that exists but
cannot be read is an error. Clients MUST NOT skip it to use one in a parent
directory.

```toml
defaultHost = "corp"                          # optional; default "gh"
platforms = ["darwin-arm64", "linux-x64"]     # optional; see below

[hosts.corp]                                  # optional; project host aliases
type = "gitlab"                               # github | gitlab | gitea
url = "https://gitlab.corp.example"           # https only

[tools]                                       # required; at least one
"BurntSushi/ripgrep" = "latest"
"gh:sharkdp/bat" = "0.24.0"
"corp:platform/deploy-tool" = "latest"
```

- `[tools]` keys are package specs (RFC-001) without a ref. Values are
  `"latest"` or an exact tag. Commit refs are not allowed.
- `platforms` defaults to `darwin-arm64`, `darwin-x64`, `linux-x64`,
  `linux-arm64`, `windows-x64`. The release is resolved once; then each
  platform is locked if the release has an asset for it. A platform with no
  asset, or with several equally good ones, is skipped with a warning (and
  `tuck sync` there fails for that tool). Any other problem, such as a missing
  or contradicting checksum, fails the whole lock. A tool with no lockable
  platform fails too.
- `[hosts]` entries MAY set only `type` and `url`. Credentials, token
  variables and `insecure` are user-only settings (RFC-004 §4).
- Resolution inside a project uses only builtins, `[hosts]` and the user's
  aliases that do not conflict, with `defaultHost` as the default. The user's
  default host and command-line host overrides MUST NOT apply.

## 3. tuck.lock (lockfile v1)

JSON, written atomically, keys sorted, two-space indented. Commit it.

```json
{
  "lockVersion": 1,
  "tools": {
    "github.com/burntsushi/ripgrep": {
      "spec": "BurntSushi/ripgrep",
      "ref": "latest",
      "host": "https://github.com",
      "type": "github",
      "path": "BurntSushi/ripgrep",
      "tag": "15.2.0",
      "commit": "4a7b1a2e3c0d5f6a7b8c9d0e1f2a3b4c5d6e7f80",
      "repoId": "50184301",
      "bins": ["rg"],
      "platforms": {
        "darwin-arm64": {
          "asset": "ripgrep-15.2.0-aarch64-apple-darwin.tar.gz",
          "url": "https://github.com/BurntSushi/ripgrep/releases/download/15.2.0/ripgrep-15.2.0-aarch64-apple-darwin.tar.gz",
          "checksum": "sha256:9f2c…",
          "trust": 1,
          "size": 2012345
        }
      }
    }
  }
}
```

| Field | Meaning |
|---|---|
| key | the tool's identity: host name and path, the path lowercased on GitHub |
| `spec`, `ref` | as written in `tuck.toml` |
| `host`, `type`, `path` | the server the spec resolved to. Sync uses these, not aliases, so a lock works without the alias |
| `tag`, `commit` | the release and the commit its tag pointed to |
| `repoId` | the host's immutable repository ID, when it has one |
| `bins` | executables exposed |
| `platforms.<key>` | per platform: `asset` name, download `url`, `checksum` (`<algo>:<hex>`), `trust` tier, `size` |

Readers MUST reject an unknown `lockVersion`.

### Sync rules

`tuck sync` installs each locked tool for the current platform and MUST
refuse, with no partial install, when:

- the tool's spec no longer resolves, in the project, to the locked `host`
  and `path`;
- the locked tag now resolves to a different commit;
- the downloaded artifact's checksum differs from the locked one.

With `--frozen`, `tuck.toml` and `tuck.lock` MUST agree (same tools, refs and
hosts) or sync fails. Versions are never re-resolved and the lockfile is
never modified.

## 4. Versioning

Each file carries its own version (`manifestVersion`, `lockVersion`). New
optional fields MAY be added within a version. Readers that validate strictly
(the manifest) will reject them, so publishers who use them SHOULD set
`minTuck`. Breaking changes require a new version number, and clients MUST
reject versions they do not know.
