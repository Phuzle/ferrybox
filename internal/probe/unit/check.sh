put() { printf 'fbx_%s=%s\n' "$1" "$2"; }
yes_if() { if "$@" >/dev/null 2>&1; then echo 1; else echo 0; fi; }

put id "$(. /etc/os-release 2>/dev/null && printf %s "${ID:-}")"
put version "$(. /etc/os-release 2>/dev/null && printf %s "${VERSION_ID:-}")"
put name "$(. /etc/os-release 2>/dev/null && printf %s "${PRETTY_NAME:-Linux}")"
put arch "$(uname -m)"
put kernel "$(uname -r)"
if [ -d /run/systemd/system ]; then
	put systemd "$(systemctl --version 2>/dev/null | awk 'NR == 1 { sub(/[^0-9].*/, "", $2); print $2 }')"
fi
put cgroup2 "$(yes_if test -f /sys/fs/cgroup/cgroup.controllers)"
put docker "$(yes_if test -S /run/docker.sock)"

if [ "$(id -u)" = 0 ]; then
	root=root
elif ! command -v sudo >/dev/null 2>&1; then
	root=none
elif sudo -n true >/dev/null 2>&1; then
	root=free
else
	case " $(id -Gn) " in
	*" sudo "* | *" admin "* | *" wheel "*) root=password ;;
	*) root=none ;;
	esac
fi
put root "$root"

if [ -x /usr/local/bin/ferrybox-probe ]; then
	put installed "$(/usr/local/bin/ferrybox-probe version 2>/dev/null | head -n 1)"
elif [ -e /etc/systemd/system/ferrybox-probe.service ] || [ -e /var/lib/ferrybox-probe ] || [ -e /etc/ferrybox-probe ] ||
	getent passwd ferrybox-probe >/dev/null 2>&1; then
	put leftovers 1
fi
put running "$(yes_if systemctl is-active ferrybox-probe.service)"
put health "$(yes_if test -e /etc/systemd/system/ferrybox-health.timer)"
put end 1
