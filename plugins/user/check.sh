#!/bin/sh
# Is the user there, with the key and with sudo?
here=$(dirname -- "$0")
. "$here/lib/common.sh"
checking
. "$here/values.sh"

[ -n "$entry" ] || todo "There is no user $name."
[ "$(find_key)" = yes ] || todo "The key is not in $name's authorized_keys."
sudo_free || todo "$name can't use sudo without a password."
is_done "$name is there, with the key and sudo."
