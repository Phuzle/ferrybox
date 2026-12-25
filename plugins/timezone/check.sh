#!/bin/sh
# Is this the server's time zone?
here=$(dirname -- "$0")
. "$here/lib/common.sh"
checking
. "$here/values.sh"

is=$(now_zone)
{ [ "$is" = "$zone" ] && [ -f "$zone_file" ] && same_name; } || todo "The time zone is ${is:-not set}."
is_done "The time zone is $zone."
