said=
fail() {
	say "$*" >&2
	said=1
	exit 1
}

# The new program and what is needed to go back are here, on the same file
# system as the program, so that moving it is one step.
work=/usr/local/bin/.ferrybox-probe-new
units=/etc/systemd/system

# undo is what happens when anything goes wrong, or somebody stops this: the
# older probe is back, or nothing is there.
undo() {
	code=$?
	trap - EXIT HUP INT TERM
	set +e
	[ "$code" != 0 ] || code=1
	if [ -e "$work/old/no-seat" ]; then rm -rf "/var/lib/ferrybox-probe/seats/${seat:?}"; fi
	if [ -e "$work/old/inbox-config" ]; then mv -f "$work/old/inbox-config" /var/lib/ferrybox-probe/inbox/config; fi
	if [ -e "$work/old/data-config" ]; then mv -f "$work/old/data-config" /var/lib/ferrybox-probe/data/config; fi
	if [ -e "$work/old/program" ]; then
		quietly systemctl stop ferrybox-health.timer ferrybox-probe.service
		mv -f "$work/old/program" /usr/local/bin/ferrybox-probe
		mv -f "$work/old/ferrybox-probe.service" "$units/ferrybox-probe.service"
		if [ -e "$work/old/ferrybox-health.timer" ]; then
			mv -f "$work/old/ferrybox-health.service" "$work/old/ferrybox-health.timer" "$units/"
		else
			quietly systemctl disable ferrybox-health.timer
			rm -f /etc/systemd/system/ferrybox-health.service /etc/systemd/system/ferrybox-health.timer
		fi
		systemctl daemon-reload
		if [ -e "$work/old/running" ]; then quietly systemctl restart ferrybox-probe.service; fi
		if [ -e "$units/ferrybox-health.timer" ]; then
			quietly systemctl enable ferrybox-health.timer
			quietly systemctl restart ferrybox-health.timer
		fi
	elif [ -e "$work/old/none" ]; then
		everything_away
		rm -f /run/ferrybox-probe.lock
	fi
	rm -rf /usr/local/bin/.ferrybox-probe-new
	rm -f /run/ferrybox-probe.key
	[ -n "$said" ] || say "The installation stopped half-way. The server is as it was before." >&2
	exit "$code"
}

