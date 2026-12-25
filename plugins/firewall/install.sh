#!/bin/sh
# Turns on ufw. SSH's ports are allowed before anything is closed, and the
# whole change runs under lib/guard.sh.
here=$(dirname -- "$0")
. "$here/lib/common.sh"
. "$here/lib/ssh.sh"
. "$here/lib/apt.sh"
. "$here/rules.sh"

if [ "${1:-}" = change ]; then # run by the guard, see the end
	for port in $2; do
		rule=$(rule_for "$port")
		if [ -n "$rule" ]; then
			say "SSH's port $port: keeping \"$rule\""
		else
			ufw allow "$port/tcp" comment 'SSH' >/dev/null
			say "SSH's port $port: allowed"
		fi
	done
	case $(default_in) in
	DROP | REJECT) ;;
	*) ufw default deny incoming >/dev/null ;;
	esac
	systemctl is-enabled --quiet ufw.service || systemctl --quiet enable ufw.service
	ufw --force enable >/dev/null
	ufw_on || fail "ufw did not turn on."
	for port in $2; do
		allows "$(rule_for "$port")" || fail "ufw did not take the rule for SSH's port $port."
	done
	say "ufw is on."
	exit 0
fi

! sh "$here/lib/guard.sh" pending >&2 || fail "Another change waits to be kept or undone first. Nothing was changed."
if sh "$here/check.sh"; then exit 0; fi

[ -n "${FB_GUARD:-}" ] || fail "FB_GUARD is not set: the firewall is only changed under a guard."
[ -n "$server_port" ] || fail "FB_SSH_CONNECTION is not set, so the port of this connection is not known. Nothing was changed."

own_rules() {
	other=$(other_firewall)
	[ -z "$other" ] ||
		fail "This server already has a firewall: $other. ferrybox does not mix ufw with it. Leave the firewall step out, or remove that one first."
}
own_rules
need ufw
own_rules # iptables may have come only now

ports=$(ssh_ports)
[ -n "$ports" ] || fail "The ports that SSH listens on could not be found. Nothing was changed."
for port in $ports; do
	rule=$(rule_for "$port")
	[ -z "$rule" ] || allows "$rule" ||
		fail "A rule of ufw's closes SSH's port $port: \"$rule\". Remove it first. Nothing was changed."
done
closed=
for port in $(public_ports); do
	case " $(one_line "$ports") " in *" $port "*) continue ;; esac
	[ -n "$(rule_for "$port")" ] || closed="$closed $port"
done
[ -z "$closed" ] || say "These ports have a service and will be closed from outside (sudo ufw allow PORT opens one):$closed"

exec sh "$here/lib/guard.sh" start "$FB_GUARD" firewall "${FB_GUARD_SECONDS:-90}" sh "$0" change "$ports"
