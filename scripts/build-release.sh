#!/usr/bin/env bash
set -euo pipefail
version=${1:?usage: build-release.sh vX.Y.Z output-directory}
out=${2:?output directory required}
[[ $version =~ ^v[0-9]+\.[0-9]+\.[0-9]+$ ]] || { echo "Expected a stable version tag vX.Y.Z" >&2; exit 2; }
mkdir -p "$out"
[[ -z "$(ls -A "$out")" ]] || { echo "Output directory must be empty" >&2; exit 2; }
out="$(cd "$out" && pwd)"
cd "$(dirname "$0")/.."
for os in linux darwin windows; do
  for arch in amd64 arm64; do
    suffix=
    [[ $os != windows ]] || suffix=.exe
    name="jendral-${os}-${arch}${suffix}"
    echo "Building $name ($version)"
    CGO_ENABLED=0 GOOS="$os" GOARCH="$arch" go build -trimpath -ldflags "-s -w -X main.Version=$version" -o "$out/$name" ./cmd/jendral
  done
done
(cd "$out"; if command -v sha256sum >/dev/null; then sha256sum jendral-* > SHA256SUMS; else shasum -a 256 jendral-* > SHA256SUMS; fi)
