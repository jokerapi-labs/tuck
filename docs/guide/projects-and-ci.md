# Projects and CI

A project pins the tools a repository needs, so every teammate and every CI
run gets the same versions, verified the same way.

- `tuck.toml` is what you want. You write it.
- `tuck.lock` is what that resolved to: exact tags, commits and per-platform
  checksums. Tuck writes it, and you commit both files.

## Start a project

```sh
cd my-repo
tuck add BurntSushi/ripgrep           # creates tuck.toml and tuck.lock
tuck add sharkdp/bat@0.24.0           # an exact version
tuck add gl:gitlab-org/cli
git add tuck.toml tuck.lock
```

A teammate who clones the repository runs:

```sh
tuck sync
```

`tuck sync` installs exactly what `tuck.lock` records. Each artifact is checked
against the locked checksum, and each tag against the locked commit, so a tag
that was moved or an asset that was replaced is refused, not installed.

## tuck.toml

```toml
# Host for bare owner/repo in this project (default: gh).
defaultHost = "corp"

# Platforms to lock (default: darwin-arm64, darwin-x64, linux-x64,
# linux-arm64, windows-x64).
platforms = ["darwin-arm64", "linux-x64"]

# Hosts this project uses beyond the builtins (gh, gl, codeberg, gitea).
[hosts.corp]
type = "gitlab"
url = "https://gitlab.corp.example"

[tools]
"BurntSushi/ripgrep" = "latest"    # bare owner/repo: resolved against defaultHost
"gh:sharkdp/bat" = "0.24.0"        # an exact version or tag
"corp:platform/deploy-tool" = "latest"
```

Versions are `latest` or an exact tag. Commit refs are not allowed in a
project, because a lockfile has to record a release.

### Project hosts are portable

A project never depends on your personal configuration:

- Bare `owner/repo` uses the project's `defaultHost`. Your `tuck host default`,
  `TUCK_DEFAULT_HOST` and `--host` do not apply inside a project.
- Hosts the project uses are declared in `[hosts]`. When you `tuck add` from
  one of your personal aliases or a one-off `--host`, Tuck writes the matching
  `[hosts]` entry for you.
- `tuck.lock` records each tool's server URL, so a teammate's sync does not
  even need the alias.
- A project can only declare *where* a host is (`type`, `url`). It cannot set
  `insecure` or choose which token is used. If a project alias names a
  different server than your own alias of the same name, Tuck stops and says
  so, rather than sending your token somewhere unexpected.

Teammates still need their own token for private repositories:
`tuck auth login corp`, or `TUCK_TOKEN_GITLAB_CORP_EXAMPLE` in CI.

## Changing versions

```sh
tuck add sharkdp/bat@0.25.0           # or edit tuck.toml
tuck lock                             # re-resolve everything that changed
tuck lock ripgrep                     # or just one tool (picks up a new "latest")
tuck sync
```

When `tuck.toml` and `tuck.lock` disagree, a plain `tuck sync` re-locks the
tools that changed and tells you. In CI, use `--frozen`.

## CI

### GitHub Actions

```yaml
- uses: actions/checkout@v4
- uses: jokerapi-labs/tuck@v0.1.0   # a release tag; a commit SHA is safer still
  # with:
  #   version: 0.1.0             # default: latest
  #   working-directory: .
```

The action installs Tuck (checksum-verified), puts its directories on PATH, and
runs `tuck sync --frozen --yes`. The job's `GITHUB_TOKEN` is passed as
`GH_TOKEN`, which raises GitHub's rate limit and reaches private repositories
the job can read. For a private repository on another host, set its token on
the step:

```yaml
- uses: jokerapi-labs/tuck@v0.1.0
  env:
    TUCK_TOKEN_GITLAB_CORP_EXAMPLE: ${{ secrets.CORP_GITLAB_TOKEN }}
```

### Any other CI

```sh
curl -fsSL https://tuck.jokerapi.com/install.sh | TUCK_BIN_DIR="$HOME/.local/bin" sh
export PATH="$HOME/.local/bin:$HOME/.tuck/bin:$PATH"
tuck sync --frozen --yes
```

`--frozen` fails if `tuck.lock` is missing or out of date, never re-resolves,
and never modifies `tuck.lock`, so a CI run cannot silently install something
nobody reviewed. `--yes` skips prompts. Add `--json` for machine-readable
output.

## Auditing

```sh
tuck audit            # installed tools: tampering, identity changes, advisories
```

`tuck audit` exits with code 3 when it finds a critical or high problem, so you
can run it as a CI step.
