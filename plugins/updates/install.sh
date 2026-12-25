#!/bin/sh
# Installs all updates; nothing is ever removed.
here=$(dirname -- "$0")
. "$here/lib/common.sh"
. "$here/lib/apt.sh"

say "Reading the package lists"
apt_update
count=$(pending_updates)
if [ "$count" = 0 ]; then
	say "Everything is up to date."
else
	say "Updates to install: $count"
	apt_run --with-new-pkgs --no-remove upgrade
	left=$(pending_updates)
	[ "$left" = 0 ] || fail "Updates that are still not installed: $left (see above)."
fi
mkdir -p /var/lib/ferrybox
touch /var/lib/ferrybox/updated
if [ -e /run/reboot-required ]; then
	say "The server must be rebooted to use all updates."
	fact reboot_needed yes
fi
