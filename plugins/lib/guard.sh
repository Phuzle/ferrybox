#!/bin/sh
# The guard of ferrybox's server setup: a change to sshd or the firewall is
# undone by the server itself unless ferrybox proves a new login and says keep.
#
#   guard.sh state ID       how the guard stands; changes nothing
#   guard.sh keep ID        the change stays
#   guard.sh put-back ID    the change is undone now
#
# Each answers one line, "ferrybox:<state> id=.. kind=.. [left=..] [why=..]".
# The states are in plugins/README.md. The install scripts use two more:
#
#   guard.sh pending                      exit 0 while any guard is not final
#   guard.sh start ID KIND SECONDS COMMAND...  makes a change by running COMMAND
#
# How it holds: "start" first copies the files that a change of this KIND
# touches, then writes and enables a unit that puts them back at the next boot,
# then starts a systemd timer, and only then runs COMMAND. The timer belongs to
# systemd, so nothing of ours, and no ssh session, has to stay alive for it.
# One lock covers the change, "keep" and undoing, so only one of them wins.
# The state is written before and after each step, so whatever is cut short is
# undone by whoever comes next: the timer, its service's restarts, or the boot
# unit. Undoing twice does no harm.
#
# This runs as its own program (never sourced), as install.sh may be gone when
# it is needed. "start" keeps a copy next to the state for the two units.
set -eu
umask 077
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
LC_ALL=C
export PATH LC_ALL
unset CDPATH ENV BASH_ENV

root=/var/lib/ferrybox/guard
boot_unit=ferrybox-guard-boot.service
boot_file=/etc/systemd/system/$boot_unit

say() { printf '%s\n' "$*"; }
note() { printf '%s\n' "$*" >&2; }
die() { note "$*"; exit 1; }

# ---- the state: one line, "STATE KIND END WHY", in $dir/state

use() {
	printf '%s\n' "$1" | grep -Eqx '[a-z0-9][a-z0-9-]{0,62}' || die "The guard's id is not valid."
	case $1 in *'
'*) die "The guard's id is not valid." ;; esac
	id=$1
	dir=$root/$id
	watch=ferrybox-guard-id-$id
}
read_state() {
	state=none kind=- end=0 why=-
	[ -f "$dir/state" ] || return 0
	read -r state kind end why < "$dir/state" || :
}
# write_state STATE [WHY]: in one step, and on the disk when it returns.
write_state() {
	state=$1 why=${2:-$why}
	printf '%s %s %s %s\n' "$state" "$kind" "$end" "$why" > "$dir/state.new" &&
		sync "$dir/state.new" && mv -f "$dir/state.new" "$dir/state" && sync "$dir"
}
is_pending() { case $state in changing | waiting | putting_back | stuck) return 0 ;; esac; return 1; }
# any_pending sets id, dir and the state to those of a guard that is not final.
any_pending() {
	for one in "$root"/*/state; do
		[ -f "$one" ] || continue
		one=${one%/state}
		use "${one##*/}"
		read_state
		! is_pending || return 0
	done
	return 1
}
# watched: will systemd still undo the change by itself?
watched() { active "$watch.timer" active || active "$watch.service" active || active "$watch.service" activating; }
now() { read -r up _ < /proc/uptime; echo "${up%.*}"; }
answer() {
	line="ferrybox:$state id=$id kind=$kind"
	case $state in
	none) line="ferrybox:none id=$id" ;;
	waiting)
		left=$((end - $(now)))
		[ "$left" -ge 0 ] || left=0
		line="$line left=$left"
		;;
	putting_back | put_back | stuck) line="$line why=$why" ;;
	esac
	say "$line"
}
lock() { exec 9>> "$root/lock"; flock "$@" 9; }

# ---- the files of a change

paths() {
	case $kind in
	sshd) say /etc/ssh/sshd_config.d/00-ferrybox.conf ;;
	firewall) printf '%s\n' /etc/ufw/ufw.conf /etc/ufw/user.rules /etc/ufw/user6.rules /etc/default/ufw ;;
	*) return 1 ;;
	esac
}
save_files() {
	mkdir "$dir/files"
	n=0
	for path in $(paths); do
		if [ -e "$path" ] || [ -L "$path" ]; then
			n=$((n + 1))
			cp -a -- "$path" "$dir/files/$n"
			same "$dir/files/$n" "$path" || return 1
			say "$n $path"
		else
			say "- $path"
		fi
	done > "$dir/list"
}
# same A B: the same kind of file, mode, owner and content.
same() {
	[ "$(stat -c '%F %a %u %g' -- "$1" 2>/dev/null)" = "$(stat -c '%F %a %u %g' -- "$2" 2>/dev/null)" ] || return 1
	if [ -L "$1" ]; then [ "$(readlink -- "$1")" = "$(readlink -- "$2")" ]; else cmp -s -- "$1" "$2"; fi
}
# put_files makes every path what it was, and is true only when it is.
put_files() {
	bad=0
	while read -r n path; do
		if [ "$n" = - ]; then
			rm -f -- "$path"
			! { [ -e "$path" ] || [ -L "$path" ]; } || bad=1
			continue
		fi
		same "$dir/files/$n" "$path" && continue
		new=$path.ferrybox-$$
		if ! { cp -a --remove-destination -- "$dir/files/$n" "$new" && mv -f -- "$new" "$path"; }; then rm -f -- "$new"; fi
		same "$dir/files/$n" "$path" || bad=1
	done < "$dir/list"
	[ "$bad" = 0 ]
}

