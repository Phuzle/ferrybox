# shellcheck shell=sh
# Shared by dokploy and coolify, which each bring a web server and an admin
# page of their own. After lib/common.sh, with $id (the plugin's) set.

public=${FB_PUBLIC:-}
case $public in '' | true | false) ;; *) fail "FB_PUBLIC must be true or false." ;; esac

# There while an installation of ferrybox's own is not finished: what is on
# the server then is its own work, and it may go on with it.
begun=/var/lib/ferrybox/$id.begun

docker_runs() { command -v docker >/dev/null 2>&1 && timeout 15 docker info >/dev/null 2>&1; }

# listeners PROTO PORT: the programs that listen there, also for this server only.
listeners() {
	case $1 in tcp) kind=-Hltnp ;; udp) kind=-Hlunp ;; esac
	ss "$kind" "sport = :$2" | awk '{ name = match($0, /\(\("[^"]*"/) ? substr($0, RSTART + 3, RLENGTH - 4) : "a program"; print name }' | sort -u | tr '\n' ' '
}

# fit NAME MEMORY_MB DISK_GB PORT/PROTO...: stops, before anything is changed,
# on a server that NAME does not fit on.
fit() {
	what=$1 memory=$2 disk=$3
	shift 3
	case $(uname -m) in x86_64 | aarch64) ;; *) fail "$what does not run on this processor ($(uname -m)). Nothing was changed." ;; esac
	has=$(awk '$1 == "MemTotal:" { print int($2 / 1024) }' /proc/meminfo)
	[ "$has" -ge "$memory" ] || fail "$what needs 2 GB of memory, and this server has $has MB. Nothing was changed."
	for dir in / /var/lib/docker /var/lib/containerd; do
		[ -d "$dir" ] || continue
		has=$(df -Pk "$dir" | awk 'NR == 2 { print int($4 / 1048576) }')
		[ "$has" -ge "$disk" ] || fail "$what needs $disk GB of free disk, and there are $has GB (in $dir). Nothing was changed."
	done
	for port in "$@"; do
		by=$(listeners "${port#*/}" "${port%/*}")
		[ -z "$by" ] || fail "Port ${port%/*} is taken by: $by. $what needs it. Nothing was changed."
	done
	docker_unused "$what"
}
so_far="Nothing was changed."
# docker_unused NAME: also asked again right before Docker is changed.
docker_unused() {
	docker_runs || fail "Docker does not run here (systemctl status docker). $so_far"
	case $(docker info --format '{{.Swarm.LocalNodeState}}') in
	inactive) ;;
	*) fail "Docker is part of a swarm here, which $1 could break. $so_far" ;;
	esac
	[ -z "$(docker ps -aq)" ] || fail "Docker has containers here already, and $1 wants a Docker of its own. $so_far"
	# What an earlier try of ferrybox's made may stay. Services are only in a swarm.
	[ -e "$begun" ] || [ -z "$(docker volume ls -q)" ] || fail "Docker has volumes here already, and $1 wants a Docker of its own. $so_far"
}

# fetch URL SHA256 FILE: exactly this file, or none.
fetch() {
	curl -fsS --proto '=https' --proto-redir '=https' -L --max-time 120 --retry 3 -o "$3" "$1" || fail "$1 could not be read."
	printf '%s  %s\n' "$2" "$3" | sha256sum -c --status ||
		fail "$1 is not the file that ferrybox knows (expected SHA-256 $2, found $(sha256sum "$3" | cut -d' ' -f1)). It was not used."
}

# image NAME:TAG DIGEST: exactly this image, under its usual name.
image() {
	say "Getting the image $1"
	tries=0
	until docker pull -q "${1%:*}@$2" >/dev/null; do
		tries=$((tries + 1))
		[ "$tries" -lt 4 ] || fail "The image $1 could not be loaded (see above)."
		sleep $((tries * 10))
	done
	docker tag "${1%:*}@$2" "$1"
}

# Docker publishes ports past ufw, so ufw can't close the admin page. A unit
# of its own drops what comes from outside, in a table that is asked before
# Docker's. This server itself (so also a tunnel over ssh) and the containers
# get through.
closed_unit=ferrybox-closed-$id.service
closed_script=/usr/local/lib/ferrybox/closed-$id.sh

