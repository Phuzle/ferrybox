#!/bin/sh
# Signs a macOS ferrybox binary. GoReleaser runs it after each darwin build.
#
#   scripts/codesign.sh path/to/ferrybox
#
# Without a Developer ID the binary is signed ad hoc (codesign --sign -), as
# shivamdevs/tuck does (plan 8a). Set DEVELOPER_ID ("Developer ID Application:
# Name (TEAMID)", already in a keychain) to sign with hardened runtime instead;
# nothing else changes when an account arrives. Notarizing a bare binary needs
# a zip and notarytool, which is not set up yet.
set -eu

bin=${1:?usage: scripts/codesign.sh BINARY}

if [ "$(uname -s)" != Darwin ]; then
  echo "codesign.sh: macOS only (darwin builds run on a macOS runner)" >&2
  exit 1
fi

if [ -n "${DEVELOPER_ID:-}" ]; then
  echo "==> signing $bin with $DEVELOPER_ID"
  codesign --force --options runtime --timestamp --sign "$DEVELOPER_ID" "$bin"
else
  echo "==> signing $bin ad hoc"
  codesign --force --sign - "$bin"
fi
codesign --verify --strict "$bin"
