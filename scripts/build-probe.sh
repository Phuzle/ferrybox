#!/bin/sh
# Builds ferrybox-probe for Linux, amd64 and arm64, into internal/probe/dist/bin,
# from where it is embedded into ferrybox. Run it before `go build`; without it
# ferrybox works, and says that this build has no probe.
#
#   scripts/build-probe.sh [VERSION]
set -eu

cd "$(dirname "$0")/.."
version=${1:-$(git describe --tags --always --dirty 2>/dev/null || echo dev)}
version=${version#v}
out=internal/probe/dist/bin
rm -f internal/probe/dist/bin/version
for arch in amd64 arm64; do
  file=$out/ferrybox-probe-linux-$arch
  CGO_ENABLED=0 GOOS=linux GOARCH=$arch GOFLAGS= go build -trimpath -buildvcs=false \
    -ldflags "-s -w -X main.version=$version" -o "$file" ./cmd/ferrybox-probe
  # Without a name and a time in it, so that the same source gives the same file.
  gzip -9nf "$file"
  echo "$file.gz: $(wc -c < "$file.gz" | tr -d ' ') bytes, version $version"
done
# dist.Version, to know an older one on a server.
echo "$version" > "$out/version"
