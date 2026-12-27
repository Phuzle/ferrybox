need_root
lock
step stop
# A ferrybox that leaves takes only what is its own, as long as another one is
# there. The probe forgets it at its next look.
if [ -n "$seat" ]; then
	case $seat in *[!0-9a-f]*) say "The seat's name is not one." >&2; exit 1 ;; esac
	rm -rf "/var/lib/ferrybox-probe/seats/${seat:?}"
	if [ -n "$shared" ]; then
		rm -f /var/lib/ferrybox-probe/inbox/config /var/lib/ferrybox-probe/data/config
	fi
	others=
	for d in /var/lib/ferrybox-probe/seats/*; do
		if [ -d "$d" ]; then others=1; fi
	done
	if [ -e /var/lib/ferrybox-probe/inbox/config ]; then others=1; fi
	if [ -n "$others" ]; then
		step stays
		# It has the settings in mind, until it starts anew.
		if [ -n "$shared" ]; then quietly systemctl try-restart ferrybox-probe.service || :; fi
		exit 0
	fi
fi
quietly systemctl disable --now ferrybox-health.timer || :
quietly systemctl disable --now ferrybox-probe.service || :
step remove
everything_away
left=
for f in /usr/local/bin/ferrybox-probe /etc/systemd/system/ferrybox-probe.service /etc/systemd/system/ferrybox-health.service \
	/etc/systemd/system/ferrybox-health.timer /var/lib/ferrybox-probe /etc/ferrybox-probe; do
	[ ! -e "$f" ] || left="$left $f"
done
if quietly getent passwd ferrybox-probe; then left="$left (the user ferrybox-probe)"; fi
rm -f /run/ferrybox-probe.lock
[ -z "$left" ] || { say "Some of it could not be removed:$left" >&2; exit 1; }
