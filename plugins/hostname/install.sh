#!/bin/sh
# Sets the server's name, now and for every start.
here=$(dirname -- "$0")
. "$here/lib/common.sh"
. "$here/values.sh"

# First, so that the name is known at every moment.
if ! in_hosts; then
	new=$(mktemp)
	trap 'rm -f "$new"' EXIT
	short=${want%%.*}
	[ "$short" != "$want" ] || short=
	awk -v names="$want${short:+ $short}" '
		$1 == "127.0.1.1" && !done { print "127.0.1.1 " names; done = 1; next }
		{ print }
		END { if (!done) print "127.0.1.1 " names }' /etc/hosts > "$new"
	[ -s "$new" ] || fail "/etc/hosts could not be read."
	cat "$new" > /etc/hosts # in place: it keeps its mode and owner
fi
if [ "$(cat /etc/hostname 2>/dev/null)" != "$want" ]; then echo "$want" > /etc/hostname; fi
[ "$(uname -n)" = "$want" ] || hostname "$want"
# cloud-init would set the provider's name again at the next start.
if [ -d /etc/cloud/cloud.cfg.d ]; then
	keep=/etc/cloud/cloud.cfg.d/99-ferrybox-hostname.cfg
	[ -e "$keep" ] || printf '# Written by ferrybox (server setup)\npreserve_hostname: true\n' > "$keep"
fi
[ "$(uname -n)" = "$want" ] || fail "The name could not be set."
say "The name is $want."
