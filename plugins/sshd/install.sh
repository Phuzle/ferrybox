#!/bin/sh
# Root's login and logins with a password go off, with one file that sshd reads
# before its other settings. The change runs under lib/guard.sh.
here=$(dirname -- "$0")
. "$here/lib/common.sh"
. "$here/lib/ssh.sh"
. "$here/settings.sh"

why_not() {
	fail "ferrybox's file does not win over the other settings, so nothing was turned off. sshd still allows: $(printf '%s' "$open" | tr '\n' ',')
Look at these lines:
$(lines)"
}

if [ "${1:-}" = change ]; then # run by the guard, see the end
	new=$dropin.new # sshd reads only *.conf
	cat > "$new" <<-'END'
		# Written by ferrybox (server setup). sshd takes the first value it reads,
		# and this file is the first one.
		PermitRootLogin no
		PasswordAuthentication no
		KbdInteractiveAuthentication no
	END
	chmod 644 "$new"
	mv -f "$new" "$dropin"
	"$sshd_bin" -t || fail "sshd does not accept the new settings (see above)."
	closed || why_not
	# With ssh.socket and no login yet there is no ssh.service to tell.
	was=$(systemctl is-active ssh.service || :)
	if [ "$was" = active ]; then
		systemctl reload ssh.service
		sleep 1
		[ "$(systemctl is-active ssh.service)" = active ] || fail "sshd did not take the new settings."
	fi
	say "Root's login and logins with a password are off."
	exit 0
fi

! sh "$here/lib/guard.sh" pending >&2 || fail "Another change waits to be kept or undone first. Nothing was changed."
if sh "$here/check.sh"; then exit 0; fi

[ -n "${FB_GUARD:-}" ] || fail "FB_GUARD is not set: sshd is only changed under a guard."
[ -n "$login" ] || fail "FB_LOGIN_USER is not set: which user logs in when root no longer can? Nothing was changed."
uid=$(id -u "$login" 2>/dev/null) || fail "There is no user $login. Nothing was changed."
[ "$uid" != 0 ] || fail "$login is root, whose login this turns off. Nothing was changed."
runuser -u "$login" -- sudo -k -n true 2>/dev/null ||
	fail "$login can't use sudo without a password, so nobody could manage this server afterwards. Nothing was changed."
sshd_says -C "user=$login,host=${client_addr:-192.0.2.1},addr=${client_addr:-192.0.2.1},laddr=${server_addr:-192.0.2.2},lport=${server_port:-22}" |
	grep -qx 'pubkeyauthentication yes' || fail "sshd does not let $login log in with a key. Nothing was changed."

blocks=$(lines match)
[ -z "$blocks" ] || fail "A Match block in sshd's settings turns this on again, and ferrybox does not change your blocks. Edit or remove:
$blocks
Nothing was changed."
awk 'tolower($1) == "include" { for (i = 2; i <= NF; i++) if ($i ~ /^"?(\/etc\/ssh\/)?sshd_config\.d\/\*(\.conf)?"?$/) { ok = 1; exit } } END { exit !ok }' /etc/ssh/sshd_config ||
	fail "/etc/ssh/sshd_config does not read /etc/ssh/sshd_config.d/*.conf, where ferrybox puts its file. Add this as its first line, then try again:
Include /etc/ssh/sshd_config.d/*.conf
Nothing was changed."

exec sh "$here/lib/guard.sh" start "$FB_GUARD" sshd "${FB_GUARD_SECONDS:-90}" sh "$0" change
