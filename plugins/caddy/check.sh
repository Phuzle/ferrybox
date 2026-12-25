#!/bin/sh
# Does Caddy run, and can it be reached?
here=$(dirname -- "$0")
. "$here/lib/common.sh"
checking

command -v caddy >/dev/null 2>&1 || todo "Caddy is not installed."
systemctl is-active --quiet caddy.service || todo "Caddy is installed but does not run."
ports_open 80/tcp 443/tcp 443/udp || todo "ufw does not let Caddy's ports through."
is_done "Caddy runs: $(caddy version)"
