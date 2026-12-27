#!/bin/sh
# Installs Dokploy with the installer of exactly this release, as
# https://docs.dokploy.com/docs/core/installation describes. Docker is there
# already, so the installer does not bring one.
here=$(dirname -- "$0")
. "$here/lib/common.sh"
. "$here/lib/apt.sh"
. "$here/values.sh"
. "$here/lib/paas.sh"

# Checked on 2026-12-27: the release's file (GitHub names the same SHA-256)
# and the digests that Docker Hub gives for these tags.
version=v0.32.0
installer=https://github.com/Dokploy/dokploy/releases/download/$version/install.sh
installer_sha256=a15d576f56a7217cbbe5f2ecd9fcdee59a7bbac35775bf783485ff26c4556bd7
dokploy_digest=sha256:a5c24515d3fe8702f1e2074ee65b82a3924a60562de207f11abad9d71c837a88
traefik=traefik:v3.8.3
traefik_digest=sha256:1b619d8d1a5b81c0669c88bb131d09e8fbf578f5105e6d4bc516121ef7db0a09

if sh "$here/check.sh"; then exit 0; fi

if running && [ ! -e "$begun" ]; then # only its page is to be opened
	door "$admin_ports"
	way_in Dokploy "$admin_ports"
	exit 0
fi

if ! running; then
	if [ -e "$begun" ]; then
		say "Taking away what an earlier try left"
		systemctl --quiet disable --now dokploy-traefik.timer dokploy-traefik.service 2>/dev/null || :
		docker rm -f dokploy-traefik >/dev/null 2>&1 || :
		docker swarm leave --force >/dev/null 2>&1 || :
		i=0
		while [ -n "$(docker ps -aq)" ] && [ "$i" -lt 30 ]; do sleep 1; i=$((i + 1)); done
	elif [ -n "$(ls -A /etc/dokploy 2>/dev/null)" ] || docker volume inspect dokploy-postgres >/dev/null 2>&1; then
		fail "There is a Dokploy here already (/etc/dokploy or its database), and it does not run. ferrybox does not touch it. Nothing was changed."
	fi
	fit Dokploy 1700 15 80/tcp 443/tcp 443/udp 3000/tcp

	# Without openssl the installer would make an empty secret for sign-ins.
	need ca-certificates curl openssl iproute2 iptables
	work=$(mktemp -d)
	trap 'rm -rf "$work"' EXIT
	say "Getting Dokploy's installer from $installer"
	fetch "$installer" "$installer_sha256" "$work/install.sh"
	image "dokploy/dokploy:$version" "$dokploy_digest"
	image "$traefik" "$traefik_digest"

	# The address other servers of a cluster would use: a private one if there
	# is one, as the installer does. Given here, it asks no web service for it.
	address=$(ip -o -4 addr show scope global | awk '$2 !~ /^(docker|br-|veth)/ { sub(/\/.*/, "", $4); print $4 }' |
		grep -E '^(192\.168\.|10\.|172\.(1[6-9]|2[0-9]|3[01])\.)' | head -n 1) || :
	[ -n "$address" ] || address=$(ip -o route get 192.0.2.1 2>/dev/null | sed -n 's/.* src \([^ ]*\).*/\1/p')
	[ -n "$address" ] || address=$(ip -o -6 route get 2001:db8::1 2>/dev/null | sed -n 's/.* src \([^ ]*\).*/\1/p')
	[ -n "$address" ] || fail "This server's own address could not be found, so Dokploy was not started."

	# The installer makes this server leave any swarm: look once more.
	so_far="Only its images were loaded."
	docker_unused Dokploy
	door "$admin_ports"
	mkdir -p "${begun%/*}"
	: > "$begun"
	say "Running Dokploy's installer"
	# Its output goes into ferrybox's log: without the token that lets others
	# join the swarm, the lines that only count down, and the address it says to
	# open, which is closed.
	{
		env -i PATH="$PATH" HOME=/root LC_ALL=C.UTF-8 TERM=dumb ADVERTISE_ADDR="$address" DOKPLOY_VERSION="$version@$dokploy_digest" \
			sh "$work/install.sh" </dev/null || : > "$work/failed"
	} 2>&1 | sed -u -E 's/SWMTKN-[A-Za-z0-9-]+/(not shown)/g; /^(overall progress: |[0-9]+\/[0-9]+: |verify: Waiting |Please go to )/d'
	[ ! -e "$work/failed" ] || fail "Dokploy's installer ended with an error (see above)."
fi

# The installer ends without an error also when Dokploy did not start.
say "Waiting for Dokploy to answer"
answers http://127.0.0.1:3000/ 300 || fail "Dokploy does not answer after five minutes (docker service logs dokploy)."
[ "$(docker inspect -f '{{.State.Running}}' dokploy-traefik 2>/dev/null)" = true ] || fail "Dokploy's web server does not run (docker logs dokploy-traefik)."
[ "$public" = true ] || ports_closed || fail "The admin page is not closed from outside any more ($closed_unit)."
open_ports 80/tcp 443/tcp 443/udp
rm -f "$begun"
say "Dokploy $version runs."
way_in Dokploy "$admin_ports"
