#!/bin/sh
# Is ufw on, with a rule for every port that SSH uses?
here=$(dirname -- "$0")
. "$here/lib/common.sh"
checking
. "$here/lib/ssh.sh"
. "$here/rules.sh"

! sh "$here/lib/guard.sh" pending || todo "A change is still waiting to be kept or undone."
ufw_on || todo "ufw is not on."
case $(default_in) in
DROP | REJECT) ;;
*) todo "ufw lets everything in that no rule forbids." ;;
esac
ports=$(ssh_ports)
[ -n "$ports" ] || fail "The ports that SSH listens on could not be found."
for port in $ports; do
	allows "$(rule_for "$port")" || todo "ufw has no rule that allows SSH's port $port."
done
systemctl is-enabled --quiet ufw.service || todo "ufw does not start with the server."
is_done "ufw is on, and allows SSH (port $(one_line "$ports"))."
