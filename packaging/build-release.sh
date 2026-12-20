#!/usr/bin/env bash
# Builds the release archives and SHA256SUMS into ./out/<version>:
#   packaging/build-release.sh 0.1.56
# Needs Go (see go.mod). Builds are reproducible: -trimpath, no build id, CGO off.
set -euo pipefail
cd "$(dirname "$0")/.."
VERSION="${1:?usage: build-release.sh <version>}"
OUT="out/$VERSION"
rm -rf "$OUT" && mkdir -p "$OUT"
for t in linux/amd64 linux/arm64 darwin/amd64 darwin/arm64 windows/amd64 windows/arm64; do
  os="${t%/*}"; arch="${t#*/}"; exe="hostwolf"; [[ "$os" == windows ]] && exe="hostwolf.exe"
  name="hostwolf-cli_${VERSION}_${os}_${arch}"
  stage="$(mktemp -d)/$name"; mkdir -p "$stage"
  CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -buildvcs=false \
    -ldflags "-s -w -buildid= -X main.version=$VERSION" -o "$stage/$exe" .
  cp LICENSE README.md "$stage/"
  if [[ "$os" == windows ]]; then ( cd "$(dirname "$stage")" && zip -qr "$OLDPWD/$OUT/$name.zip" "$name" )
  else tar -C "$(dirname "$stage")" -czf "$OUT/$name.tar.gz" "$name"; fi
done
( cd "$OUT" && shasum -a 256 hostwolf-cli_* > SHA256SUMS && cat SHA256SUMS )
