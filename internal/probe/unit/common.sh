set -eu
umask 022
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
LC_ALL=C
export PATH LC_ALL
unset CDPATH ENV BASH_ENV

# Every path that is removed is written out: no variable that could be empty.

# Who asked may be gone meanwhile: that is no reason to stop half-way.
say() { printf '%s\n' "$*" 2>/dev/null || :; }
step() { say "ferrybox-step $1"; }
quietly() { "$@" >/dev/null 2>&1; }

need_root() { [ "$(id -u)" = 0 ] || { say "This must run as root." >&2; exit 1; }; }

# One at a time. The lock goes with this process.
lock() {
	exec 9>/run/ferrybox-probe.lock
	flock -w 60 9 || { say "Another installation of the probe is running on this server." >&2; exit 1; }
}

# everything_away removes all that a probe has here. It takes what is there.
everything_away() {
	quietly systemctl disable --now ferrybox-health.timer || :
	quietly systemctl disable --now ferrybox-probe.service || :
	quietly systemctl stop ferrybox-health.service ferrybox-probe.service || :
	rm -f /etc/systemd/system/ferrybox-probe.service /etc/systemd/system/ferrybox-health.service /etc/systemd/system/ferrybox-health.timer
	rm -rf /etc/systemd/system/ferrybox-probe.service.d /etc/systemd/system/ferrybox-health.service.d
	systemctl daemon-reload || :
	quietly systemctl reset-failed ferrybox-probe.service ferrybox-health.service ferrybox-health.timer || :
	rm -f /usr/local/bin/ferrybox-probe
	rm -rf /usr/local/bin/.ferrybox-probe-new /var/lib/ferrybox-probe /etc/ferrybox-probe /run/ferrybox-probe /run/ferrybox-probe.key /run/ferrybox-health
	if quietly getent passwd ferrybox-probe; then quietly userdel ferrybox-probe || :; fi
	if quietly getent group ferrybox-probe; then quietly groupdel ferrybox-probe || :; fi
}
