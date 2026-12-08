# RFC-002: Resolution and trust

- **Status:** Draft (implemented in `internal/engine`, `internal/assets`, `internal/verify`)
- **Date:** 2026-10-18
- **Depends on:** RFC-001 (package spec), RFC-004 (hosts)

## Summary

This RFC defines how Tuck turns a package spec into one verified artifact. The
spec resolves to a host and repository, then to a release, an asset for the
current platform, and an expected checksum. It also defines the trust tier
recorded for each install. Clients implementing the Tuck standard MUST
produce the same release and asset for the same inputs, and MUST NOT install
an artifact that fails verification.

## 1. Resolution pipeline

1. **Host.** The spec's prefix or URL selects a host (RFC-004). A bare
   `owner/repo` uses the default host.
2. **Release.**
   - No ref, or `latest`: the host's latest release, which MUST NOT be a draft
     or a pre-release. If the host reports none, the newest non-pre-release in
     the release list. If only pre-releases exist, resolution fails and names
     one to request explicitly.
   - A tag: the release with that tag. `v1.2.3` and `1.2.3` are equivalent,
     with the exact spelling tried first.
   - A commit ref (`#abc1234`): rejected for installs, which require a release.
3. **Commit.** The tag is resolved to its commit through the host's API, or
   the release's own target commit if the API cannot resolve it. The commit
   is recorded in state and in lockfiles.
4. **Manifest.** `tuck.json` is read from that commit (RFC-003). An invalid
   manifest stops resolution. Clients MUST NOT fall back to heuristics when a
   manifest is present but invalid.
5. **Asset.** The manifest's `assets` entry for the platform if there is one,
   otherwise the heuristic of §2. `--asset <glob>` overrides both.
6. **Checksum.** See §3.
7. **Identity.** The host's immutable repository ID is recorded. An upgrade
   that sees a different ID MUST stop unless the user forces it.

Upgrades (`tuck up`) MUST NOT install a version that compares lower than the
installed one.

## 2. Asset selection (no manifest)

Each asset name is classified into OS, architecture, libc, archive format and
role. Then:

1. **Excluded:** checksums, signatures, certificates, SBOMs, attestations,
   patches (`.sha256`, `.b3`, `.sig`, `.pem`, `.sbom.json`, `.bsdiff`,
   `SHA256SUMS`, ...); OS packages (`.deb`, `.rpm`, `.msi`, `.dmg`, `.pkg`,
   `.AppImage`, ...); and any name ending in an unrecognized file extension.
2. **OS:** assets that name the target OS. Assets that name no OS are
   considered only if no asset names any OS. Android builds are not Linux
   builds.
3. **Architecture fit**, in order: exact match; macOS `universal`; on Apple
   Silicon, an `amd64` macOS build (flagged as running under Rosetta 2); no
   architecture named. Assets for other architectures are excluded. On Linux
   and Windows, when some assets for the OS name an architecture, an asset
   that names none is taken to be the x86-64 build and is not used for other
   architectures (`volta-linux` next to `volta-linux-arm`). Unnamed macOS
   builds keep the fallback, because they are often universal.
4. **Tie-breakers** (never outweighing architecture fit):
   - an archive over a bare binary;
   - the platform's native format (`.zip` on Windows, `.tar.gz` elsewhere);
   - an asset that names its OS;
   - on Linux, a static build (Rust's `*-linux-musl`, or `static`) over
     glibc, and glibc over a dynamically linked musl build;
   - on Windows, `msvc` over `gnu`;
   - modern spellings over legacy ones (`macos` over `osx`, `windows-amd64`
     over `win64`);
   - names with no tokens beyond the tool name, version and platform (for a
     repository `kubectx`, `kubectx_…` over `kubens_…`).
5. If two or more assets still tie, selection fails with the list of
   candidates. Clients MUST NOT pick one arbitrarily. The one exception is
   assets whose names say the same thing about the build: the same words
   once each platform token is reduced to its meaning (`aarch64` = `arm64`,
   `Linux-64bit` = `linux-amd64`), ignoring a dotted version (`2.3.1`) and
   single-file compression (`.xz`, `.gz`, `.bz2`) or `.exe`. These claim the
   same platform and are still checksum-verified, so the smallest download is
   chosen (`.xz`, `.gz`, `.bz2`, then uncompressed), then the first name in
   byte order. A lone token is not ignored: `amd64-v3` is a different build
   from `amd64` (it needs a newer CPU).

The conformance corpus is `internal/assets/testdata`: the asset lists of more
than a hundred real releases with reviewed picks for five platforms.

## 3. Checksums

The expected checksum comes from the first source that applies:

1. the manifest's `checksums` file (tier **T2**). If the manifest names a file
   the release lacks, the install fails;
2. a per-asset file `<asset>.sha256` / `.sha256sum` / `.sha512` / `.sha512sum`
   (tier **T1**);
3. a release-wide checksums file matching
   `(checksums?|sha256sums?|sha512sums?|sha256|sha512)` as a name component,
   preferring SHA-256 (tier **T1**);
4. a digest the host reports for the asset (tier **T1**).

When both a checksums file and a host digest of the same algorithm exist, they
MUST agree, or the install fails. Checksums files use `sha256sum` format
(`<hex> [*]<name>`). Accepted algorithms are SHA-256 and SHA-512.

With no source, the install fails unless the user explicitly allows an
unverified install (tier **T0**).

The artifact MUST be verified before it is unpacked or executed.

## 4. Trust tiers

| Tier | Meaning |
|---|---|
| T0 | no integrity source beyond TLS |
| T1 | a checksum published in the same release, or reported by the host |
| T2 | a checksum file declared by the publisher's manifest |
| T3 | a verified build provenance attestation (reserved; see §6) |

The tier is shown before installing, stored in state and lockfiles, and
reported by `tuck audit`.

## 5. Lockfiles

A lockfile entry (RFC-003) pins host, path, tag, commit and per-platform
checksum. `tuck sync` MUST refuse when:

- the spec no longer resolves to the locked host;
- the tag now resolves to a different commit;
- the artifact's checksum differs from the locked one.

## 6. Provenance (reserved)

When a manifest declares `provenance`, clients that cannot verify it MUST say
so before installing, and MUST NOT report a tier above T2. Verification
(GitHub artifact attestations, Sigstore bundles) will be specified in a later
revision. The policy will require the expected repository and a trusted
issuer, and an invalid attestation will be a hard failure.
