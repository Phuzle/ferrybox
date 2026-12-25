#!/bin/sh
# Builds and packs the npm package @phuzle/ferrybox (clients/js) as VERSION,
# checks the tarball, and leaves it in OUTDIR. It publishes nothing.
#
#   scripts/pack-npm.sh 0.4.0 /tmp/npm
#
# Used by .github/workflows/npm.yml and by the dry run in release-snapshot.yml.
# Needs bun, node and npm, and `bun install --frozen-lockfile` first.
#
# The version in git is only a placeholder: a release's comes from its tag. It
# is in package.json and in src/version.ts (--version, the User-Agent and the
# manifests), so both are set for the build and put back afterwards.
set -eu

if [ $# -ne 2 ]; then
  echo "usage: $0 VERSION OUTDIR" >&2
  exit 2
fi
version=$1
mkdir -p "$2"
out=$(cd "$2" && pwd)
cd "$(dirname "$0")/../clients/js"
src=$(pwd)

work=$(mktemp -d)
cp package.json src/version.ts "$work/"
trap 'cd "$src"; cat "$work/package.json" > package.json; cat "$work/version.ts" > src/version.ts; rm -rf "$work"' EXIT

sed "s/^  \"version\": \"[^\"]*\"/  \"version\": \"$version\"/" "$work/package.json" > package.json
sed "s/^\(export const CLIENT_VERSION = \)\"[^\"]*\"/\1\"$version\"/" "$work/version.ts" > src/version.ts

bun run build
npm pack --ignore-scripts --pack-destination "$out" >/dev/null

fail() {
  echo "$tarball: $1" >&2
  exit 1
}
tarball=$out/phuzle-ferrybox-$version.tgz
[ -f "$tarball" ] || fail "npm pack did not make it"

# What people get, and nothing else.
files=$(tar -tzf "$tarball")
echo "$files"
if extra=$(echo "$files" | grep -Ev '^package/(dist/.+|README\.md|LICENSE|package\.json)$'); then
  fail "has files that should not be published: $extra"
fi
for f in dist/index.mjs dist/index.cjs dist/cli.mjs dist/types/index.d.ts README.md LICENSE package.json; do
  echo "$files" | grep -qxF "package/$f" || fail "has no $f"
done

# The packed files work without the repository around them, and say the version.
tar -xzf "$tarball" -C "$work"
cd "$work/package"
VERSION=$version node -e '
  const p = require("./package.json");
  const want = { name: "@phuzle/ferrybox", version: process.env.VERSION, private: undefined };
  for (const k in want) if (p[k] !== want[k]) throw new Error(`package.json: ${k} is ${p[k]}, not ${want[k]}`);
  // npm refuses a trusted publish from any other repository.
  const repo = "git+https://github.com/Phuzle/ferrybox.git";
  if (p.repository?.url !== repo) throw new Error(`package.json: repository.url is ${p.repository?.url}, not ${repo}`);
  for (const k of ["preinstall", "install", "postinstall"])
    if (p.scripts?.[k]) throw new Error(`package.json: has a ${k} script`);
  if (typeof require("./dist/index.cjs").Ferry !== "function") throw new Error("dist/index.cjs has no Ferry");
  import(process.cwd() + "/dist/index.mjs").then((m) => {
    if (typeof m.Ferry !== "function") throw new Error("dist/index.mjs has no Ferry");
  });
'
said=$(node dist/cli.mjs --version)
[ "$said" = "$version" ] || fail "ferrybox-client --version says $said, not $version"
echo "packed $tarball"
