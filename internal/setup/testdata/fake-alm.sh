#!/bin/sh
# A stand-in for alm proxy in tests: links in $FAKE_ALM/links (host source
# target per line), and every call's arguments in $FAKE_ALM/calls, each in
# <>. Like alm 0.9, adding a link replaces one of the same name.
# $FAKE_ALM/fail makes adding a link save it and then fail, as when the user
# cancels the password dialog; $FAKE_ALM/garbage breaks ls --json.
links=$FAKE_ALM/links
touch "$links"
for a in "$@"; do printf '<%s>' "$a"; done >>"$FAKE_ALM/calls"
echo >>"$FAKE_ALM/calls"
[ "$1" = proxy ] || exit 2
shift
case "$1" in
ls)
	[ -e "$FAKE_ALM/garbage" ] && { echo "URL SOURCE TARGET"; exit 0; }
	sep=
	echo '['
	while read -r host source target; do
		printf '%s{"host":"%s","source":"%s","target":"%s","url":"https://%s","status":"down"}\n' "$sep" "$host" "$source" "$target" "$host"
		sep=,
	done <"$links"
	echo ']'
	;;
rm)
	grep -v "^$2 " "$links" >"$links.new"
	mv "$links.new" "$links"
	echo "unlinked $2"
	;;
--source=port)
	grep -v "^$3 " "$links" >"$links.new"
	echo "$3 port ${2#:}" >>"$links.new"
	mv "$links.new" "$links"
	[ -e "$FAKE_ALM/fail" ] && { echo "couldn't trust the certificate" >&2; exit 1; }
	echo "https://$3 -> port ${2#:}"
	;;
*) exit 2 ;;
esac
