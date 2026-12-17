#!/bin/sh
# Installs the latest tq release into ~/.local/bin (TQ_INSTALL_DIR overrides) and runs tq setup.
# curl -fsSL https://raw.githubusercontent.com/asvdev-tech/herdr-tq/main/install.sh | sh
set -eu

dir=${TQ_INSTALL_DIR:-$HOME/.local/bin}
url=https://github.com/asvdev-tech/herdr-tq/releases/latest/download

case $(uname -s) in
  Darwin) os=darwin ;;
  Linux) os=linux ;;
  *) echo "tq: unsupported system $(uname -s); macOS and Linux are" >&2; exit 1 ;;
esac
case $(uname -m) in
  arm64 | aarch64) arch=arm64 ;;
  x86_64 | amd64) arch=amd64 ;;
  *) echo "tq: unsupported CPU $(uname -m)" >&2; exit 1 ;;
esac
name=tq_${os}_${arch}.tar.gz

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
curl -fsSL -o "$tmp/$name" "$url/$name"
curl -fsSL -o "$tmp/checksums.txt" "$url/checksums.txt"
want=$(awk -v n="$name" '$2 == n { print $1 }' "$tmp/checksums.txt")
if command -v sha256sum >/dev/null; then
  got=$(sha256sum "$tmp/$name" | awk '{ print $1 }')
else
  got=$(shasum -a 256 "$tmp/$name" | awk '{ print $1 }')
fi
[ -n "$want" ] && [ "$want" = "$got" ] || { echo "tq: checksum mismatch for $name" >&2; exit 1; }

tar -xzf "$tmp/$name" -C "$tmp" tq
mkdir -p "$dir"
mv -f "$tmp/tq" "$dir/tq"
echo "installed $("$dir/tq" version) into $dir"
case ":$PATH:" in
  *":$dir:"*) ;;
  *) echo "add $dir to PATH in your shell profile: export PATH=\"$dir:\$PATH\"" ;;
esac
"$dir/tq" setup
