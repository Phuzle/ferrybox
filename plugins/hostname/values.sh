# shellcheck shell=sh
# Used by check.sh and install.sh, after lib/common.sh.

want=${FB_HOSTNAME:-}
matches "$want" '[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?(\.[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?)*' && [ "${#want}" -le 64 ] ||
	fail "The host name must be small letters, digits, - and dots, 64 at most."

# in_hosts: /etc/hosts has the name, so sudo and others need no DNS for it.
in_hosts() {
	awk -v n="$want" '{ sub(/#.*/, "") } { for (i = 2; i <= NF; i++) if ($i == n) found = 1 } END { exit !found }' /etc/hosts
}
