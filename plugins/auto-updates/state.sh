# shellcheck shell=sh
# Used by check.sh and install.sh, after lib/common.sh.

# on: apt's settings, whatever file they come from. 0 and nothing mean off.
on() {
	for setting in Update-Package-Lists Unattended-Upgrade; do
		value=
		eval "$(apt-config shell value "APT::Periodic::$setting")"
		case $value in '' | 0) return 1 ;; esac
	done
}
timers() {
	for timer in apt-daily.timer apt-daily-upgrade.timer; do
		systemctl is-enabled --quiet "$timer" && systemctl is-active --quiet "$timer" || return 1
	done
}
