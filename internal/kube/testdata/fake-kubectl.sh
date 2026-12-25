#!/bin/sh
# A fake kubectl for tests. The kubeconfig ($KUBECONFIG, its first file) is
# JSON, which kubectl reads too, so "config view -o json" prints it as it
# is, "config use-context" rewrites its current-context line, and
# "config delete-*" drops the entry's line.
#
#   get --raw=/readyz   answers as $FAKE_READY_DIR/<context, / and : as _>
#                       says: ok (or no file), fail, expired (aws signed
#                       out), slow (1 s, then ok)
#   port-forward        prints "Forwarding from 127.0.0.1:L -> R" and stays
#                       up; $FAKE_PF (a file) says otherwise: expired (aws
#                       signed out), fail (no such service)
#
# Every call is logged to $FAKE_LOG.
[ -n "$FAKE_LOG" ] && echo "$*" >> "$FAKE_LOG"
cfg=${KUBECONFIG%%:*}
ctx=
for a in "$@"; do
	case "$a" in --context=*) ctx=${a#--context=} ;; esac
done
case "$1 $2" in
"config view")
	[ -f "$cfg" ] || { echo '{"kind":"Config","apiVersion":"v1","clusters":null,"users":null,"contexts":null,"current-context":""}'; exit 0; }
	cat "$cfg"
	exit 0
	;;
"config use-context")
	grep -q "\"name\": \"$3\"" "$cfg" || { echo "error: no context exists with the name: \"$3\"" >&2; exit 1; }
	sed "s|\"current-context\": \"[^\"]*\"|\"current-context\": \"$3\"|" "$cfg" > "$cfg.tmp" && mv "$cfg.tmp" "$cfg"
	echo "Switched to context \"$3\"."
	exit 0
	;;
"config delete-context" | "config delete-cluster" | "config delete-user")
	[ "$3" = -- ] || { echo "error: no --" >&2; exit 1; }
	# The entry's line in its section, and the comma before a section's end.
	awk -v sec="\"${2#delete-}s\": [" -v name="{\"name\": \"$4\"," '
		index($0, "\": [") { in_sec = index($0, sec) }
		in_sec && index($0, name) { next }
		/^  \]/ { sub(/,$/, "", prev) }
		NR > 1 { print prev }
		{ prev = $0 }
		END { print prev }' "$cfg" > "$cfg.tmp" && mv "$cfg.tmp" "$cfg"
	exit 0
	;;
"config unset")
	sed 's|"current-context": "[^"]*"|"current-context": ""|' "$cfg" > "$cfg.tmp" && mv "$cfg.tmp" "$cfg"
	exit 0
	;;
esac
case " $* " in
*" get --raw=/readyz "*)
	mode=ok
	f="$FAKE_READY_DIR/$(echo "$ctx" | tr '/:' '__')"
	[ -n "$FAKE_READY_DIR" ] && [ -f "$f" ] && mode=$(cat "$f")
	case "$mode" in
	ok) echo ok ;;
	slow) sleep 1; echo ok ;;
	expired)
		echo "Error when retrieving token from sso: Token has expired and refresh failed" >&2
		echo "Unable to connect to the server: getting credentials: exec: executable aws failed with exit code 255" >&2
		exit 1
		;;
	*)
		echo "Unable to connect to the server: dial tcp 10.0.0.1:443: i/o timeout" >&2
		exit 1
		;;
	esac
	exit 0
	;;
*" port-forward "*)
	mode=ok
	[ -n "$FAKE_PF" ] && [ -f "$FAKE_PF" ] && mode=$(cat "$FAKE_PF")
	last=
	for a in "$@"; do last=$a; done
	case "$mode" in
	expired)
		echo "Error loading SSO Token: Token for my-sso does not exist" >&2
		echo "error: You must be logged in to the server (the server has asked for the client to provide credentials)" >&2
		exit 1
		;;
	fail)
		echo "Error from server (NotFound): services \"web\" not found" >&2
		exit 1
		;;
	esac
	echo "Forwarding from 127.0.0.1:${last%%:*} -> ${last#*:}"
	echo "Forwarding from [::1]:${last%%:*} -> ${last#*:}"
	trap 'exit 0' TERM INT
	while :; do sleep 0.1; done
	;;
esac
echo "fake kubectl: unexpected: $*" >&2
exit 2