need_root
[ -d /run/systemd/system ] || fail "This server does not run systemd."
[ -f /sys/fs/cgroup/cgroup.controllers ] || fail "This server's system is too old: it has no cgroups of version 2."
case $seat in *[!0-9a-f]*) fail "The seat's name is not one." ;; esac
if [ -z "$keep" ]; then
	case $dir in /*) ;; *) fail "The upload folder is no path." ;; esac
	case $sum in *[!0-9a-f]* | "") fail "The program's sum is not one." ;; esac
fi
ssh_uid=$(id -u -- "$ssh_user" 2>/dev/null) || fail "There is no user $ssh_user on this server."
[ -n "$keep" ] || [ -f "$dir/ferrybox-probe.gz" ] || fail "The program did not arrive on the server."
lock
if [ -n "$keep" ]; then
	[ -e /usr/local/bin/ferrybox-probe ] && [ -e "$units/ferrybox-probe.service" ] || fail "The probe is not on this server any more. Try again."
fi
if [ -n "$seat" ]; then
	others=0
	for d in /var/lib/ferrybox-probe/seats/*; do
		if [ -d "$d" ] && [ "$d" != "/var/lib/ferrybox-probe/seats/$seat" ]; then others=$((others + 1)); fi
	done
	[ "$others" -lt "$most_seats" ] || fail "$others other ferryboxes monitor this server already, and there cannot be more. Take it off for everybody, then begin anew."
fi

step copy
free=$(df -Pk /var/lib | awk 'NR == 2 { print $4 }')
[ "$free" -ge 40000 ] || fail "The disk is too full: /var/lib has $((free / 1024)) MB left, and the probe needs 40 MB to begin."
mkdir -p /usr/local/bin
rm -rf /usr/local/bin/.ferrybox-probe-new
mkdir -m 0700 "$work"
trap undo EXIT
trap 'exit 1' HUP INT TERM
mkdir "$work/old"
if [ -z "$keep" ]; then
	# Checked here, where nobody but root can change it any more.
	head -c 30000000 "$dir/ferrybox-probe.gz" > "$work/program.gz"
	got=$(sha256sum "$work/program.gz")
	[ "${got%% *}" = "$sum" ] || fail "The program that arrived is not the one that ferrybox sent. Nothing was changed."
	gzip -dc "$work/program.gz" > "$work/program"
	chmod 0755 "$work/program"
	quietly "$work/program" version || fail "The program does not run on this server."
fi

# What is there now, for undo.
if [ -e /usr/local/bin/ferrybox-probe ] && [ -e "$units/ferrybox-probe.service" ]; then
	cp -p "$units/ferrybox-probe.service" "$work/old/"
	if [ -e "$units/ferrybox-health.timer" ] && [ -e "$units/ferrybox-health.service" ]; then
		cp -p "$units/ferrybox-health.service" "$units/ferrybox-health.timer" "$work/old/"
	fi
	if quietly systemctl is-active ferrybox-probe.service; then : > "$work/old/running"; fi
	cp -p /usr/local/bin/ferrybox-probe "$work/old/part"
	mv "$work/old/part" "$work/old/program"
else
	: > "$work/old/none"
fi

step user
if ! quietly getent passwd ferrybox-probe; then
	if quietly getent group ferrybox-probe; then set -- --gid ferrybox-probe; else set -- --user-group; fi
	quietly useradd --system "$@" --no-create-home --home-dir /nonexistent --shell /usr/sbin/nologin \
		--comment "ferrybox monitoring" ferrybox-probe || fail "The user ferrybox-probe could not be made."
fi
# The folder around is root's, so that neither the probe nor the ssh user can
# put anything else in the place of the other's.
for d in /var/lib/ferrybox-probe /var/lib/ferrybox-probe/data /var/lib/ferrybox-probe/seats /etc/ferrybox-probe; do
	[ ! -L "$d" ] || fail "$d is a link. Nothing was changed."
	mkdir -p "$d"
done
chown root:root /var/lib/ferrybox-probe /var/lib/ferrybox-probe/seats
chmod 0755 /var/lib/ferrybox-probe /var/lib/ferrybox-probe/seats
chown ferrybox-probe:ferrybox-probe /var/lib/ferrybox-probe/data
chmod 0755 /var/lib/ferrybox-probe/data
retire() {
	if [ -e /var/lib/ferrybox-probe/inbox/config ]; then mv -f /var/lib/ferrybox-probe/inbox/config "$work/old/inbox-config"; fi
	if [ -e /var/lib/ferrybox-probe/data/config ]; then mv -f /var/lib/ferrybox-probe/data/config "$work/old/data-config"; fi
}
inbox=/var/lib/ferrybox-probe/inbox
if [ -n "$seat" ]; then
	inbox=/var/lib/ferrybox-probe/seats/$seat
	[ -d "$inbox" ] || : > "$work/old/no-seat"
fi
[ ! -L "$inbox" ] || fail "$inbox is a link. Nothing was changed."
mkdir -p "$inbox"
chown "$ssh_uid:ferrybox-probe" "$inbox"
chmod 2750 "$inbox"

if [ -z "$keep" ]; then
	chown root:root /etc/ferrybox-probe
	chmod 0700 /etc/ferrybox-probe
	# The key stays when there is one. In plain it is only in memory (/run), unless
	# this system cannot give a service an encrypted one: systemd before 250, and
	# some containers.
	key=/etc/ferrybox-probe/key
	plain=/run/ferrybox-probe.key
	rm -f /run/ferrybox-probe.key
	umask 077
	quietly systemd-creds decrypt --name=key "$key.cred" "$plain" || rm -f /run/ferrybox-probe.key
	if [ ! -s "$plain" ] && [ -s "$key" ]; then cat "$key" > "$plain"; fi
	[ -s "$plain" ] || "$work/program" key > "$plain" || fail "The probe could not make its key."
	gets_it() {
		quietly systemd-run --quiet --wait --collect -p User=ferrybox-probe -p "LoadCredentialEncrypted=key:$1" /usr/bin/test -s '${CREDENTIALS_DIRECTORY}/key'
	}
	rm -f /etc/ferrybox-probe/key.new
	# systemd makes /var/lib/systemd/credential.secret for this when there is none.
	# remove.sh leaves it: other services may have encrypted something with it since.
	if quietly systemd-creds encrypt --with-key=host --name=key "$plain" "$key.new" && gets_it "$key.new"; then
		mv -f "$key.new" "$key.cred"
		rm -f /etc/ferrybox-probe/key
		key_line="LoadCredentialEncrypted=key:$key.cred"
	else
		cat "$plain" > "$key.new"
		chown root:ferrybox-probe "$key.new" /etc/ferrybox-probe
		chmod 0640 "$key.new"
		chmod 0750 /etc/ferrybox-probe
		mv -f "$key.new" "$key"
		rm -f /etc/ferrybox-probe/key.cred
		key_line="# This system cannot encrypt the key: it is in $key, for the probe alone."
	fi
	rm -f /run/ferrybox-probe.key
	umask 022
	# A disk that is mounted at /home can only be measured when /home can be seen.
	home_line="ProtectHome=yes"
	if awk '$2 ~ /^\/(home|root)(\/|$)/ { found = 1 } END { exit !found }' /proc/self/mounts; then
		home_line="ProtectHome=read-only"
	fi

	step start
	quietly systemctl stop ferrybox-health.timer ferrybox-probe.service || :
	# The settings of a ferrybox without a seat are most likely those of this one,
	# from before it had one. If they are not, the other one leaves them here again
	# at its next visit.
	if [ -n "$seat" ]; then
		retire
	fi
	mv -f "$work/program" /usr/local/bin/ferrybox-probe
	printf '%s' "$service" | sed -e "s|^KEY_LINE\$|$key_line|" -e "s|^HOME_LINE\$|$home_line|" > "$work/unit"
	chmod 0644 "$work/unit"
	mv -f "$work/unit" "$units/ferrybox-probe.service"
else
	step start
	# These are its own, from when it had no seat here.
	if [ -n "$shared" ]; then
		quietly systemctl stop ferrybox-probe.service || :
		retire
	fi
fi

if [ -n "$health" ] && [ -n "$keep" ] && [ -e "$units/ferrybox-health.timer" ]; then
	: # as it is: it can be a newer one
elif [ -n "$health" ]; then
	printf '%s' "$health_service" > "$units/ferrybox-health.service"
	printf '%s' "$health_timer" > "$units/ferrybox-health.timer"
else
	quietly systemctl disable ferrybox-health.timer || :
	rm -f /etc/systemd/system/ferrybox-health.service /etc/systemd/system/ferrybox-health.timer
	rm -rf /run/ferrybox-health
fi
systemctl daemon-reload
quietly systemctl reset-failed ferrybox-probe.service || :

why() {
	# The probe's own last words, if it had any.
	journalctl -u ferrybox-probe.service -n 30 -o cat --no-pager 2>/dev/null | sed -n 's/^ferrybox-probe: /It said: /p' | tail -n 1
}
# It is started when it says so itself, after its first look at the server.
quietly systemctl start ferrybox-probe.service || fail "The probe does not start on this server. $(why)"
/usr/local/bin/ferrybox-probe read -since 9999999999 2>/dev/null | grep -q '"end"' || fail "The probe runs, but its figures cannot be read. $(why)"
quietly systemctl enable ferrybox-probe.service || fail "systemd does not take the probe's service."
if [ -n "$health" ]; then
	quietly systemctl enable ferrybox-health.timer && quietly systemctl restart ferrybox-health.timer &&
		quietly systemctl start ferrybox-health.service || fail "The part that asks Docker does not start."
fi
sleep 2
quietly systemctl is-active ferrybox-probe.service || fail "The probe ended right after its start. $(why)"

trap - EXIT HUP INT TERM
rm -rf /usr/local/bin/.ferrybox-probe-new
