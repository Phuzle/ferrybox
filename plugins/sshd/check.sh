#!/bin/sh
# Are root's login and logins with a password off?
here=$(dirname -- "$0")
. "$here/lib/common.sh"
checking
. "$here/lib/ssh.sh"
. "$here/settings.sh"

! sh "$here/lib/guard.sh" pending || todo "A change is still waiting to be kept or undone."
closed || todo "sshd still allows: $(printf '%s' "$open" | tr '\n' ',')"
blocks=$(lines match)
[ -z "$blocks" ] || todo "A Match block still allows it: $blocks"
is_done "Root's login and logins with a password are off."
