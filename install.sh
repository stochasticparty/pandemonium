#!/bin/sh
# Installs Pandemonium on macOS, Linux and FreeBSD.
#   curl -fsSL https://raw.githubusercontent.com/stochasticparty/pandemonium/main/install.sh | sh
# Set PANDEMONIUM_BIN to choose the folder. The default is ~/.local/bin.
set -eu

fail() {
  echo "pandemonium: $1" >&2
  exit 1
}

fetch() {
  if command -v curl >/dev/null 2>&1; then
    curl -fsSL "$1" -o "$2"
  elif command -v wget >/dev/null 2>&1; then
    wget -q "$1" -O "$2"
  else
    fail "curl or wget is needed to download it"
  fi
}

checksum() {
  if command -v sha256sum >/dev/null 2>&1; then
    sha256sum "$1"
  elif command -v shasum >/dev/null 2>&1; then
    shasum -a 256 "$1"
  elif command -v sha256 >/dev/null 2>&1; then
    sha256 -q "$1"
  else
    fail "sha256sum or shasum is needed to check the download"
  fi | cut -d ' ' -f 1
}

main() {
  downloads=${PANDEMONIUM_DOWNLOAD:-https://github.com/stochasticparty/pandemonium/releases/latest/download}
  bin=${PANDEMONIUM_BIN:-$HOME/.local/bin}

  case $(uname -s) in
    Linux) os=linux ;;
    Darwin) os=darwin ;;
    FreeBSD) os=freebsd ;;
    *) fail "there is no build for $(uname -s). On Windows, use install.ps1" ;;
  esac
  case $(uname -m) in
    x86_64 | amd64) arch=amd64 ;;
    arm64 | aarch64) arch=arm64 ;;
    *) fail "there is no build for $(uname -m)" ;;
  esac
  name=pandemonium_${os}_${arch}

  command -v git >/dev/null 2>&1 || echo "pandemonium: Git is not installed yet, and Pandemonium needs it" >&2

  mkdir -p "$bin"
  # Beside its destination, so the final move is atomic.
  temporary=$(mktemp -d "$bin/.pandemonium.XXXXXX")
  trap 'rm -rf "$temporary"' EXIT
  fetch "$downloads/checksums.txt" "$temporary/checksums.txt" || fail "could not download from $downloads"
  fetch "$downloads/$name" "$temporary/pandemonium" || fail "could not download $name"
  expected=$(awk -v name="$name" '$2 == name || $2 == "*" name { print $1 }' "$temporary/checksums.txt")
  [ -n "$expected" ] || fail "there is no build for $os/$arch in this release"
  [ "$(checksum "$temporary/pandemonium")" = "$expected" ] || fail "the download does not match its checksum"
  chmod 755 "$temporary/pandemonium"
  version=$("$temporary/pandemonium" version) || fail "the download does not run on this machine"
  mv -f "$temporary/pandemonium" "$bin/pandemonium"

  echo "Installed Pandemonium $version in $bin"
  case ":$PATH:" in
    *":$bin:"*) echo "Next, run this in a repository your team shares: pandemonium init" ;;
    *)
      echo "$bin is not on your PATH yet. Add this line to your shell profile:"
      echo "  export PATH=\"$bin:\$PATH\""
      echo "Next, run this in a repository your team shares: $bin/pandemonium init"
      ;;
  esac
}

# Everything runs from here, so an interrupted download of this script does nothing.
main
