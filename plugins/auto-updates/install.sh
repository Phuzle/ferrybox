#!/bin/sh
# Turns on unattended-upgrades, with the system's own choice of what to
# install: security updates (and on Debian its stable updates).
here=$(dirname -- "$0")
. "$here/lib/common.sh"
. "$here/lib/apt.sh"
. "$here/state.sh"

need unattended-upgrades
if ! on; then
	cat > /etc/apt/apt.conf.d/60ferrybox-auto-updates <<-'END'
		// Written by ferrybox (server setup)
		APT::Periodic::Update-Package-Lists "1";
		APT::Periodic::Unattended-Upgrade "1";
	END
	on || fail "Another file in /etc/apt/apt.conf.d turns automatic updates off again (APT::Periodic)."
fi
timers || systemctl enable --now apt-daily.timer apt-daily-upgrade.timer
timers || fail "apt's daily timers did not start."
say "Security updates are installed every day."
