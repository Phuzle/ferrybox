#!/bin/bash
# Sets up GitHub's Actions runner on a Mac that is also used for other things,
# so that ferrybox's macOS tests can run there (docs/ci-runner.md).
#
#   ./ci-runner-macos.sh            set it up (asks for your password and a registration token)
#   ./ci-runner-macos.sh --check    show whether the limits are in place; changes nothing
#   ./ci-runner-macos.sh --update   write the limits of this version again and restart the runner
#   ./ci-runner-macos.sh --remove   stop it and remove everything that it made
#
# The jobs run as an account of their own, ferrybox-ci. It has no password, no
# admin rights, no login Keychain and no way into your home folder. Run this
# from your own admin account, not with sudo.
set -euo pipefail
PATH=/usr/bin:/bin:/usr/sbin:/sbin
export PATH
cd / # the account cannot enter the folder that this was started in

repo=Phuzle/ferrybox
account=ferrybox-ci
home=/Users/$account
dir=$home/runner
label=dev.phuzle.ferrybox-ci
plist=/Library/LaunchDaemons/$label.plist
root_dir=/Library/ferrybox-ci # root's: jobs can't change it. No space: the runner can't start a hook with one
fence=$root_dir/only-main.sh
version=2.339.1
sum=7858ee3f0b31047857e4d2a5ab1858ac57dc585152033cc3c806434376826962

say() { printf '%s\n' "$*"; }
die() { printf 'ci-runner: %s\n' "$*" >&2; exit 1; }
exists() { dscl . -read "/Users/$account" UniqueID >/dev/null 2>&1; }
# as_ci runs a command as the account, with nothing of this shell's environment.
as_ci() { sudo -u "$account" env -i HOME="$home" USER="$account" LOGNAME="$account" PATH="$PATH" "$@"; }

# limits writes what only root can change, and starts the runner with it.
limits() {
	# The fence: the runner runs it before each job and ends the job if it fails.
	sudo mkdir -p "$root_dir"
	sudo tee "$fence" >/dev/null <<-END
		#!/bin/bash
		# Written by ferrybox's scripts/ci-runner-macos.sh. Only CI of a commit on main.
		if [ "\$GITHUB_REPOSITORY" = "$repo" ] && [ "\$GITHUB_EVENT_NAME" = push ] && [ "\$GITHUB_REF" = refs/heads/main ] &&
			[ "\$GITHUB_WORKFLOW_REF" = "$repo/.github/workflows/ci.yml@refs/heads/main" ]; then
			exit 0
		fi
		echo "This Mac takes only the CI jobs of pushes to main: not \$GITHUB_EVENT_NAME, \$GITHUB_REF, \$GITHUB_WORKFLOW_REF."
		exit 1
	END
	sudo tee "$plist" >/dev/null <<-END
		<?xml version="1.0" encoding="UTF-8"?>
		<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
		<plist version="1.0">
		<dict>
		<key>Label</key><string>$label</string>
		<key>UserName</key><string>$account</string>
		<key>GroupName</key><string>$account</string>
		<key>WorkingDirectory</key><string>$dir</string>
		<key>ProgramArguments</key><array><string>$dir/run.sh</string></array>
		<key>EnvironmentVariables</key>
		<dict>
		<key>HOME</key><string>$home</string>
		<key>USER</key><string>$account</string>
		<key>LOGNAME</key><string>$account</string>
		<key>PATH</key><string>$PATH</string>
		<key>LANG</key><string>en_US.UTF-8</string>
		<key>ACTIONS_RUNNER_HOOK_JOB_STARTED</key><string>$fence</string>
		</dict>
		<key>RunAtLoad</key><true/>
		<key>KeepAlive</key><true/>
		<key>Nice</key><integer>10</integer>
		<key>Umask</key><integer>63</integer>
		<key>StandardOutPath</key><string>$home/runner.log</string>
		<key>StandardErrorPath</key><string>$home/runner.log</string>
		</dict>
		</plist>
	END
	sudo chown -R root:wheel "$root_dir" "$plist"
	sudo chmod 755 "$root_dir" "$fence"
	sudo chmod 644 "$plist"
	plutil -lint -s "$plist"
	sudo launchctl bootout "system/$label" 2>/dev/null || :
	for _ in 1 2 3 4 5; do
		if sudo launchctl bootstrap system "$plist" 2>/dev/null; then break; fi
		sleep 2 # the one before is still ending
	done
	sudo launchctl print "system/$label" >/dev/null || die "macOS did not start the runner"
	# An earlier version of this script had the hook here.
	sudo rm -rf "/Library/Application Support/ferrybox-ci"
}

