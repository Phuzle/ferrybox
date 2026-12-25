#!/bin/sh
# Installs Caddy from its own repository, as https://caddyserver.com/docs/install
# describes.
here=$(dirname -- "$0")
. "$here/lib/common.sh"
. "$here/lib/apt.sh"

if sh "$here/check.sh"; then exit 0; fi
if ! command -v caddy >/dev/null 2>&1; then
	for port in 80 443; do
		by=$(ss -Hltnp "sport = :$port" | sed -n 's/.*(("\([^"]*\)".*/\1/p' | sort -u | tr '\n' ' ')
		[ -z "$by" ] || fail "Port $port is taken by: $by. Caddy needs it. Nothing was installed."
	done
	# The fingerprint: checked on 2026-12-25 against the repository's page
	# (cloudsmith.io/~caddy/repos/stable/pub-keys) and the key it serves.
	apt_repo caddy https://dl.cloudsmith.io/public/caddy/stable/gpg.key 65760C51EDEA2017CEA2CA15155B6D79CA56EA34 \
		"https://dl.cloudsmith.io/public/caddy/stable/deb/debian any-version main"
	say "Installing Caddy"
	apt_install caddy
fi
systemctl enable --now caddy.service
systemctl is-active --quiet caddy.service || fail "Caddy is installed but does not run (journalctl -u caddy)."
open_ports 80/tcp 443/tcp 443/udp
say "Caddy runs. Its settings are in /etc/caddy/Caddyfile."
