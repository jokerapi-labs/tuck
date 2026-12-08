# Publishing tools for Tuck

Most tools already install with Tuck without any work from you: if your
releases contain per-platform archives and a checksums file, Tuck finds the
right asset and verifies it. This guide covers what makes that reliable, and
the optional `tuck.json` manifest for anything Tuck cannot guess.

## What works out of the box

Tuck reads your release's asset names. These conventions are recognized:

| Part | Recognized spellings |
|---|---|
| OS | `linux`, `darwin` / `macos` / `osx` / `mac` / `apple-darwin`, `windows` / `win` / `pc-windows` |
| Architecture | `amd64` / `x86_64` / `x64` / `64bit`, `arm64` / `aarch64`, `386` / `i686` / `x86`, `universal` / `all` (macOS) |
| Format | `.tar.gz` `.tgz` `.tar.xz` `.txz` `.tar.bz2` `.zip`, a single `.gz`/`.xz`/`.bz2` binary, or a bare binary (`.exe` on Windows) |
| Linux libc | Rust's `-unknown-linux-musl` (static, preferred), `-gnu`, `static` |

Both the defaults of [GoReleaser](https://goreleaser.com) and of
[cargo-dist](https://opensource.axo.dev/cargo-dist/) work unchanged, as do
the hand-rolled layouts of most popular tools. Tuck's test suite checks its
choices against the real releases of more than a hundred of them.

When several assets fit, Tuck prefers, in order:

1. the exact architecture, then a macOS universal build, then an Intel macOS
   build on Apple Silicon (it runs under Rosetta, and Tuck says so);
2. an archive over a bare binary, and the platform's usual format (`.zip` on
   Windows, `.tar.gz` elsewhere);
3. a static Linux build;
4. assets named only after your tool: for a repository named `kubectx`,
   `kubectx_…_linux_x86_64.tar.gz` wins over `kubens_…`.

Ignored: checksums and signatures, SBOMs, `.deb`/`.rpm`/`.msi`/`.dmg`/
`.AppImage` packages, source archives, installers and patches.

### Publish a checksums file

Without a checksum, Tuck refuses to install unless the user passes
`--allow-unverified`. Publish one of the following:

- a checksums file listing every asset, in `sha256sum` format:
  `<hex>  <file name>` (GoReleaser's `checksums.txt` and cargo-dist's
  `SHA256SUMS` both qualify);
- or one `<asset>.sha256` file per asset.

SHA-256 and SHA-512 are accepted. GitHub also reports a digest for every asset
it hosts, and Tuck cross-checks it against your checksums file. If the two
disagree, Tuck refuses to install, because one of them was changed after
publishing.

### Inside the archive

Put the executable at the top level, or in a single top-level directory, or in
`bin/`. Name it after the repository (or, if there is only one executable,
anything). Executables keep their mode from tar archives. From zip archives
Tuck recognizes ELF and Mach-O executables. On Windows, executables end in
`.exe`. Shared libraries (`.so`, `.dylib`, `.dll`) are never treated as
commands, even when they are marked executable.

The command keeps the executable's name, minus any version or platform:
`jq-linux-amd64`, `direnv.darwin-arm64` and `shfmt_v3.15.0_darwin_arm64`
install as `jq`, `direnv` and `shfmt`. If the archive also holds helper
scripts, the one executable named for your tool and a platform
(`yq_darwin_arm64`) is chosen. To pick executables yourself, list them in
`bin` in `tuck.json`.

## The manifest: tuck.json

Add a `tuck.json` at the root of your repository when Tuck's guess is not
enough: unusual asset names, several executables, or a checksums file with an
unusual name. Tuck reads it from the commit the release tag points to.

```sh
tuck init        # writes a starter tuck.json with GoReleaser-style names to edit
tuck validate    # checks it; run it in CI
```

```json
{
  "$schema": "https://tuck.jokerapi.com/schema/v1.json",
  "manifestVersion": 1,
  "name": "mytool",
  "description": "What it does, in one line",
  "license": "MIT",
  "bin": ["mytool", "bin/mytool-helper"],
  "assets": {
    "darwin-arm64": "mytool_{version}_darwin_arm64.tar.gz",
    "darwin-x64":   "mytool_{version}_darwin_amd64.tar.gz",
    "linux-x64":    "mytool_{version}_linux_amd64.tar.gz",
    "linux-arm64":  "mytool_{version}_linux_arm64.tar.gz",
    "windows-x64":  "mytool_{version}_windows_amd64.zip"
  },
  "checksums": "mytool_{version}_checksums.txt",
  "minTuck": "0.1.0",
  "postInstallMessage": "Run `mytool init` to get started."
}
```

| Field | Meaning |
|---|---|
| `manifestVersion` | always `1` |
| `name` | the tool's name: lowercase letters, digits, `.`, `_`, `-` |
| `bin` | executables to expose, as paths inside the archive |
| `assets` | the exact asset per platform. Keys: `darwin-arm64`, `darwin-x64`, `linux-x64`, `linux-arm64`, `linux-x86`, `windows-x64`, `windows-arm64`, `windows-x86` |
| `checksums` | the checksums file's name |
| `minTuck` | the oldest Tuck that can install this correctly |
| `postInstallMessage` | shown after install; never executed |
| `description`, `license`, `homepage`, `tags` | shown by `tuck peek` |
| `provenance` | `{"type": "github-attestation"}` declares that releases carry build attestations (see below) |

Templates may use `{version}` (the tag without a leading `v`) and `{tag}`. A
manifest has no per-release hashes: it is committed before the release is
built. It also cannot run scripts, and there are no install hooks.

Installs that follow a manifest are trust tier T2. A manifest that exists but
is invalid stops the install, rather than falling back to guessing. Unknown
fields are errors, so typos are caught.

## Build provenance

If you build releases in GitHub Actions, attest them:

```yaml
permissions: { id-token: write, attestations: write, contents: write }
# ... after building:
- uses: actions/attest-build-provenance@v4
  with: { subject-checksums: dist/checksums.txt }
```

Declare it in `tuck.json` with `"provenance": {"type": "github-attestation"}`.
Until Tuck verifies attestations itself (planned), it tells users
that provenance is declared and how to check it with `gh attestation verify`.

## Checklist

- [ ] one archive per platform, with OS and architecture in the name
- [ ] a checksums file (or `.sha256` per asset) in every release
- [ ] immutable tags: never move or re-push a released tag (Tuck's lockfiles
      record the commit and will refuse a moved tag)
- [ ] `tuck peek <owner>/<repo>` shows the asset you expect; a `tuck lock` in a
      scratch project checks all five default platforms at once
- [ ] optional: `tuck.json`, validated in CI with `tuck validate`
- [ ] optional: build provenance attestations
