# Tuck

> Your tools. Tucked in.

Tuck installs developer tools straight from Git release assets, from any supported Git host, and verifies them before they touch your `PATH`. No registry, no publishing step, no install scripts.

**Status: pre-alpha.** The CLI works end to end on macOS and Linux against GitHub and GitLab (including self-hosted). Windows, attestation verification and a catalog are not built yet. See [Status](#status).

```sh
tuck in sharkdp/bat            # install the latest release
tuck in gl:group/sub/tool@1.4  # GitLab, pinned version
tuck peek BurntSushi/ripgrep   # show what would be installed, install nothing
tuck up                        # upgrade everything (never downgrades, skips pins)
tuck rollback sharkdp/bat      # go back to the previous version
```

## Why Tuck

- **Zero-manifest.** Point it at `owner/repo`. Tuck picks the right asset for your OS, architecture and libc by name.
- **Verified by default.** An install needs a checksum from the publisher (a checksums file or the host's asset digest), or an explicit `--allow-unverified`. Every install shows its trust tier.
- **Safe extraction.** Path traversal, escaping links, special files and oversized archives are rejected.
- **Atomic and reversible.** Installs are staged then committed. Previous versions are kept so rollback is instant.
- **Reproducible.** `tuck.toml` plus `tuck.lock` pin versions, per-platform checksums and the commit; `tuck sync --frozen` fails on any drift, including a tag that was moved.
- **Any host.** GitHub and GitLab today. Add self-hosted instances with `tuck host add`.
- **Careful with credentials.** Tokens come from `TUCK_TOKEN_<HOST>`, `GH_TOKEN`/`GITHUB_TOKEN`, `GITLAB_TOKEN` or the OS keychain. They are only sent to their own host and are redacted from all output.

## Package specs

| Form | Example |
|---|---|
| Bare (default host) | `sharkdp/bat`, `sharkdp/bat@0.24.0` |
| Prefixed | `gh:sharkdp/bat`, `gl:group/sub/tool@latest` |
| Host alias | `work:team/tool` (after `tuck host add work https://git.example.com`) |
| URL | `https://git.example.com/team/tool@v2.1.0` |
| Commit | `owner/repo@#abc1234` (parsed, but installing from a bare commit is not supported: releases only) |

Full grammar: [RFC-001](docs/rfcs/RFC-001-package-spec.md).

## Commands

| Command | Aliases | Purpose |
|---|---|---|
| `in <spec>` | `install` | Install (`--asset`, `--bin`, `--pin`, `--dry-run`, `--allow-unverified`, `--force`) |
| `out <name>` | `uninstall` | Remove |
| `up [name]` | `upgrade` | Upgrade; `--check` only reports |
| `peek <spec>` | `info` | Show the install plan |
| `list` | `ls` | Installed tools |
| `pin` / `unpin` / `rollback` | | Control versions |
| `add` / `lock` / `sync` | | Project file `tuck.toml` and `tuck.lock` (`sync --frozen` for CI) |
| `host`, `auth` | | Configure Git hosts and credentials |
| `validate` / `init` | | Author a `tuck.json` manifest |
| `tidy`, `cache clean`, `doctor`, `self-update`, `version` | | Maintenance |

Global flags: `--json`, `--yes`, `--quiet`, `--verbose`, `--no-color`.

Exit codes: `0` ok, `1` error, `2` usage, `3` security (checksum mismatch, unsafe archive, moved tag, repository identity change, unverified), `4` auth or rate limit.

## Trust tiers

| Tier | Meaning |
|---|---|
| T0 | Unverified. Blocked unless `--allow-unverified`. |
| T1 | Checksums file from the publisher, or the host-reported asset digest. |
| T2 | Checksums declared by the repository's `tuck.json`. |
| T3 | Attested provenance. *Planned.* |

## For authors

A `tuck.json` is optional. It describes asset name templates and where checksums live, never per-release hashes, never scripts. Schema: [`schema/v1.json`](schema/v1.json). Examples for Go, Rust, Node and shell tools: [`examples/`](examples/).

## Build and test

```sh
go build -o bin/tuck ./cmd/tuck
go vet ./... && go test -race -count=1 ./...
```

Try it without touching your real setup: `TUCK_HOME=$(mktemp -d) ./bin/tuck in sharkdp/bat`.

Anonymous GitHub use is limited by the REST API quota. Tuck avoids it where it can (Git protocol for tag lookups, raw host for manifests, zero API calls for `sync` from a lockfile), but set `GH_TOKEN` for heavy use.

## Status

| Area | State |
|---|---|
| Core CLI, GitHub, GitLab, lockfile, rollback, keychain auth | Working |
| Manifest schema, `validate`, `init`, examples | Working |
| CI and release config | Written, unexercised until the first tag |
| Windows, attestation (T3), `audit`, Gitea/Forgejo, catalog | Not built |

Detailed progress and roadmap: [docs/plan.md](docs/plan.md).

## Project docs

[Plan](docs/plan.md) · [RFCs](docs/rfcs/) · [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md)

License: [Apache-2.0](LICENSE)
