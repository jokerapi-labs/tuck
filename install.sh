#!/bin/sh
# Install Tuck on macOS or Linux. Verifies the release checksum before
# installing anything.
#
#   curl -fsSL https://tuck.jokerapi.com/install.sh | sh
#
# Environment:
#   TUCK_VERSION=0.3.0        install this version instead of the latest
#   TUCK_BIN_DIR=~/.local/bin where to put the tuck binary
#
# To also check build provenance, download the archive yourself and run
#   gh attestation verify <archive> --repo jokerapi-labs/tuck
set -eu

repo="jokerapi-labs/tuck"

say() { printf '%s\n' "$*" >&2; }
die() { say "error: $*"; exit 1; }

sha256() {
  if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | awk '{print $1}'
  elif command -v shasum >/dev/null 2>&1; then shasum -a 256 "$1" | awk '{print $1}'
  else die "need sha256sum or shasum to verify the download"
  fi
}

# Everything runs from main, so a partially downloaded script does nothing.
main() {
  command -v curl >/dev/null 2>&1 || die "curl is required"
  command -v tar >/dev/null 2>&1 || die "tar is required"

  os=$(uname -s | tr '[:upper:]' '[:lower:]')
  case "$os" in
    darwin | linux) ;;
    *) die "unsupported OS: $os (on Windows, use install.ps1)" ;;
  esac
  arch=$(uname -m)
  case "$arch" in
    x86_64 | amd64) arch=amd64 ;;
    arm64 | aarch64) arch=arm64 ;;
    *) die "unsupported architecture: $arch" ;;
  esac

  if [ -n "${TUCK_VERSION:-}" ]; then
    ver=${TUCK_VERSION#v}
  else
    # The releases/latest page redirects to .../tag/vX.Y.Z; no API rate limit.
    url=$(curl -fsSLI --proto '=https' --tlsv1.2 -o /dev/null -w '%{url_effective}' "https://github.com/$repo/releases/latest") ||
      die "could not reach github.com"
    ver=${url##*/tag/}
    ver=${ver#v}
  fi
  case "$ver" in
    '' | *[!0-9A-Za-z.+-]*) die "could not determine a valid version (got '$ver')" ;;
  esac

  dir=${TUCK_BIN_DIR:-$HOME/.local/bin}
  base="https://github.com/$repo/releases/download/v$ver"
  name="tuck_${ver}_${os}_${arch}.tar.gz"
  tmp=$(mktemp -d)
  trap 'rm -rf "$tmp"' EXIT INT TERM

  say "downloading tuck $ver for $os/$arch"
  curl -fsSL --proto '=https' --tlsv1.2 -o "$tmp/$name" "$base/$name" || die "download failed: $base/$name"
  curl -fsSL --proto '=https' --tlsv1.2 -o "$tmp/sums" "$base/tuck_${ver}_checksums.txt" || die "checksums download failed"

  want=$(awk -v n="$name" '$2 == n || $2 == "*" n { print $1; exit }' "$tmp/sums")
  [ -n "$want" ] || die "no checksum for $name in the release"
  got=$(sha256 "$tmp/$name")
  [ "$want" = "$got" ] || die "checksum mismatch for $name (expected $want, got $got)"

  mkdir -p "$tmp/x"
  tar -xzf "$tmp/$name" -C "$tmp/x" tuck
  [ -f "$tmp/x/tuck" ] && [ ! -L "$tmp/x/tuck" ] || die "archive does not contain the tuck binary"
  mkdir -p "$dir"
  # Write next to the target, then rename: never a half-written binary.
  cp "$tmp/x/tuck" "$dir/.tuck.new.$$"
  chmod 0755 "$dir/.tuck.new.$$"
  mv -f "$dir/.tuck.new.$$" "$dir/tuck"

  say "installed tuck $ver to $dir/tuck"
  case ":$PATH:" in
    *":$dir:"*) say "next: tuck setup" ;;
    *)
      say "$dir is not on your PATH. Add it to your shell profile:"
      say "  export PATH=\"$dir:\$PATH\""
      say "then open a new terminal and run: tuck setup"
      ;;
  esac
}

main "$@"
