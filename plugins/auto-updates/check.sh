#!/bin/sh
# Does unattended-upgrades run every day?
here=$(dirname -- "$0")
. "$here/lib/common.sh"
checking
. "$here/state.sh"

installed unattended-upgrades || todo "unattended-upgrades is not installed."
on || todo "Automatic updates are off in apt's settings."
timers || todo "apt's daily timers are off."
is_done "Security updates are installed every day."
