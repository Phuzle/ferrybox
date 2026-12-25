#!/bin/sh
# Are Node.js and pm2 there, and does pm2 start with the server?
here=$(dirname -- "$0")
. "$here/lib/common.sh"
checking
. "$here/values.sh"

major=$(node_major)
[ "$major" = "$version" ] || todo "Node.js $version is not installed${major:+ (there is $major)}."
command -v pm2 >/dev/null 2>&1 || todo "pm2 is not installed."
starts || todo "pm2 does not start with the server for $login."
is_done "Node.js $(node --version) and pm2 are there."
