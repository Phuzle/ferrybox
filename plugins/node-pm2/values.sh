# shellcheck shell=sh
# Used by check.sh and install.sh, after lib/common.sh.

version=${FB_VERSION:-}
case $version in 22 | 24 | 26) ;; *) fail "The Node.js version must be 22, 24 or 26." ;; esac
login=${FB_LOGIN_USER:-}
[ -z "$login" ] || { matches "$login" '[a-z_][a-z0-9_.-]{0,31}' && id -u "$login" >/dev/null 2>&1; } || fail "There is no user FB_LOGIN_USER."
# pm2 of root is no good idea for apps: without a user it does not start by itself.
[ "$login" != root ] || login=

# node_major prints the main version of the Node.js that is there, if any.
node_major() { ! command -v node >/dev/null 2>&1 || node -p 'process.versions.node.split(".")[0]'; }
starts() { [ -z "$login" ] || systemctl is-enabled --quiet "pm2-$login.service" 2>/dev/null; }
