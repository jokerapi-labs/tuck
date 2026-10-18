# Rust tool

Rust projects usually publish target-triple names (`x86_64-unknown-linux-musl`). Tuck understands
these without a manifest. Prefer `musl` Linux builds: they are static and run on any distribution
(Tuck prefers them when both exist).

Generate a checksums file in your release workflow:

```sh
shasum -a 256 mytool-v*.tar.gz mytool-v*.zip > mytool-v${VERSION}-checksums.txt
```

Install: `tuck in owner/mytool`
