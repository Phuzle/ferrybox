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
		cat "${FAKE_ACCOUNTS_FILE:-$FAKE_DIR/list-accounts.json}"
	else
		acct=$(echo "$in" | sed 's/.*"accountId":"\([0-9]*\)".*/\1/')
		# FAKE_THROTTLE_FILE holds how many more calls for account
		# $FAKE_THROTTLE_ACCOUNT are throttled.
		if [ "$acct" = "$FAKE_THROTTLE_ACCOUNT" ] && [ -n "$FAKE_THROTTLE_FILE" ]; then
			n=$(cat "$FAKE_THROTTLE_FILE")
			if [ "$n" -gt 0 ]; then
				echo $((n - 1)) > "$FAKE_THROTTLE_FILE"
				echo "An error occurred (TooManyRequestsException) when calling the ListAccountRoles operation: Rate exceeded" >&2
				exit 254
			fi
		fi
		if [ -f "$FAKE_DIR/roles-$acct.json" ]; then cat "$FAKE_DIR/roles-$acct.json"; else echo '{"roleList": []}'; fi
	fi
	;;
*)
	echo "unexpected: $*" >&2
	exit 2
	;;
esac
