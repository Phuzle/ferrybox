#!/bin/sh
# Adds a user, a key and sudo. A user that is there keeps everything they have.
here=$(dirname -- "$0")
. "$here/lib/common.sh"
. "$here/lib/apt.sh"
. "$here/values.sh"

command -v ssh-keygen >/dev/null 2>&1 || fail "There is no OpenSSH here (ssh-keygen)."
printf '%s\n' "$key" | ssh-keygen -l -f - >/dev/null 2>&1 || fail "ssh-keygen does not accept this public key."
need sudo

if [ -z "$entry" ]; then
	! getent group "$name" >/dev/null || fail "There is a group called $name already, but no such user. Choose another name."
	useradd --create-home --user-group --shell /bin/bash "$name"
	# "*": no password, and not locked either (sshd without PAM refuses a locked account).
	usermod --password '*' "$name"
	say "Added the user $name."
else
	can_log_in || fail "$name is there, but has no shell to log in with. Choose another name."
	say "The user $name is there already."
fi

case $(find_key) in
yes) say "The key is there already." ;;
options) fail "The key is in $name's authorized_keys already, on a line with limits (such as from= or command=). ferrybox does not change that line." ;;
*)
	# As the user: this folder is theirs, and may hold links.
	# shellcheck disable=SC2016  # expands in the user's shell
	printf '%s\n' "$key" | as_user sh -c '
		set -eu
		umask 077
		cd "$1"
		mkdir -p .ssh
		f=.ssh/authorized_keys
		if [ -s "$f" ] && [ "$(tail -c 1 "$f" | wc -l)" -eq 0 ]; then echo >> "$f"; fi
		cat >> "$f"' sh "$(home)"
	[ "$(find_key)" = yes ] || fail "The key could not be added to $name's authorized_keys."
	say "Added the key."
	;;
esac

if sudo_free; then
	say "$name can use sudo without a password already."
else
	file=/etc/sudoers.d/90-ferrybox-$name
	new=$(mktemp)
	trap 'rm -f "$new"' EXIT
	printf '# Written by ferrybox (server setup): this account has no password to ask for.\n%s ALL=(ALL:ALL) NOPASSWD: ALL\n' "$name" > "$new"
	visudo -c -q -f "$new" || fail "visudo does not accept the new rule."
	# Under a name that sudo skips (it has a dot) until it is complete.
	install -m 0440 "$new" "$file.new"
	mv -f "$file.new" "$file"
	if ! visudo -c -q; then
		rm -f "$file"
		fail "sudo's settings are not valid (visudo -c), so the new rule was removed again."
	fi
	if ! sudo_free; then
		rm -f "$file"
		fail "Another rule in /etc/sudoers or /etc/sudoers.d still asks $name for a password, so the new rule was removed again."
	fi
	say "$name can use sudo without a password."
fi
