#!/bin/sh
# Does Dokploy run? One that ferrybox did not install counts too.
here=$(dirname -- "$0")
. "$here/lib/common.sh"
checking
. "$here/values.sh"
. "$here/lib/paas.sh"

docker_runs || todo "Dokploy is not installed: Docker does not run."
running || todo "Dokploy does not run."
[ ! -e "$begun" ] || todo "The installation of Dokploy is not finished."
! to_open || todo "Dokploy's admin page is closed from outside."
is_done "Dokploy runs."
