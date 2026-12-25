# shellcheck shell=sh
# Used by check.sh and install.sh, after lib/common.sh and lib/ssh.sh.

dropin=/etc/ssh/sshd_config.d/00-ferrybox.conf
login=${FB_LOGIN_USER:-}
[ -z "$login" ] || matches "$login" '[a-z_][a-z0-9_.-]{0,31}' || fail "FB_LOGIN_USER is not a user name."

# still_open USER: which of the three settings let this user do what must be
# off, as sshd itself reads its files (Match blocks too). No USER: in general.
still_open() {
	if [ -n "${1:-}" ]; then
		says=$(sshd_says -C "user=$1,host=${client_addr:-192.0.2.1},addr=${client_addr:-192.0.2.1},laddr=${server_addr:-192.0.2.2},lport=${server_port:-22}") || exit "$fail_code"
	else
		says=$(sshd_says) || exit "$fail_code"
	fi
	printf '%s\n' "$says" |
		awk '$1 ~ /^(permitrootlogin|passwordauthentication|kbdinteractiveauthentication)$/ && $2 != "no" { print $1, $2 }'
}
# closed: nothing is open, in general, for root and for the login user.
closed() {
	open=$(still_open) || exit "$fail_code"
	[ -z "$open" ] || return 1
	for user in root $login; do
		open=$(still_open "$user") || exit "$fail_code"
		[ -z "$open" ] || return 1
	done
}

# lines [match]: the lines of sshd's files that turn one of the three on, as
# "file:line: text"; with "match", only those inside Match blocks. A block may
# be for addresses or users that no question to sshd here would hit.
lines() {
	for file in /etc/ssh/sshd_config /etc/ssh/sshd_config.d/*.conf; do
		[ -f "$file" ] && [ "$file" != "$dropin" ] || continue
		awk -v file="$file" -v only="${1:-}" '
			{ text = $0; sub(/^[ \t]+/, "", text); gsub(/"/, ""); sub(/^[ \t]+/, ""); sub(/[ \t]*=[ \t]*/, " "); key = tolower($1); value = tolower($2) }
			key == "match" { inside = value != "all"; next }
			key ~ /^(permitrootlogin|passwordauthentication|kbdinteractiveauthentication|challengeresponseauthentication)$/ && value != "no" && (inside || !only) {
				print file ":" FNR ": " text
			}' "$file"
	done
}
