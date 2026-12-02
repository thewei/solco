#!/usr/bin/env bash
#
# Build the `solco` CLI (cmd/solco) as a universal macOS binary.
#
#   scripts/build-cli.sh <output path> [version]
set -euo pipefail

OUT="${1:?usage: build-cli.sh <output> [version]}"
VERSION="${2:-dev}"
HERE="$(cd "$(dirname "$0")/.." && pwd)"
TMP="$(mktemp -d)"
trap 'rm -rf "$TMP"' EXIT

for arch in arm64 amd64; do
  (cd "$HERE" && GOTOOLCHAIN=auto CGO_ENABLED=0 GOOS=darwin GOARCH="$arch" \
    go build -trimpath -ldflags "-s -w -X main.version=$VERSION" -o "$TMP/solco-$arch" ./cmd/solco)
done
mkdir -p "$(dirname "$OUT")"
lipo -create -output "$OUT" "$TMP/solco-arm64" "$TMP/solco-amd64"
chmod +x "$OUT"
