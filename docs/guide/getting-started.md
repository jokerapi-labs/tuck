# Getting started

Tuck installs command-line tools straight from the releases of Git
repositories, on GitHub, GitLab, Gitea/Forgejo or your own server. Every
download is checked against the checksum its publisher released, before
anything is installed.

## Install Tuck

macOS and Linux:

```sh
curl -fsSL https://tuck.jokerapi.com/install.sh | sh
```

Windows (PowerShell):

```powershell
irm https://tuck.jokerapi.com/install.ps1 | iex
```

Both installers verify the release checksum and change nothing else. Prefer to
read a script before running it? Download it, read it, then run it. Every
release also carries build provenance you can check with
`gh attestation verify <file> --repo jokerapi-labs/tuck`.

Then run:

```sh
tuck setup
```

`tuck setup` creates Tuck's directories and offers to put `~/.tuck/bin` on your
PATH. It asks first, adds one clearly marked block to your shell profile (on
Windows, your user PATH), and does nothing the second time. It also tells you
about credentials and shell completions.

## Install a tool

```sh
tuck search ripgrep              # find the repository
tuck in BurntSushi/ripgrep       # install the latest release
rg --version
```

Before installing, Tuck shows the plan: the release, the asset it picked for
your platform, and how the download is verified (its *trust tier*):

| Tier | Meaning |
|---|---|
| T2 | checksum file named by the publisher's `tuck.json` manifest |
| T1 | checksum file found in the release, or a digest reported by the host |
| T0 | nothing to check against; refused unless you pass `--allow-unverified` |

If Tuck picks the wrong asset, choose it yourself with
`--asset '<glob>'`, e.g. `tuck in cli/cli --asset '*linux_amd64.tar.gz'`.

If an archive holds several commands, Tuck links the one named after the
repository. Use `--bin` to choose others: `tuck in sxyazi/yazi --bin yazi --bin ya`.
Upgrades keep your choice.

## Everyday commands

```sh
tuck list                        # what is installed
tuck up                          # upgrade everything (asks first)
tuck up --check                  # only show what would change
tuck in sharkdp/bat@0.24.0       # an exact version
tuck pin bat                     # keep it at this version
tuck rollback bat                # back to the previous version (and pin it)
tuck which bat                   # which package provides a command
tuck out bat                     # uninstall
tuck audit                       # check for tampering and security advisories
tuck doctor                      # diagnose problems
```

Every command takes `--json` for scripts and `--yes` for non-interactive use.
`tuck <command> --help` explains each one; the full list is in the
[CLI reference](../reference/cli.md).

## Where things go

| Path | What |
|---|---|
| `~/.tuck/bin` | links to installed executables (put this on PATH) |
| `~/.tuck/store` | installed versions, one directory each |
| `~/.tuck/cache` | downloads (safe to delete; `tuck tidy` does) |
| `~/.tuck/state.json` | what is installed |
| `~/.tuck/config.json` | your host aliases and default host |

Set `TUCK_HOME` to keep everything somewhere else. Tokens are never written to
these files; they live in your OS keychain (see
[Hosts and credentials](hosts-and-auth.md)).

## Next

- Private repositories, GitHub Enterprise, self-hosted GitLab:
  [Hosts and credentials](hosts-and-auth.md)
- Pin a team's tools in a repository and in CI:
  [Projects and CI](projects-and-ci.md)
- Make your own tool install well with Tuck: [Publishing](publishing.md)