# close_ports PORT,PORT
close_ports() {
	outside=$(ip -o route show default | sed -n 's/.* dev \([^ ]*\).*/\1/p' | head -n 1)
	case $outside in docker* | br-*) fail "The network card is called $outside here, like Docker's own networks, so ferrybox can't keep the admin page closed. It was not started." ;; esac
	# Never the way in: neither a port of sshd's nor one that it listens on or
	# has a login on now.
	for port in $(printf '%s' "$1" | tr ',' ' '); do
		if /usr/sbin/sshd -T 2>/dev/null | grep -qx "port $port" || listeners tcp "$port" | grep -qw sshd ||
			ss -Htnp state established "sport = :$port" | grep -q '"sshd'; then
			fail "sshd uses port $port here, so ferrybox can't close it. $id was not started."
		fi
	done
	mkdir -p /usr/local/lib/ferrybox
	cat > "$closed_script.new" <<-END
		#!/bin/sh
		# Written by ferrybox (server setup). Closes the TCP ports $1 from
		# outside, which ufw can't do for ports that Docker publishes. To open them:
		#   systemctl disable --now $closed_unit
		chain=FB-CLOSED-$id
		for t in iptables ip6tables; do
			[ \$t = iptables ] || [ -e /proc/net/if_inet6 ] || continue
			if [ "\$1" != on ]; then
				\$t -w 10 -t raw -D PREROUTING -j \$chain
				\$t -w 10 -t raw -F \$chain
				\$t -w 10 -t raw -X \$chain
				continue
			fi
			\$t -w 10 -t raw -N \$chain 2>/dev/null || \$t -w 10 -t raw -F \$chain || exit 1
			for from in lo docker0 docker_gwbridge br-+; do
				\$t -w 10 -t raw -A \$chain -i \$from -j RETURN || exit 1
			done
			\$t -w 10 -t raw -A \$chain -p tcp -m multiport --dports $1 -m addrtype --dst-type LOCAL -j DROP || exit 1
			\$t -w 10 -t raw -C PREROUTING -j \$chain >/dev/null 2>&1 || \$t -w 10 -t raw -I PREROUTING -j \$chain || exit 1
		done
	END
	mv -f "$closed_script.new" "$closed_script"
	cat > "/etc/systemd/system/$closed_unit" <<-END
		# Written by ferrybox (server setup).
		[Unit]
		Description=Keeps the admin page of $id closed from outside (TCP $1)
		Before=docker.service
		After=ufw.service

		[Service]
		Type=oneshot
		RemainAfterExit=yes
		ExecStart=/bin/sh $closed_script on
		ExecStop=/bin/sh $closed_script off

		[Install]
		WantedBy=multi-user.target
	END
	systemctl daemon-reload
	systemctl --quiet enable "$closed_unit"
	systemctl restart "$closed_unit" || fail "The admin page's ports could not be closed from outside (journalctl -u $closed_unit), so $id was not started."
	ports_closed || fail "The admin page's ports are not closed from outside, so $id was not started."
	say "Closed from outside: TCP $1"
}
ports_closed() {
	systemctl is-active --quiet "$closed_unit" || return 1
	for t in iptables ip6tables; do
		[ $t = iptables ] || [ -e /proc/net/if_inet6 ] || continue
		$t -w 10 -t raw -C PREROUTING -j "FB-CLOSED-$id" >/dev/null 2>&1 || return 1
	done
}
# to_open: the user wants the admin page open, and ferrybox's unit closes it.
to_open() { [ "$public" = true ] && systemctl is-active --quiet "$closed_unit"; }

# door PORT,PORT: closes the admin page from outside, or opens it.
door() {
	if [ "$public" != true ]; then
		close_ports "$1"
		return
	fi
	if [ -e "/etc/systemd/system/$closed_unit" ]; then systemctl --quiet disable --now "$closed_unit"; fi
	# shellcheck disable=SC2046  # a list of ports
	open_ports $(printf '%s\n' "$1" | tr ',' '\n' | sed 's|$|/tcp|')
	say "Open to everyone: TCP $1"
}

# way_in NAME PORT,PORT: the last lines, what to do next.
way_in() {
	first=${2%%,*}
	say "Open $1 now and make the first account: whoever opens it first becomes its admin."
	if [ "$public" = true ]; then
		say "It is open to everyone, on port $first of this server."
		fact admin_page public
	else
		say "It can only be reached through a tunnel: http://localhost:$first, once the tunnel is there."
		fact admin_page tunnel
	fi
	fact admin_ports "$2"
}

# answers URL SECONDS: waits until something answers there without an error.
answers() {
	i=0
	until curl -fsS -o /dev/null --max-time 5 "$1" 2>/dev/null; do
		i=$((i + 3))
		[ "$i" -lt "$2" ] || return 1
		sleep 3
	done
}