# ---- what runs: sshd and ufw

active() { [ "$(systemctl is-active "$1" 2>/dev/null)" = "$2" ]; }

ufw_on() { timeout 20 ufw status 2>/dev/null | grep -q '^Status: active'; }
policies() {
	for t in iptables ip6tables; do
		! command -v $t >/dev/null 2>&1 || $t -w 5 -S 2>/dev/null | sed -n "s/^-P /$t -w 5 -P /p"
	done
}
save_running() {
	case $kind in
	sshd) if active ssh.service active; then say on; else say off; fi ;;
	firewall)
		if ufw_on; then say on; else say off; fi
		policies > "$dir/policies"
		;;
	esac > "$dir/running"
}

# undo_sshd: files back, then sshd reads them. At boot sshd is not up yet, and
# reads them when it starts.
undo_sshd() {
	put_files || return 1
	if active ssh.service active || active ssh.service reloading; then
		timeout 30 systemctl reload ssh.service || timeout 30 systemctl restart ssh.service
	elif [ "$why" != reboot ] && [ "$(cat "$dir/running")" = on ]; then
		# It was up and is not: the change may have ended it.
		systemctl reset-failed ssh.service 2>/dev/null || :
		timeout 30 systemctl restart ssh.service
	fi
}
# undo_firewall: at boot ufw has loaded nothing yet, and reads the files when
# it starts. Otherwise the kernel's rules go back too. ufw writes its own files
# when it is switched, so they are put back again at the end.
undo_firewall() {
	if [ "$why" = reboot ] && ! active ufw.service active; then
		put_files
		return
	fi
	if [ "$(cat "$dir/running")" = on ]; then
		put_files || :
		if ufw_on; then timeout 30 ufw reload; else timeout 30 ufw --force enable; fi >/dev/null || return 1
	else
		! ufw_on || timeout 30 ufw disable >/dev/null || :
		# ufw says "inactive" from its files; its rules must be gone too. (It
		# leaves its chains, empty.)
		! iptables -w 5 -S 2>/dev/null | grep -q '^-A ufw-' || timeout 30 /lib/ufw/ufw-init force-stop >/dev/null || return 1
	fi
	while read -r t rest; do
		# shellcheck disable=SC2086  # the policy lines saved above
		$t $rest || return 1
	done < "$dir/policies"
	put_files
}

# undo WHY: everything back as it was. Needs the lock.
undo() {
	# A disk that is full must not stop this: the state is only a note here.
	case $state in putting_back | stuck) ;; *) why=$1 ;; esac
	write_state putting_back || :
	# Not under "set -e": each part is tried, and the result is checked.
	if "undo_$kind"; then
		while read -r _ path; do sync "$path" "${path%/*}" 2>/dev/null || :; done < "$dir/list"
		write_state put_back || return 1
		over
		return 0
	fi
	write_state stuck || :
	note "Putting the $kind settings back did not work yet."
	return 1
}
# over: the guard is final, so nothing has to watch any more. During a boot
# systemd is not told to read its units again; it will at the next change.
over() {
	systemctl stop "$watch.timer" 2>/dev/null || :
	rm -f "$boot_file" "/etc/systemd/system/multi-user.target.wants/$boot_unit"
	[ "$why" = reboot ] || systemctl daemon-reload || :
	rm -rf "$dir/files" "$dir/list" "$dir/running" "$dir/policies"
}

