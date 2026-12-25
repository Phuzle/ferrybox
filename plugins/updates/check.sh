#!/bin/sh
# Are there updates to install? Answers from the lists that are there; it does
# not ask the network.
here=$(dirname -- "$0")
. "$here/lib/common.sh"
checking
. "$here/lib/apt.sh"

stamp=/var/lib/ferrybox/updated
[ -n "$(find "$stamp" -mmin -1440 2>/dev/null)" ] || todo "Updates were not looked for in the last day."
count=$(pending_updates)
[ "$count" = 0 ] || todo "Updates to install: $count"
is_done "Everything is up to date."
