#!/bin/sh
# Is there swap? Any will do.
here=$(dirname -- "$0")
. "$here/lib/common.sh"
checking

have=$(swapon --show=NAME,SIZE --noheadings)
[ -n "$have" ] || todo "There is no swap."
is_done "There is swap already: $(printf '%s' "$have" | tr -s ' \n' ' ')"
