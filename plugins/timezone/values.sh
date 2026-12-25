# shellcheck shell=sh
# Used by check.sh and install.sh, after lib/common.sh.

zone=${FB_TIMEZONE:-}
matches "$zone" '[A-Za-z][A-Za-z0-9_+-]*(/[A-Za-z0-9_+-]+){0,2}' || fail "The time zone must look like Etc/UTC or Europe/Berlin."
zone_file=/usr/share/zoneinfo/$zone
now_zone() { readlink /etc/localtime 2>/dev/null | sed -n 's|^.*/zoneinfo/||p'; }
# same_name: Debian's own file with the name, if it is there, says the same.
same_name() { [ ! -f /etc/timezone ] || [ "$(cat /etc/timezone)" = "$zone" ]; }
