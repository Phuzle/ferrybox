#!/bin/sh
# Makes /swapfile and turns it on, now and at every start.
here=$(dirname -- "$0")
. "$here/lib/common.sh"

if sh "$here/check.sh"; then exit 0; fi
size=${FB_SIZE:-}
matches "$size" '[1-9][0-9]{0,4}[MG]' || fail "The size must be a number with M or G, such as 2G."
case $size in *G) mb=$((${size%G} * 1024)) ;; *) mb=${size%M} ;; esac
{ [ "$mb" -ge 256 ] && [ "$mb" -le 65536 ]; } || fail "The size must be 256M to 64G."
! systemd-detect-virt --quiet --container || fail "This server is a container, whose swap is set by its host."
case $(findmnt -n -o FSTYPE -T /) in
btrfs | zfs) fail "A swap file needs special care on this server's file system. Leave the swap step out and make it by hand." ;;
esac

file=/swapfile
new=$file.ferrybox
[ ! -L "$file" ] || fail "$file is a link. Nothing was changed."
if [ -e "$file" ]; then
	[ "$(blkid -p -o value -s TYPE "$file" 2>/dev/null)" = swap ] ||
		fail "There is a file $file that is no swap. Nothing was changed."
	say "Using the $file that is there."
else
	free=$(df -Pm / | awk 'NR == 2 { print $4 }')
	[ "$free" -ge $((mb + 1024)) ] || fail "The disk has $free MB free; a swap file of $mb MB would leave less than 1 GB."
	say "Writing a swap file of $mb MB"
	rm -f "$new"
	trap 'rm -f "$new"' EXIT
	(umask 077 && : > "$new")
	# Written in full: a file with holes is refused as swap.
	fallocate -l "${mb}M" "$new" 2>/dev/null || dd if=/dev/zero of="$new" bs=1M count="$mb" status=none
	mkswap "$new" >/dev/null
	mv "$new" "$file"
	trap - EXIT
fi
chown root:root "$file"
chmod 600 "$file"
swapon "$file" || fail "The system does not accept $file as swap (see above)."
if ! awk '$1 == "/swapfile" && $3 == "swap" { found = 1 } END { exit !found }' /etc/fstab; then
	[ ! -s /etc/fstab ] || [ "$(tail -c 1 /etc/fstab | wc -l)" -gt 0 ] || echo >> /etc/fstab
	echo "/swapfile none swap sw 0 0" >> /etc/fstab
fi
say "The swap file is on."
