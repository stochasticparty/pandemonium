#!/bin/sh
# Builds every release file into dist/. Any machine with Go can do all of them.
set -eu
cd "$(dirname "$0")"
rm -rf dist
mkdir dist
for target in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64 freebsd/amd64 freebsd/arm64; do
  os=${target%/*}
  arch=${target#*/}
  name=pandemonium_${os}_${arch}
  [ "$os" = windows ] && name=$name.exe
  CGO_ENABLED=0 GOOS=$os GOARCH=$arch go build -trimpath -ldflags '-s -w' -o "dist/$name" .
done
cd dist
if command -v sha256sum >/dev/null 2>&1; then sha256sum pandemonium_* >checksums.txt; else shasum -a 256 pandemonium_* >checksums.txt; fi
