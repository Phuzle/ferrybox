#!/bin/sh
# Installs Coolify the way https://coolify.io/docs/start/self-hosted describes
# as "Manual installation". Coolify's own installer is not used: it runs the
# newest files of its download server, which nobody can check beforehand.
here=$(dirname -- "$0")
. "$here/lib/common.sh"
. "$here/lib/apt.sh"
. "$here/values.sh"
. "$here/lib/paas.sh"

# Checked on 2026-12-27: the files of the release's tag, and the digests that
# Docker Hub gives for the images.
version=4.7.13
files=https://raw.githubusercontent.com/coollabsio/coolify/v$version
helper=1.0.19

if sh "$here/check.sh"; then exit 0; fi

if running && [ ! -e "$begun" ]; then # only its page is to be opened
	door "$admin_ports"
	way_in Coolify "$admin_ports"
	exit 0
fi

data=/data/coolify
if [ ! -e "$begun" ]; then
	if [ -n "$(ls -A $data 2>/dev/null)" ] || { docker_runs && docker volume inspect coolify-db >/dev/null 2>&1; }; then
		fail "There is a Coolify here already ($data or its database), and it does not run. ferrybox does not touch it. Nothing was changed."
	fi
	fit Coolify 1700 10 80/tcp 443/tcp 443/udp 8000/tcp 6001/tcp 6002/tcp
fi

# Coolify manages its own server over ssh too. That login is root's, if sshd
# lets root in with a key. If not, it is the user that ferrybox logs in with,
# who needs sudo without a password. No setting of sshd is changed for it.
. "$here/lib/ssh.sh"
# bridge_address: this server, as Docker's containers see it. Never another
# machine's address, since a login is tried there.
bridge_address() {
	bridge=$(docker network inspect bridge -f '{{(index .IPAM.Config 0).Gateway}}' 2>/dev/null) || bridge=
	[ -n "$bridge" ] || fail "Docker's own network (bridge) has no address here. $so_far"
	ip -4 route get "$bridge" 2>/dev/null | grep -q '^local ' || fail "Docker's own network says $bridge, which is not this server. $so_far"
}
bridge_address
root_login=$(sshd_says -C "user=root,host=$bridge,addr=$bridge" | awk '$1 == "permitrootlogin" { print $2 }')
ssh_port=$(sshd_says | awk '$1 == "port" { print $2 }' | sort -n | head -n 1)
case $root_login in
yes | without-password | prohibit-password) login=root ;;
*)
	login=${FB_LOGIN_USER:-}
	[ -n "$login" ] || fail "root can't log in over ssh here, and Coolify needs a login to its own server. Set up a user with sudo first. Nothing was changed."
	matches "$login" '[a-z_][a-z0-9_-]{0,31}' || fail "FB_LOGIN_USER is not a user name."
	runuser -u "$login" -- sudo -n true 2>/dev/null || fail "$login can't use sudo without a password, which Coolify needs. Nothing was changed."
	;;
esac
home=$(getent passwd "$login" | cut -d: -f6)
[ -d "$home" ] || fail "$login has no home folder. Nothing was changed."

need ca-certificates curl wget git jq openssl iproute2 iptables openssh-client
daemon=/etc/docker/daemon.json
[ ! -s "$daemon" ] || jq -e 'type == "object"' "$daemon" >/dev/null 2>&1 ||
	fail "$daemon is not JSON that ferrybox can read, and Coolify needs a change in it. Coolify was not started, and the file is as it was."
work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
say "Getting Coolify's files from $files"
fetch "$files/docker-compose.yml" 2532ee9258e10ad4e86cb3c2b46c29fe9329f5a0dace0f7da410744feec279bd "$work/docker-compose.yml"
fetch "$files/docker-compose.prod.yml" 96c2cdac4146ab8f62a607fb4902a764aa95392eef6079b896530cec955919d9 "$work/docker-compose.prod.yml"
fetch "$files/.env.production" 7895e54f7c9d40063e76afec9b35839048d91e5c3b5107d64ea49ef6987c304a "$work/.env.production"
fetch "$files/scripts/upgrade.sh" d99cc100ce9e706d691980591aab6dee238eea59710ec8abacc84aedb79973d7 "$work/upgrade.sh"
fetch "$files/scripts/upgrade-postgres.sh" aa65c277fc13ab5b27c349fbfef12defc59c084b244e4b258329e1f6c570ae8d "$work/upgrade-postgres.sh"

