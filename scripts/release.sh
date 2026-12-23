#!/bin/sh
# Validate and push a release tag, or build the six assets locally with --dry.
# Only the tag workflow publishes GitHub Release assets.
set -eu

usage() {
  echo "usage: scripts/release.sh vX.Y.Z [--dry]" >&2
  exit 2
}
case "$#" in
  1) dry=false ;;
  2) [ "$2" = "--dry" ] || usage; dry=true ;;
  *) usage ;;
esac
version=$1
case "$version" in *[!v0-9.]*) usage ;; esac
printf '%s\n' "$version" | grep -Eq '^v[0-9]+\.[0-9]+\.[0-9]+$' || usage
cd "$(dirname "$0")/.."

if [ "$dry" = false ]; then
  status=$(git status --porcelain)
  [ -z "$status" ] || { echo "commit your changes first" >&2; exit 1; }
  [ "$(git branch --show-current)" = main ] || { echo "release from main" >&2; exit 1; }
  revision=$(git rev-parse HEAD)
fi

echo "running tests..."
go test ./... -count=1

if [ "$dry" = false ]; then
  git tag -a "$version" "$revision" -m "Collie $version"
  git push origin "refs/tags/$version"
  exit 0
fi

rm -rf dist && mkdir -p dist
for target in darwin/arm64 darwin/amd64 linux/amd64 linux/arm64 windows/amd64 windows/arm64; do
  os=${target%/*} arch=${target#*/}
  ext=""
  [ "$os" = windows ] && ext=.exe
  out=dist/collie-$os-$arch$ext
  echo "building $out"
  GOOS=$os GOARCH=$arch CGO_ENABLED=0 go build -trimpath -ldflags "-s -w -X main.version=$version" -o "$out" .
done
(cd dist && shasum -a 256 collie-* > checksums.txt)
cat dist/checksums.txt
