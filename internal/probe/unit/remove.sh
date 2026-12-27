need_root
lock
step stop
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
