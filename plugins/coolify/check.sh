#!/bin/sh
# Does Coolify run? One that ferrybox did not install counts too.
here=$(dirname -- "$0")
. "$here/lib/common.sh"
checking
. "$here/values.sh"
. "$here/lib/paas.sh"

docker_runs || todo "Coolify is not installed: Docker does not run."
running || todo "Coolify does not run."
[ ! -e "$begun" ] || todo "The installation of Coolify is not finished."
! to_open || todo "Coolify's admin page is closed from outside."
is_done "Coolify runs."
