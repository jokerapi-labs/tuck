# Tuck

> Your tools. Tucked in.

Tuck installs developer tools straight from Git release assets, from GitHub,
GitLab, Gitea/Forgejo or your own server, and verifies them before they touch
your `PATH`. There's no registry, no publishing step and no install scripts.

**Status: pre-release.** Works end to end on macOS, Linux and Windows. It
installs from GitHub (including Enterprise), GitLab (including self-managed),
Gitea and Forgejo. The first public release is pending. See [Status](#status).

```sh
curl -fsSL https://tuck.jokerapi.com/install.sh | sh     # Windows: irm https://tuck.jokerapi.com/install.ps1 | iex
tuck setup                     # put Tuck on your PATH (asks first)

tuck search ripgrep            # find a tool
tuck in BurntSushi/ripgrep     # install the latest release, verified
tuck up                        # upgrade everything (never downgrades, skips pins)
tuck rollback ripgrep          # back to the previous version
tuck audit                     # tampering, repository changes, security advisories
```

## Why Tuck

- **Zero-manifest.** Point it at `owner/repo`. Tuck picks the right asset for
  your OS, architecture and libc by name. That choice is tested against the
  real releases of 100+ popular tools.
- **Verified by default.** An install needs a checksum from the publisher (a
  checksums file or the host's asset digest), or an explicit
  `--allow-unverified`. When two sources exist, they must agree. Every install
  shows its trust tier.
- **Any host, any number of them.** Add your company's GitLab or GitHub
  Enterprise once (`tuck host add work https://git.corp.example`), make it your
  default if you like, or use a server once with `--host <url>`.
- **Private repositories.** `tuck auth login <host>` stores a personal access
  token in your OS keychain. It is only ever sent to that host, never printed,
  and checked for over-broad scopes and expiry when you add it.
- **Reproducible.** `tuck.toml` plus `tuck.lock` pin versions, per-platform
  checksums and commits. `tuck sync --frozen` fails on any drift, including a
  tag that was moved or an asset that was replaced.
- **Safe and reversible.** Hostile archives are rejected, installs are staged
  and atomic, previous versions are kept, and `tuck audit` detects
  executables that changed after install.

## Documentation

| | |
|---|---|
| [Getting started](docs/guide/getting-started.md) | install, first tool, everyday commands |
| [Hosts and credentials](docs/guide/hosts-and-auth.md) | private repos and PATs, GitHub Enterprise, self-hosted GitLab, default host, several accounts |
| [Projects and CI](docs/guide/projects-and-ci.md) | `tuck.toml`, `tuck.lock`, `tuck sync`, the GitHub Action |
| [Publishing](docs/guide/publishing.md) | make your tool install well; the optional `tuck.json` |
| [Security model](docs/security.md) | what Tuck defends against, and what it does not |
| [CLI reference](docs/reference/cli.md) | every command and flag (generated, always current) |
| [RFCs](docs/rfcs/) | the standard: [spec grammar](docs/rfcs/RFC-001-package-spec.md), [resolution and trust](docs/rfcs/RFC-002-resolution-and-trust.md), [file formats](docs/rfcs/RFC-003-manifest-and-lockfile.md), [hosts and credentials](docs/rfcs/RFC-004-hosts-and-credentials.md) |

## Package specs

| Form | Example |
|---|---|
| Bare (default host) | `sharkdp/bat`, `sharkdp/bat@0.24.0` |
| Builtin host | `gh:sharkdp/bat`, `gl:group/sub/tool`, `codeberg:owner/tool`, `gitea:owner/tool` |
| Your alias | `work:team/tool` (after `tuck host add work https://git.corp.example`) |
| URL | `https://git.corp.example/team/tool@v2.1.0` |

Full grammar: [RFC-001](docs/rfcs/RFC-001-package-spec.md).

## Commands

| | |
|---|---|
| Getting started | `setup`, `search`, `peek` |
| Tools | `in`, `out`, `up`, `list`, `which`, `pin`, `unpin`, `rollback`, `audit` |
| Projects | `add`, `lock`, `sync` |
| Hosts and credentials | `host add\|list\|default\|remove`, `auth login\|status\|logout` |
| Authors | `init`, `validate` |
| Maintenance | `doctor`, `tidy`, `cache clean`, `self-update`, `version`, `completion` |

Every command takes `--json`, `--yes`, `--quiet`, `--verbose` and
`--no-color`. Exit codes: `0` ok, `1` error, `2` usage, `3` security
(checksum mismatch, unsafe archive, moved tag, repository identity change,
unverified, failed audit), `4` auth or rate limit.

## Trust tiers

| Tier | Meaning |
|---|---|
| T0 | Unverified. Blocked unless `--allow-unverified`. |
| T1 | Checksums file from the release, or the host-reported asset digest. |
| T2 | Checksums file declared by the repository's `tuck.json`. |
| T3 | Verified build provenance. *Planned.* |

## Build and test

```sh
go build -o bin/tuck ./cmd/tuck
go vet ./... && go test -race -count=1 ./...
```

Try it without touching your real setup:
`TUCK_HOME=$(mktemp -d) ./bin/tuck in sharkdp/bat`.

## Status

| Area | State |
|---|---|
| Core CLI, lockfile, rollback, audit, setup, keychain auth | Working, tested |
| GitHub, GitLab | Working; tested against fakes and against the real releases of popular tools |
| GitHub Enterprise, self-managed GitLab, Gitea/Forgejo | Working; tested against fakes |
| macOS, Linux, Windows | Working; CI tests all three |
| Manifest schema, `validate`, `init`, examples | Working |
| Provenance verification (T3), signature checks, catalog | Not built yet |

## Roadmap

- **Verified provenance (T3):** check GitHub artifact attestations and Sigstore
  bundles, binding each download to the workflow and commit that built it.
- **Generic Git hosts:** install from any server that serves Git and release
  files, without a host-specific API.
- **Stability:** freeze the CLI, `tuck.json` (manifestVersion 1) and the
  lockfile format for 1.0, after an external security review.

Ideas and bug reports are welcome in
[issues](https://github.com/jokerapi-labs/tuck/issues).

[Contributing](CONTRIBUTING.md) · [Security policy](SECURITY.md) · License: [Apache-2.0](LICENSE)
