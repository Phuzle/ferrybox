# shellcheck shell=sh
# Shared by all plugin scripts, which read it first:
#   here=$(dirname -- "$0"); . "$here/lib/common.sh"
set -eu
umask 022
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
LC_ALL=C
export PATH LC_ALL
unset CDPATH ENV BASH_ENV

say() { printf '%s\n' "$*"; }
fact() { printf 'FERRYBOX_FACT %s=%s\n' "$1" "$2"; }

fail_code=1
fail() {
	printf '%s\n' "$*" >&2
	verdict=error
	exit "$fail_code"
}

# A check.sh starts with "checking" and ends with is_done or todo. Any other
# end, such as a command that fails, is an error (2), never "not done".
verdict=
checking() {
	fail_code=2
	trap '[ -n "$verdict" ] || exit 2' EXIT
}
is_done() { say "$*"; verdict="done"; exit 0; }
todo() { say "$*"; verdict=todo; exit 1; }

# matches VALUE REGEX: the whole value, one line only.
matches() {
	case $1 in *'
'*) return 1 ;; esac
	printf '%s\n' "$1" | grep -Eqx -- "$2"
}

installed() { [ "$(dpkg-query -W -f '${db:Status-Status}' "$1" 2>/dev/null)" = installed ]; }

# public_ports prints the TCP ports that something listens on for others than
# this server itself, one per line.
public_ports() {
	ss -Hltn | awk '
		{ a = $4; p = a; sub(/.*:/, "", p); sub(/:[^:]*$/, "", a) }
		a !~ /^(127\.|\[::1\]|\[::ffff:127\.)/ { print p }' | sort -un
}

# open_ports PORT/PROTO...: lets them through ufw, if ufw is on.
open_ports() {
	command -v ufw >/dev/null 2>&1 || return 0
	ufw status | grep -q '^Status: active' || return 0
	for port in "$@"; do
		ufw allow "$port" >/dev/null || fail "ufw did not take a rule for port $port."
		say "ufw lets port $port through."
	done
}
# ports_open PORT/PROTO...: whether ufw, if it is on, has a rule for each.
ports_open() {
	command -v ufw >/dev/null 2>&1 || return 0
	ufw status | grep -q '^Status: active' || return 0
	for port in "$@"; do
		ufw show added | grep -Eq "^ufw (allow|limit) (in )?$port( |\$)" || return 1
	done
}

[ "$(id -u)" = 0 ] || fail "This must run as root."
os=$(. /etc/os-release && printf '%s %s' "${ID:-}" "${VERSION_ID:-}")
case $os in
"ubuntu 22.04" | "ubuntu 24.04" | "ubuntu 26.04" | "debian 12" | "debian 13") ;;
*) fail_code=2; fail "This system is not supported ($os). Supported: Ubuntu 22.04, 24.04 and 26.04, Debian 12 and 13." ;;
esac
os_id=${os% *} os_version=${os#* }
[ -d /run/systemd/system ] || { fail_code=2; fail "This server does not run systemd, which the setup needs."; }
