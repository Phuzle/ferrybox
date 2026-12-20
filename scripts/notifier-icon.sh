#!/bin/sh
# Makes the macOS notifier app's icon, internal/notify/notifier/ferrybox.icns,
# from the logo, docs/assets/logo.svg. macOS only (sips and iconutil); the
# .icns is committed, so builds on other systems need neither.
#
#   scripts/notifier-icon.sh        (or: go generate ./internal/notify/notifier)
#
# The logo fills its whole square; Apple's icon grid keeps the shape inside
# 824 of 1024 pixels, so the logo is drawn with a transparent margin.
set -eu

root=$(cd "$(dirname "$0")/.." && pwd)
src=$root/docs/assets/logo.svg
out=$root/internal/notify/notifier/ferrybox.icns

if [ "$(uname -s)" != Darwin ]; then
  echo "notifier-icon.sh: macOS only (sips, iconutil)" >&2
  exit 1
fi

tmp=$(mktemp -d)
trap 'rm -rf "$tmp"' EXIT
# 64 * 1024 / 824 = 79.534: the same drawing in a larger box.
sed 's/viewBox="0 0 64 64"/viewBox="-7.767 -7.767 79.534 79.534"/' "$src" > "$tmp/logo.svg"
grep -q 'viewBox="-7.767' "$tmp/logo.svg" || { echo "notifier-icon.sh: $src no longer has viewBox=\"0 0 64 64\"" >&2; exit 1; }

set_dir=$tmp/ferrybox.iconset
mkdir "$set_dir"
for size in 16 32 128 256 512; do
  sips -s format png -z "$size" "$size" "$tmp/logo.svg" --out "$set_dir/icon_${size}x${size}.png" >/dev/null
  double=$((size * 2))
  sips -s format png -z "$double" "$double" "$tmp/logo.svg" --out "$set_dir/icon_${size}x${size}@2x.png" >/dev/null
done
iconutil -c icns "$set_dir" -o "$out"
echo "wrote $out"
