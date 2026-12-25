# shellcheck shell=sh
# Used by check.sh and install.sh, after lib/common.sh.

name=${FB_NAME:-}
key=${FB_PUBLIC_KEY:-}
matches "$name" '[a-z][a-z0-9_-]{0,30}' || fail "The user name must be small letters, digits, - and _, and start with a letter."
[ "$name" != root ] || fail "The user must not be root."
matches "$key" '(ssh-ed25519|ssh-rsa|ecdsa-sha2-nistp(256|384|521)|sk-ssh-ed25519@openssh\.com|sk-ecdsa-sha2-nistp256@openssh\.com) [A-Za-z0-9+/]{40,}={0,3}( [A-Za-z0-9@._+:/() -]{0,200})?' ||
	fail "This is not a public key line (type, key, and a comment of plain letters)."
key_type=${key%% *}
key_blob=${key#* }
key_blob=${key_blob%% *}

entry=$(getent passwd "$name") || entry=
if [ -n "$entry" ]; then
	uid=$(id -u "$name")
	{ [ "$uid" -ge 1000 ] && [ "$uid" -lt 60000 ]; } || fail "$name is a user of the system itself. Choose another name."
fi

as_user() { runuser -u "$name" -- "$@"; }

# find_key prints how the key stands in the user's authorized_keys: "yes",
# "options" (a line of someone's that limits it), or "no". It reads as the
# user, whose folder this is.
find_key() {
	# shellcheck disable=SC2016  # expands in the user's shell
	as_user sh -c 'cat "$1/.ssh/authorized_keys" 2>/dev/null || :' sh "$(home)" |
		awk -v t="$key_type" -v b="$key_blob" '
			/^[ \t]*#/ { next }
			$1 == t && $2 == b { found = "yes"; exit }
			{ for (i = 2; i <= NF; i++) if ($i == b) found = "options" }
			END { print found ? found : "no" }'
}
home() { getent passwd "$name" | cut -d: -f6; }
# sudo_free: sudo works, and asks for nothing (-k: without help from an earlier password).
sudo_free() { command -v sudo >/dev/null 2>&1 && as_user sudo -k -n true 2>/dev/null; }
can_log_in() { case $(getent passwd "$name" | cut -d: -f7) in */nologin | */false | '') return 1 ;; esac; }
