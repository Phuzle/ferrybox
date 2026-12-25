#!/bin/sh
# Installs Node.js from NodeSource's repository and pm2 from npm.
here=$(dirname -- "$0")
. "$here/lib/common.sh"
. "$here/lib/apt.sh"
. "$here/values.sh"

pm2_version=7.1.4

if sh "$here/check.sh"; then exit 0; fi
major=$(node_major)
if [ -z "$major" ]; then
	# The fingerprint: NodeSource does not publish it. It is the key that its
	# install script (github.com/nodesource/distributions, scripts/deb/setup_24.x)
	# fetches from this address, on 2026-12-25.
	apt_repo nodesource https://deb.nodesource.com/gpgkey/nodesource-repo.gpg.key 6F71F525282841EEDAF851B42F59B5F99B1BE0B4 \
		"https://deb.nodesource.com/node_$version.x nodistro main"
	say "Installing Node.js $version"
	apt_install nodejs
	major=$(node_major)
	[ "$major" = "$version" ] || fail "apt installed Node.js ${major:-nothing} instead of $version."
elif [ "$major" != "$version" ]; then
	fail "Node.js $major is installed already, and your apps may need it. Choose $major, or remove it first."
fi
command -v npm >/dev/null 2>&1 || fail "Node.js is there, but npm is not."

if ! command -v pm2 >/dev/null 2>&1; then
	say "Installing pm2 $pm2_version"
	npm install --global --no-fund --no-audit --no-update-notifier --ignore-scripts "pm2@$pm2_version"
	command -v pm2 >/dev/null 2>&1 || fail "npm installed pm2, but not where the system finds programs."
fi

if ! starts; then
	home=$(getent passwd "$login" | cut -d: -f6)
	pm2 startup systemd -u "$login" --hp "$home" >/dev/null
	starts || fail "pm2 could not be set to start with the server."
fi
say "Node.js $(node --version) and pm2 $pm2_version are there${login:+; pm2 starts with the server for $login}."