so_far="Coolify was not started."
[ -e "$begun" ] || docker_unused Coolify
door "$admin_ports"
mkdir -p "${begun%/*}"
: > "$begun"

# As Coolify's installer does: short logs, and small networks, so that there
# is room for many. What is set already stays. 10.x is Docker's only if nothing
# here uses it: a network that took the address of the user's own way in would
# lock them out.
if [ -z "$(docker ps -aq)" ]; then
	pools='{}'
	if ! { ip -o -4 addr; ip -4 route show table all; ss -Htn; } | grep -Eq '(^|[^0-9.])10\.[0-9]'; then
		pools='{"default-address-pools": [{"base": "10.0.0.0/8", "size": 24}]}'
	fi
	mkdir -p /etc/docker
	if [ -s "$daemon" ]; then cat "$daemon"; else echo '{}'; fi > "$work/before"
	jq --argjson pools "$pools" '(if has("log-driver") or has("log-opts") then {} else
		{"log-driver": "json-file", "log-opts": {"max-size": "10m", "max-file": "3"}} end) + $pools + .' "$work/before" > "$work/after" ||
		fail "$daemon is not JSON that ferrybox can read."
	if ! jq -e -n --slurpfile a "$work/before" --slurpfile b "$work/after" '$a == $b' >/dev/null; then
		backup=
		if [ -e "$daemon" ]; then
			backup=$daemon.ferrybox-$(date +%Y%m%d%H%M%S)
			cp -p "$daemon" "$backup"
		fi
		install -m 0644 "$work/after" "$daemon"
		if ! systemctl restart docker.service; then
			if [ -n "$backup" ]; then cp -p "$backup" "$daemon"; else rm -f "$daemon"; fi
			systemctl reset-failed docker.service || :
			systemctl restart docker.service || :
			fail "Docker did not start with Coolify's settings, so they were taken back (journalctl -u docker)."
		fi
		say "Docker keeps short logs now, in $daemon.${backup:+ The file as it was: $backup}"
	fi
fi
bridge_address # with other settings Docker may take another

for dir in source ssh ssh/keys ssh/mux applications databases backups services images proxy proxy/dynamic webhooks-during-maintenance; do
	mkdir -p "$data/$dir"
done
for file in docker-compose.yml docker-compose.prod.yml .env.production upgrade.sh upgrade-postgres.sh; do
	install -m 0700 "$work/$file" "$data/source/$file"
done

# Coolify reads the user from the key's file name, at its first start.
key=$data/ssh/keys/id.$login@host.docker.internal
if [ ! -s "$key" ]; then
	rm -f "$data"/ssh/keys/id.*@host.docker.internal
	ssh-keygen -q -t ed25519 -N '' -C coolify -f "$work/key"
	install -m 0600 "$work/key" "$key"
fi
public_key=$(ssh-keygen -y -f "$key")
# As the user: this folder is theirs, and may hold links.
# shellcheck disable=SC2016  # expands in the user's shell
printf '%s coolify\n' "${public_key% coolify}" | runuser -u "$login" -- sh -c '
	set -eu
	umask 077
	cd "$1"
	mkdir -p .ssh
	f=.ssh/authorized_keys
	line=$(cat)
	if [ -e "$f" ] && grep -qxF -- "$line" "$f"; then exit 0; fi
	if [ -s "$f" ] && [ "$(tail -c 1 "$f" | wc -l)" -eq 0 ]; then echo >> "$f"; fi
	printf "%s\n" "$line" >> "$f"' sh "$home"
