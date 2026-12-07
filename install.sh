#!/bin/sh
# Installs the bree CLI from its GitHub release, checking the archive's checksum.
#   curl -fsSL https://raw.githubusercontent.com/breehq/bree-cli/main/install.sh | sh
# BREE_VERSION picks a release (default: the latest); BREE_BIN_DIR, where to put it.
set -eu

repo=breehq/bree-cli
bin_dir=${BREE_BIN_DIR:-$HOME/.local/bin}

die() { echo "bree install: $*" >&2; exit 1; }
need() { command -v "$1" >/dev/null 2>&1 || die "$1 is required"; }
need curl
need tar

case $(uname -s) in
  Linux) os=linux ;;
  Darwin) os=darwin ;;
  *) die "unsupported OS $(uname -s); download a release from https://github.com/$repo/releases" ;;
esac
case $(uname -m) in
  x86_64 | amd64) arch=amd64 ;;
  arm64 | aarch64) arch=arm64 ;;
  *) die "unsupported architecture $(uname -m)" ;;
esac

version=${BREE_VERSION:-}
if [ -z "$version" ]; then
  version=$(curl -fsSL "https://api.github.com/repos/$repo/releases/latest" |
    sed -n 's/.*"tag_name": *"\([^"]*\)".*/\1/p' | head -n1)
  [ -n "$version" ] || die "couldn't find the latest release"
fi

name="bree_${version#v}_${os}_${arch}.tar.gz"
base="https://github.com/$repo/releases/download/$version"
tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT

curl -fsSL -o "$tmp/$name" "$base/$name" || die "couldn't download $name from release $version"
curl -fsSL -o "$tmp/checksums.txt" "$base/checksums.txt" || die "couldn't download checksums.txt"

expected=$(grep " $name\$" "$tmp/checksums.txt" | cut -d' ' -f1)
[ -n "$expected" ] || die "$name isn't in checksums.txt"
if command -v sha256sum >/dev/null 2>&1; then
  actual=$(sha256sum "$tmp/$name" | cut -d' ' -f1)
else
  actual=$(shasum -a 256 "$tmp/$name" | cut -d' ' -f1)
fi
[ "$actual" = "$expected" ] || die "checksum mismatch for $name"

tar -xzf "$tmp/$name" -C "$tmp" bree
mkdir -p "$bin_dir"
install -m 0755 "$tmp/bree" "$bin_dir/bree"
echo "Installed bree $version to $bin_dir/bree"
case ":$PATH:" in
  *":$bin_dir:"*) ;;
  *) echo "Add $bin_dir to your PATH to run it." ;;
esac
