#!/bin/sh
# Install Tuck: verifies the release checksum before installing.
# Usage: curl -fsSL https://tuck.jokerapi.com/install.sh | sh
#   TUCK_VERSION=0.1.0  pin a version     TUCK_BIN_DIR=~/.local/bin  target dir
set -eu
repo="jokerapi-labs/tuck"
os=$(uname -s | tr 'A-Z' 'a-z'); arch=$(uname -m)
case "$os" in darwin|linux) ;; *) echo "unsupported OS: $os" >&2; exit 1;; esac
case "$arch" in x86_64|amd64) arch=amd64;; arm64|aarch64) arch=arm64;; *) echo "unsupported arch: $arch" >&2; exit 1;; esac
dir="${TUCK_BIN_DIR:-$HOME/.local/bin}"
if [ -n "${TUCK_VERSION:-}" ]; then ver="${TUCK_VERSION#v}"; else
  ver=$(curl -fsSL "https://api.github.com/repos/$repo/releases/latest" | sed -n 's/.*"tag_name": *"v\{0,1\}\([^"]*\)".*/\1/p' | head -n1)
fi
[ -n "$ver" ] || { echo "could not determine version" >&2; exit 1; }
base="https://github.com/$repo/releases/download/v$ver"
name="tuck_${ver}_${os}_${arch}.tar.gz"
tmp=$(mktemp -d); trap 'rm -rf "$tmp"' EXIT
curl -fsSL -o "$tmp/$name" "$base/$name"
curl -fsSL -o "$tmp/sums" "$base/tuck_${ver}_checksums.txt"
want=$(grep " $name\$" "$tmp/sums" | awk '{print $1}')
[ -n "$want" ] || { echo "no checksum for $name" >&2; exit 1; }
if command -v sha256sum >/dev/null; then got=$(sha256sum "$tmp/$name" | awk '{print $1}'); else got=$(shasum -a 256 "$tmp/$name" | awk '{print $1}'); fi
[ "$want" = "$got" ] || { echo "checksum mismatch for $name" >&2; exit 1; }
tar -xzf "$tmp/$name" -C "$tmp" tuck
mkdir -p "$dir"; install -m 0755 "$tmp/tuck" "$dir/tuck"
echo "installed tuck $ver to $dir/tuck"
case ":$PATH:" in *":$dir:"*) ;; *) echo "add $dir to your PATH";; esac