check() {
	local bad=0
	ok() { say "  ok    $1"; }
	no() { say "  WRONG $1"; bad=1; }
	exists || die "the account $account does not exist"
	if dseditgroup -o checkmember -m "$account" admin >/dev/null 2>&1; then no "it is an admin"; else ok "it is not an admin"; fi
	if as_ci sudo -n true 2>/dev/null; then no "it can use sudo"; else ok "it cannot use sudo"; fi
	if as_ci /bin/ls "$HOME" >/dev/null 2>&1; then no "it can look into $HOME"; else ok "it cannot look into $HOME"; fi
	if as_ci /bin/ls "$HOME/Library/Keychains" >/dev/null 2>&1; then no "it can see your Keychain's files"; else ok "it cannot see your Keychain's files"; fi
	if [ -e "$home/Library/Keychains/login.keychain-db" ]; then no "it has a login Keychain"; else ok "it has no login Keychain"; fi
	if as_ci test -w "$fence" || as_ci test -w "$root_dir" || as_ci test -w "$plist"; then no "it can change its own limits"; else ok "it cannot change its own limits"; fi
	if [ -x "$fence" ]; then
		if as_ci /bin/bash --noprofile --norc -e -o pipefail "$fence" >/dev/null 2>&1; then no "the hook lets any job in"; else ok "the hook refuses a job that is not from main"; fi
		if as_ci GITHUB_REPOSITORY="$repo" GITHUB_EVENT_NAME=push GITHUB_REF=refs/heads/main \
			GITHUB_WORKFLOW_REF="$repo/.github/workflows/ci.yml@refs/heads/main" \
			/bin/bash --noprofile --norc -e -o pipefail "$fence" >/dev/null 2>&1; then ok "the hook lets main's tests in"; else no "the hook refuses main's tests"; fi
	else
		no "the hook $fence is missing: run --update"
	fi
	if pgrep -u "$account" -f Runner.Listener >/dev/null; then ok "the runner runs as $account"; else no "the runner does not run as $account"; fi
	local others
	others=$(ps -axo user=,command= | awk -v me="$account" '/[R]unner\.Listener/ && $1 != me')
	if [ -n "$others" ]; then
		no "another runner runs on this Mac, as another account"
	else
		ok "no other runner runs on this Mac"
	fi
	return $bad
}

remove() {
	say "This stops the runner and deletes the account $account with its folder $home."
	read -r -p "Go on? [y/N] " yes
	[ "$yes" = y ] || die "nothing was changed"
	sudo launchctl bootout "system/$label" 2>/dev/null || :
	sudo rm -f "$plist"
	sudo pkill -KILL -u "$account" 2>/dev/null || :
	sudo rm -rf "$root_dir"
	if exists; then
		[ "$(dscl . -read "/Users/$account" NFSHomeDirectory | awk '{print $2}')" = "$home" ] || die "$account has another home: not deleted"
		sudo rm -rf "$home"
		sudo dscl . -delete "/Users/$account"
	fi
	sudo dscl . -delete "/Groups/$account" 2>/dev/null || :
	say "Removed. Delete it on GitHub too: https://github.com/$repo/settings/actions/runners"
}

[ "$(uname -s)-$(uname -m)" = Darwin-arm64 ] || die "this is for a Mac with Apple silicon"
[ "$(id -u)" != 0 ] || die "run this from your own account, without sudo"
case ${1:-} in
--check) check && exit 0 || exit 1 ;;
--update)
	exists || die "the account $account does not exist: run this without --update"
	say "This writes the hook and the launchd file again, and restarts the runner. A job that runs now is lost."
	read -r -p "Go on? [y/N] " yes
	[ "$yes" = y ] || die "nothing was changed"
	limits
	sleep 5
	check && exit 0 || exit 1
	;;
