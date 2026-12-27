# shellcheck shell=sh
# Used by check.sh and install.sh, after lib/common.sh.

id=dokploy
admin_ports=3000
# running: Dokploy's own container is up, whoever installed it.
running() { [ -n "$(docker ps -q --filter label=com.docker.swarm.service.name=dokploy --filter status=running 2>/dev/null)" ]; }