# start_watch SECONDS: systemd undoes the change then, and every 10 seconds
# after that if it does not work.
start_watch() {
	systemd-run --quiet --collect --unit="$watch" --description="ferrybox: undo the $kind change unless it is kept" \
		--on-active="$1" --timer-property=AccuracySec=500ms \
		--property=Restart=on-failure --property=RestartSec=10 --property=StartLimitIntervalSec=0 \
		/bin/sh "$root/guard.sh" timeout "$id"
	active "$watch.timer" active
}
enable_boot() {
	cat > "$boot_file" <<-END
		# Written by ferrybox (server setup) for a few seconds, while a change waits
		# for its proof. It removes itself.
		[Unit]
		Description=ferrybox: undo a change that was not kept before the reboot
		DefaultDependencies=no
		RequiresMountsFor=/var/lib/ferrybox /etc /usr
		After=local-fs.target systemd-remount-fs.service
		Before=network-pre.target ufw.service ssh.socket ssh.service shutdown.target
		Conflicts=shutdown.target

		[Service]
		Type=oneshot
		ExecStart=/bin/sh $root/guard.sh boot
		TimeoutStartSec=60

		[Install]
		WantedBy=multi-user.target
	END
	chmod 644 "$boot_file"
	systemctl daemon-reload
	systemctl --quiet enable "$boot_unit"
	[ "$(systemctl is-enabled "$boot_unit")" = enabled ] || return 1
	sync "$boot_file" /etc/systemd/system /etc/systemd/system/multi-user.target.wants
}

# prepare: everything that must stand before the change. Nothing has changed
# if it fails.
prepare() {
	rm -rf "$dir"
	mkdir "$dir"
	save_files || return 1
	save_running || return 1
	cp "$0" "$root/guard.sh.new" && mv -f "$root/guard.sh.new" "$root/guard.sh" || return 1
	find "$dir" -type f -exec sync {} + && sync "$root/guard.sh" "$root" "$dir/files" || return 1
	end=$(($(now) + secs))
	write_state changing - || return 1
	enable_boot || return 1
	start_watch "$secs" || return 1
}

[ "$(id -u)" = 0 ] || die "This must run as root."
cmd=${1:-}
[ "$cmd" = pending ] || [ "$cmd" = boot ] || use "${2:-}"

case $cmd in
state)
	read_state
	answer
	;;

pending)
	any_pending || exit 1
	answer
	;;

keep)
	read_state
	# Without the lock nothing is said to be kept: the timer may be at work.
	if is_pending && lock -w 60; then
		read_state
		if [ "$state" = waiting ]; then
			write_state kept
			over
		fi
	fi
	answer
	[ "$state" = kept ]
	;;

put-back)
	read_state
	if is_pending && lock -w 60; then
		read_state
		! is_pending || undo asked || :
	fi
	answer
	[ "$state" = put_back ]
	;;

timeout)
	# The change itself ends within 50 seconds. If its lock is still held
	# after another minute, undoing matters more than waiting.
	lock -w 60 || note "The change still runs; undoing it anyway."
	read_state
	! is_pending || undo 'time'
	;;

boot)
	[ -d "$root" ] || exit 0
	lock -w 20 || :
	if any_pending; then
		# Started by hand, not by a boot: the timer is still there.
		! watched || exit 0
		undo reboot || start_watch 10
	else
		why=reboot
		rm -f "$boot_file" "/etc/systemd/system/multi-user.target.wants/$boot_unit"
	fi
	;;

start)
	kind=${3:-} secs=${4:-}
	paths > /dev/null || die "The guard knows no change of this kind."
	printf '%s\n' "$secs" | grep -Eqx '[1-9][0-9]{0,2}' && [ "$secs" -ge 3 ] && [ "$secs" -le 600 ] ||
		die "The guard's time must be 3 to 600 seconds."
	shift 4
	[ $# -gt 0 ] || die "The guard got no change to make."
	mkdir -p "$root"
	chmod 700 "$root"
	lock -n || die "Another change to this server is being made. Nothing was changed."
	want=$id want_kind=$kind
	while any_pending; do
		if watched; then
			note "Another change waits to be kept or undone first. Nothing was changed."
			answer >&2
			exit 1
		fi
		# Cut short (a crash) before its timer ran, or after it.
		undo 'time' || die "An earlier change could not be undone. Nothing was changed."
	done
	use "$want"
	kind=$want_kind end=0 why=-
	if ! prepare; then
		over
		rm -rf "$dir"
		die "The guard could not be started. Nothing was changed."
	fi
	trap 'undo failed || :; answer; exit 1' HUP INT TERM
	# The change must end well before the timer: a late one could come after
	# the undoing. Its processes hold the lock (fd 9) as long as they live.
	if timeout -k 5 45 "$@"; then
		trap '' HUP INT TERM
		if write_state waiting; then
			answer
			exit 0
		fi
	fi
	trap '' HUP INT TERM
	undo failed || :
	note "The change did not work and was undone."
	answer
	exit 1
	;;

*) die "usage: guard.sh state|keep|put-back ID" ;;
esac
