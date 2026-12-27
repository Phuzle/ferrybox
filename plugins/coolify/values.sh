# shellcheck shell=sh
# Used by check.sh and install.sh, after lib/common.sh.

id=coolify
# The admin page, its live updates and its terminal.
admin_ports=8000,6001,6002
auto_update=${FB_AUTO_UPDATE:-}
case $auto_update in '') auto_update=true ;; true | false) ;; *) fail "FB_AUTO_UPDATE must be true or false." ;; esac
# running: Coolify's own container is up, whoever installed it.
running() { [ "$(docker inspect -f '{{.State.Running}}' coolify 2>/dev/null)" = true ]; }
