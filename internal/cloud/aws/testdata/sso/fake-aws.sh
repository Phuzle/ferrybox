#!/bin/sh
# A fake aws CLI for tests: sso login, list-accounts, list-account-roles,
# answering from the recorded JSON next to it. The token must come on
# stdin, never in arguments.
echo "$*" >> "$FAKE_LOG"
for a in "$@"; do
	case "$a" in *"$FAKE_TOKEN"*) echo "token in argv" >&2; exit 99 ;; esac
done
case "$1 $2" in
"sso login")
	[ "$3 $4" = "--sso-session corp" ] || { echo "bad login args: $*" >&2; exit 2; }
	mkdir -p "$HOME/.aws/sso/cache"
	printf '{"startUrl":"x","region":"eu-west-1","accessToken":"%s","expiresAt":"%s"}' "$FAKE_TOKEN" "$FAKE_EXPIRES" > "$FAKE_CACHE"
	echo "Attempting to open your browser. Code: ABCD-EFGH"
	;;
"sso list-accounts" | "sso list-account-roles")
	[ "$3 $4 $5 $6" = "--region eu-west-1 --cli-input-json file:///dev/stdin" ] || { echo "bad args: $*" >&2; exit 2; }
	in=$(cat)
	case "$in" in
	*"\"accessToken\":\"$FAKE_TOKEN\""*) ;;
	*) echo "An error occurred (UnauthorizedException) when calling the $2 operation: input was $in" >&2; exit 254 ;;
	esac
	if [ "$2" = list-accounts ]; then
		cat "$FAKE_DIR/list-accounts.json"
	else
		acct=$(echo "$in" | sed 's/.*"accountId":"\([0-9]*\)".*/\1/')
		cat "$FAKE_DIR/roles-$acct.json"
	fi
	;;
*)
	echo "unexpected: $*" >&2
	exit 2
	;;
esac
