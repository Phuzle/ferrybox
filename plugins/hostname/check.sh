#!/bin/sh
# Is this the server's name?
here=$(dirname -- "$0")
. "$here/lib/common.sh"
checking
. "$here/values.sh"

[ "$(uname -n)" = "$want" ] && [ "$(cat /etc/hostname 2>/dev/null)" = "$want" ] || todo "The name is $(uname -n)."
in_hosts || todo "/etc/hosts does not know the name."
is_done "The name is $want."
