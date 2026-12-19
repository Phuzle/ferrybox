#!/bin/sh
# A fake aws CLI for tests: sso login, list-accounts, list-account-roles,
# answering from the recorded JSON next to it, and sts get-caller-identity
# as the file $FAKE_STS says: ok (or no file), expired, fail, or
# "refresh <time>" (renews the cached token to expire then); with
# $FAKE_STS_GATE set, it first waits for that file. It also answers T-42's
# RDS, SSM and EC2 reads from testdata/rds, and makes a fake IAM token
# (carrying $FAKE_TOKEN) for rds generate-db-auth-token. The SSO token must
# come on stdin, never in arguments.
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
"sts get-caller-identity")
	[ "$3" = --profile ] || { echo "bad args: $*" >&2; exit 2; }
	if [ -n "$FAKE_STS_GATE" ]; then
		while [ ! -f "$FAKE_STS_GATE" ]; do sleep 0.05; done
	fi
	mode=ok
	[ -n "$FAKE_STS" ] && [ -f "$FAKE_STS" ] && mode=$(cat "$FAKE_STS")
	case "$mode" in
	expired)
		echo "Error when retrieving token from sso: Token has expired and refresh failed" >&2
		exit 255
		;;
	fail)
		echo "Could not connect to the endpoint URL: \"https://sts.amazonaws.com/\"" >&2
		exit 255
		;;
	"refresh "*)
		printf '{"startUrl":"x","region":"eu-west-1","accessToken":"%s","expiresAt":"%s"}' "$FAKE_TOKEN" "${mode#refresh }" > "$FAKE_CACHE"
		;;
	esac
	printf '{"UserId":"AROAEXAMPLE:me","Account":"111111111111","Arn":"arn:aws:sts::111111111111:assumed-role/Admin/me"}\n'
	;;
"rds describe-db-instances" | "rds describe-db-clusters" | "ssm describe-instance-information" | "ec2 describe-instances")
	# Answers from testdata/rds; $FAKE_RDS (a file) says "expired" to
	# answer as aws does with no sign-in, "slow" to take a second.
	mode=ok
	[ -n "$FAKE_RDS" ] && [ -f "$FAKE_RDS" ] && mode=$(cat "$FAKE_RDS")
	case " $* " in *" --profile "*) ;; *) echo "no --profile: $*" >&2; exit 2 ;; esac
	if [ "$mode" = expired ]; then
		echo "Error when retrieving token from sso: Token has expired and refresh failed" >&2
		exit 255
	fi
	[ "$mode" = slow ] && sleep 1
	if [ "$2" = describe-instances ]; then
		case "$3 $4" in "--filters Name=instance-id,Values=i-"*) ;; *) echo "bad filters: $*" >&2; exit 2 ;; esac
	fi
	cat "$FAKE_DIR/../rds/$2.json"
	;;
"rds generate-db-auth-token")
	shift 2
	host= port= user= region=eu-west-1
	while [ $# -gt 0 ]; do
		case "$1" in
		--hostname) host=$2; shift ;;
		--port) port=$2; shift ;;
		--username) user=$2; shift ;;
		--region) region=$2; shift ;;
		esac
		shift
	done
	[ -n "$host" ] && [ -n "$port" ] && [ -n "$user" ] || { echo "missing args" >&2; exit 2; }
	echo "$host:$port/?Action=connect&DBUser=$user&X-Amz-Algorithm=AWS4-HMAC-SHA256&X-Amz-Credential=ASIAFAKEKEY%2F20261219%2F$region%2Frds-db%2Faws4_request&X-Amz-Date=20261219T120000Z&X-Amz-Expires=900&X-Amz-SignedHeaders=host&X-Amz-Security-Token=$FAKE_TOKEN&X-Amz-Signature=0123abcd"
	;;
*)
	echo "unexpected: $*" >&2
	exit 2
	;;
esac
