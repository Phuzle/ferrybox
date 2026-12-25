#!/bin/sh
# Does Docker run? Any package of it will do.
here=$(dirname -- "$0")
. "$here/lib/common.sh"
checking

command -v docker >/dev/null 2>&1 || todo "Docker is not installed."
systemctl is-active --quiet docker.service || todo "Docker is installed but does not run."
docker compose version >/dev/null 2>&1 || todo "Docker has no Compose."
is_done "Docker runs: $(docker --version)"
