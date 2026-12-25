#!/bin/sh
# Does Tailscale run? Signing in is up to the user, so it is no part of "done".
here=$(dirname -- "$0")
. "$here/lib/common.sh"
checking

command -v tailscale >/dev/null 2>&1 || todo "Tailscale is not installed."
systemctl is-active --quiet tailscaled.service || todo "Tailscale is installed but does not run."
if tailscale ip >/dev/null 2>&1; then
	is_done "Tailscale runs and is signed in."
fi
is_done "Tailscale runs, but is not signed in. On the server, sudo tailscale up shows the link."
