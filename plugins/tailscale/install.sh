#!/bin/sh
# Installs Tailscale from its own repository and shows the link to sign in
# with. No key of the user's comes here.
here=$(dirname -- "$0")
. "$here/lib/common.sh"
. "$here/lib/apt.sh"

if ! command -v tailscale >/dev/null 2>&1; then
	# The fingerprint: Tailscale does not publish it (github.com/tailscale/tailscale,
	# issue 13284, still open on 2026-12-25). It is the key that
	# pkgs.tailscale.com served on that day, the same for all systems, and the
	# one that packagers have pinned since 2021.
	apt_repo tailscale "https://pkgs.tailscale.com/stable/$os_id/$(. /etc/os-release && echo "$VERSION_CODENAME").noarmor.gpg" \
		2596A99EAAB33821893C0A79458CA832957F5868 \
		"https://pkgs.tailscale.com/stable/$os_id $(. /etc/os-release && echo "$VERSION_CODENAME") main"
	say "Installing Tailscale"
	apt_install tailscale
fi
systemctl enable --now tailscaled.service
systemctl is-active --quiet tailscaled.service || fail "Tailscale is installed but does not run (journalctl -u tailscaled)."
if tailscale ip >/dev/null 2>&1; then
	say "Tailscale runs and is signed in."
	exit 0
fi

# "tailscale up" waits for the sign-in; it only has to print the link. The
# link goes on working after it ends.
out=$(mktemp)
trap 'rm -f "$out"' EXIT
timeout 30 tailscale up >"$out" 2>&1 &
up=$!
link() { grep -Eo 'https://login\.tailscale\.com/[A-Za-z0-9/_-]+' "$out" | head -n 1; }
i=0
while [ -z "$(link)" ] && [ "$i" -lt 30 ] && kill -0 "$up" 2>/dev/null; do
	sleep 1
	i=$((i + 1))
done
url=$(link)
kill "$up" 2>/dev/null || :
wait "$up" 2>/dev/null || :
if [ -z "$url" ]; then
	say "Tailscale runs, but gave no link to sign in. On the server, sudo tailscale up shows it."
	exit 0
fi
say "To add this server to your Tailscale network, open $url"
fact login_url "$url"
