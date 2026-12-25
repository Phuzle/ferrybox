#!/bin/sh
# Sets the server's time zone.
here=$(dirname -- "$0")
. "$here/lib/common.sh"
. "$here/lib/apt.sh"
. "$here/values.sh"

need tzdata
[ -f "$zone_file" ] && [ "$(head -c 4 "$zone_file")" = TZif ] || fail "This server knows no time zone $zone."
if [ "$(now_zone)" != "$zone" ]; then
	ln -sfn "$zone_file" /etc/localtime.ferrybox
	mv -fT /etc/localtime.ferrybox /etc/localtime
	# cron goes by the zone it started with.
	systemctl try-restart cron.service 2>/dev/null || :
fi
same_name || echo "$zone" > /etc/timezone
say "The time zone is $zone. It is now $(date '+%Y-%m-%d %H:%M')."