--remove) remove; exit 0 ;;
'') ;;
*) die "unknown option $1" ;;
esac

xcode-select -p >/dev/null 2>&1 || die "install Apple's command line tools first: xcode-select --install"
case $(xcode-select -p) in "$HOME"/*) die "Apple's tools are in your home folder, where the account can't use them" ;; esac
! pgrep -f Runner.Listener >/dev/null || die "a runner runs on this Mac already. Stop and remove that one first (docs/ci-runner.md)"
! exists || die "$account exists already. Use --check, or --remove to start again"

say "This will:"
say "  1. make the hidden account $account: no password, not an admin"
say "  2. close your home folder $HOME to other accounts (chmod go-rwx, on that folder only)"
say "  3. install the runner $version there, started by macOS, also when nobody is logged in"
say "  4. let it take jobs only from pushes to main of $repo"
read -r -p "Go on? [y/N] " yes
[ "$yes" = y ] || die "nothing was changed"
say
say "Open https://github.com/$repo/settings/actions/runners/new and copy only the token"
say "after --token. It works once, for an hour."
read -r -s -p "Token (not shown): " token
say
[ -n "$token" ] || die "no token: nothing was changed"
sudo -v

# The account. '*' matches no password, so nobody can log in as it.
id=450
taken=$(dscl . -list /Users UniqueID | awk '{print $2}'; dscl . -list /Groups PrimaryGroupID | awk '{print $2}')
while grep -qx "$id" <<<"$taken"; do
	id=$((id + 1))
done
[ "$id" -lt 500 ] || die "no free account number below 500"
sudo dscl . -create "/Groups/$account"
sudo dscl . -create "/Groups/$account" PrimaryGroupID "$id"
sudo dscl . -create "/Users/$account"
sudo dscl . -create "/Users/$account" UniqueID "$id"
sudo dscl . -create "/Users/$account" PrimaryGroupID "$id" # not staff, which home folders are open to
sudo dscl . -create "/Users/$account" RealName "ferrybox CI"
sudo dscl . -create "/Users/$account" NFSHomeDirectory "$home"
sudo dscl . -create "/Users/$account" UserShell /bin/bash
sudo dscl . -create "/Users/$account" IsHidden 1
sudo dscl . -create "/Users/$account" Password '*'
sudo mkdir -m 700 "$home"
sudo mkdir "$dir"
sudo chown -R "$account:$account" "$home"

chmod go-rwx "$HOME"
for other in /Users/*; do
	case $other in /Users/Shared | "$home" | "$HOME") continue ;; esac
	! as_ci /bin/ls "$other" >/dev/null 2>&1 || say "Note: $other is open to other accounts. Its owner can close it: chmod go-rwx $other"
done

# The runner, checked against the sum that GitHub published.
as_ci curl -fsSL -o "$home/runner.tar.gz" "https://github.com/actions/runner/releases/download/v$version/actions-runner-osx-arm64-$version.tar.gz"
got=$(as_ci shasum -a 256 "$home/runner.tar.gz")
[ "${got%% *}" = "$sum" ] || die "the download is not the runner that GitHub published. Run --remove"
as_ci tar -xzf "$home/runner.tar.gz" -C "$dir"
as_ci rm "$home/runner.tar.gz"
# The token goes in on stdin: arguments can be read by every account.
# shellcheck disable=SC2016 # for the inner shell
as_ci bash -c 'read -r ACTIONS_RUNNER_INPUT_TOKEN; export ACTIONS_RUNNER_INPUT_TOKEN; cd "$1" && ./config.sh --unattended --url "$2" --name "$3" --labels ferrybox-ci --work _work </dev/null' \
	- "$dir" "https://github.com/$repo" "ferrybox-ci-$(scutil --get LocalHostName)" <<<"$token"
unset token

limits

sleep 5
say
say "Set up. What the account can reach:"
check
