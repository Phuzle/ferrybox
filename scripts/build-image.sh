#!/bin/sh
# Builds the container image (docker/Dockerfile) from a release's Linux
# archives. ARCHIVES is a folder with them and their checksums.txt. The other
# arguments go to `docker buildx build`: platforms, tags, --load or --push.
#
#   scripts/build-image.sh 0.4.0 dist --load -t ferrybox:test
#
# Used by .github/workflows/release.yml and by the dry run in
# release-snapshot.yml.
set -eu

if [ $# -lt 2 ]; then
  echo "usage: $0 VERSION ARCHIVES [docker buildx build arguments]" >&2
  exit 2
fi
version=$1
archives=$2
shift 2
repo=$(cd "$(dirname "$0")/.." && pwd)

context=$(mktemp -d)
trap 'rm -rf "$context"' EXIT

for arch in amd64 arm64; do
  archive=ferrybox_${version}_linux_$arch.tar.gz
  # Exactly this file's line: --ignore-missing would pass without it.
  sum=$(awk -v f="$archive" '$2 == f' "$archives/checksums.txt")
  if [ -z "$sum" ]; then
    echo "checksums.txt has no $archive" >&2
    exit 1
  fi
  echo "$sum" | (cd "$archives" && shasum -a 256 -c -)
  mkdir -p "$context/linux/$arch"
  tar -xzf "$archives/$archive" -C "$context/linux/$arch" ferrybox LICENSE
done
mv "$context/linux/amd64/LICENSE" "$context/LICENSE"
rm "$context/linux/arm64/LICENSE"

docker buildx build \
  --file "$repo/docker/Dockerfile" \
  --build-arg VERSION="$version" \
  --build-arg REVISION="$(git -C "$repo" rev-parse HEAD)" \
  "$@" "$context"
