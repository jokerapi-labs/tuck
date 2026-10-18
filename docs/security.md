# Security model

This page explains what Tuck protects you from, how, and where its protection
ends. To report a vulnerability, see [SECURITY.md](../SECURITY.md).

## What you are trusting

Installing a tool means running code its publisher wrote. Tuck cannot make a
malicious publisher safe. What it guarantees is that you get **exactly what the
publisher released**, from the repository you named, and that changes to any
of that are detected instead of installed.

## Threats and defenses

| Threat | Defense |
|---|---|
| Download tampered in transit | HTTPS only (plain HTTP only for hosts you explicitly mark `--insecure`), and every artifact is checked against a checksum before it is unpacked. |
| Release asset replaced after publishing | the checksums file and the host-reported digest are cross-checked, and a mismatch stops the install. Lockfiles pin the checksum, so `tuck sync` refuses a replaced asset. |
| Tag moved to different code | lockfiles record the tag's commit, and `tuck sync` refuses when the tag now points elsewhere. |
| Repository transferred, or deleted and recreated under the same name | Tuck records the host's repository ID at install. Upgrades refuse an ID change (`--force` to accept it), and `tuck audit` reports it. |
| Typosquatting, or a lookalike owner | there is no global namespace: the owner is always explicit (`owner/repo`), and the plan shows the full source before anything is installed. |
| Unverifiable release (no checksums) | refused unless you pass `--allow-unverified`, and recorded as trust tier T0, which `tuck audit` flags. |
| Malicious archive (path traversal, absolute paths, links escaping the directory, device files, Windows reserved names and alternate data streams, decompression bombs) | archives are unpacked into a private staging directory under strict rules and size limits. Entries are never written through a symlink, links are checked against what is actually on disk once unpacking ends (so a chain of links cannot climb out), dangling links are dropped, and hard links become copies of files already unpacked. Anything suspicious aborts the install. |
| Installed executable modified afterwards | its SHA-256 is recorded at install, and `tuck audit` reports any change as critical. |
| Known-vulnerable version installed | `tuck audit` checks the host's published security advisories against the installed version. |
| Token leaked to the wrong server | tokens are bound to one alias and URL, sent only to that host, stripped on cross-host redirects, and never printed or logged. Project files cannot choose credentials or downgrade TLS. |
| A hostile `tuck.lock` in a repository you clone | lockfile checksums must be well-formed SHA-256/SHA-512 digests, and `tuck sync` only downloads from a locked URL when it is the host's own release-download URL for that repository, tag and asset. Anything else is re-resolved from the release. |
| A project file pointing your token at another server | a project alias that names a different server than your alias of the same name is an error. |
| Terminal escape sequences in release names or notes | all untrusted text is sanitized before display: control characters, escape sequences, bidi overrides and invalid UTF-8 are removed. |
| Hostile `--host` in a shared shell history or CI log | `--host` takes no credentials. A one-off host only gets a token you set up for that exact server (`TUCK_TOKEN_<HOST>`, or `tuck auth login <url>`). |
| Install scripts and hooks | none exist. Manifests are data only, and `postInstallMessage` is displayed, never executed. |
| A half-finished install | installs are staged, linked last, and rolled back on failure. State changes are serialized with an OS-level lock. |
| Another program's file in `~/.tuck/bin` | Tuck only replaces entries it created, and refuses to overwrite anything else. |
| `tuck self-update` from a spoofed source | always github.com/jokerapi-labs/tuck, verified like any other install, whatever your default host. |

## Trust tiers

Every install records how it was verified. `tuck list` and `tuck audit` show it.

| Tier | Source of the expected checksum |
|---|---|
| T3 | a verified build provenance attestation (planned for v0.4) |
| T2 | a checksums file named by the publisher's `tuck.json` |
| T1 | a checksums file found in the same release, or a digest reported by the host |
| T0 | none (only with `--allow-unverified`) |

T1 and T2 protect against tampering in transit and on the CDN, and a lockfile
protects against later replacement. Neither protects against an attacker who
controls the publisher's release process and replaces the asset and the
checksums file together before you first lock them. Build provenance (T3)
closes that gap by tying the artifact to the CI workflow and commit that built
it.

## What Tuck does not do

- It does not sandbox the tools it installs. They run with your permissions.
- It does not review code. A verified install of a malicious release is still
  malicious.
- It does not verify signatures (GPG, minisign, cosign) yet. They are ignored,
  not trusted.

## Hardening checklist

- Prefer fine-grained, read-only, expiring tokens (`tuck auth login` warns about
  broad or expiring ones).
- Commit `tuck.lock` and run `tuck sync --frozen` in CI.
- Run `tuck audit` regularly, or as a CI step (exit code 3 on findings).
- Avoid `--allow-unverified` and `--insecure`. Ask publishers for a checksums
  file instead.