sudo=
[ "$login" = root ] || sudo='sudo -n '
ssh -i "$key" -p "$ssh_port" -o BatchMode=yes -o IdentitiesOnly=yes -o ConnectTimeout=15 -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null \
	-o LogLevel=ERROR "$login@$bridge" "${sudo}true" </dev/null || fail "Coolify's own key could not log in to this server as $login (see above), so Coolify was not started."
say "Coolify logs in to this server as $login, with a key of its own."

# The secrets are made here and stay here. Once there, they are kept: with
# others Coolify could not read its database any more.
settings=$data/source/.env
if [ ! -s "$settings" ]; then
	(
		umask 077
		secret() { openssl rand "$@" | tr -d '\n'; }
		sed -E '/^(APP_ID|APP_KEY|DB_PASSWORD|REDIS_PASSWORD|PUSHER_APP_ID|PUSHER_APP_KEY|PUSHER_APP_SECRET)=/d' "$work/.env.production"
		printf '%s=%s\n' APP_ID "$(secret -hex 16)" APP_KEY "base64:$(secret -base64 32)" DB_PASSWORD "$(secret -base64 32)" \
			REDIS_PASSWORD "$(secret -base64 32)" PUSHER_APP_ID "$(secret -hex 32)" PUSHER_APP_KEY "$(secret -hex 32)" \
			PUSHER_APP_SECRET "$(secret -hex 32)" PUSHER_BACKEND_PORT 6001 LATEST_IMAGE "$version"
		if [ "$auto_update" = false ]; then echo AUTOUPDATE=false; fi
	) > "$work/env"
	[ "$(grep -Ec '^[A-Z_]+=.{16,}$' "$work/env")" -ge 7 ] || fail "The secrets for Coolify could not be made (openssl)."
	install -m 0600 "$work/env" "$settings"
fi
chown -R 9999:root "$data"
chmod -R u=rwX,go= "$data"

image "coollabsio/coolify:$version" sha256:2a6d994513284cae8b5d8a07ae02f981d78fd286e096a0157a2fd38e482191f4
image "coollabsio/coolify-helper:$helper" sha256:b0cf60e6d6ecc73696811fe105d7b187b0fa387bd8ec62c647177420daf42bad
image postgres:15-alpine sha256:9b8a3e9df409af98166c2faa940273f65a7a09fe4d5639c12027106aaaf3f8c1
image redis:7-alpine sha256:7f7d30b7fdd09467bac58198a1f166dd69789d348d4fe859cccb20e0cf287fbe

docker network inspect coolify >/dev/null 2>&1 || docker network create --attachable --ipv6 coolify >/dev/null 2>&1 ||
	docker network create --attachable coolify >/dev/null || fail "Docker could not make Coolify's network."
# Its containers ask for its page at this server's address, and that ufw does stop.
if command -v ufw >/dev/null 2>&1 && ufw status | grep -q '^Status: active'; then
	for net in $(docker network inspect coolify -f '{{range .IPAM.Config}}{{println .Subnet}}{{end}}'); do
		ufw allow proto tcp from "$net" to any port "$admin_ports" comment "Coolify containers" >/dev/null || fail "ufw did not take a rule for Coolify's own network."
		say "ufw lets Coolify's own containers ($net) reach it."
	done
fi
say "Starting Coolify"
docker compose --progress quiet --env-file "$settings" -f $data/source/docker-compose.yml -f $data/source/docker-compose.prod.yml \
	up -d --pull never --remove-orphans </dev/null || fail "Coolify could not be started (see above)."
say "Waiting for Coolify to answer"
answers http://127.0.0.1:8000/api/health 300 || fail "Coolify does not answer after five minutes (docker logs coolify)."
[ "$public" = true ] || ports_closed || fail "The admin page is not closed from outside any more ($closed_unit)."
open_ports 80/tcp 443/tcp 443/udp
rm -f "$begun"
say "Coolify $version runs. Keep a copy of $settings in a safe place: without it, its database can't be read."
[ "$ssh_port" = 22 ] || say "Set the port of the server \"localhost\" in Coolify to $ssh_port: Coolify tries 22."
way_in Coolify "$admin_ports"
say "Coolify takes the first account only in the 10 minutes after it starts. Later: sudo docker restart coolify"
