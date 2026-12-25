# shellcheck shell=sh
# Used by check.sh and install.sh, after lib/common.sh and lib/ssh.sh.

ufw_on() { command -v ufw >/dev/null 2>&1 && ufw status | grep -q '^Status: active'; }

# ssh_ports: every TCP port that SSH uses here: what sshd's settings say, what
# sshd or its systemd socket really listens on, and this connection's.
ssh_ports() {
	config=$(sshd_says) || return
	{
		printf '%s\n' "$config" | awk '$1 == "port" { print $2 } $1 == "listenaddress" { sub(/.*:/, "", $2); print $2 }'
		ss -Hltnp | awk '/\(\("sshd"/ { sub(/.*:/, "", $4); print $4 }'
		if [ "$(systemctl is-active ssh.socket 2>/dev/null)" = active ]; then
			systemctl show -p Listen ssh.socket | sed -n 's/^Listen=.*:\([0-9]*\) (Stream).*/\1/p'
		fi
		[ -z "$server_port" ] || echo "$server_port"
	} | grep -Ex '[0-9]{1,5}' | sort -un
}
# one_line WORDS: the ports, with spaces between them.
one_line() { printf '%s' "$1" | tr '\n' ' '; }

# rule_for PORT: the first rule of ufw's that names this TCP port, or nothing.
rule_for() {
	ufw show added | awk -v port="$1" '
		$1 != "ufw" { next }
		{
			line = $0
			sub(/ comment .*/, "")
			hit = 0
			for (i = 2; i <= NF; i++) {
				if ($i == port || $i == port "/tcp") hit = 1
				if ($i == "OpenSSH" && port == 22) hit = 1
			}
			# "in" rules only: what may leave says nothing about logins.
			if (hit && $0 !~ / out /) { print line; exit }
		}'
}
allows() { case $1 in "ufw allow "* | "ufw limit "*) return 0 ;; esac; return 1; }

default_in() { sed -n 's/^DEFAULT_INPUT_POLICY="\{0,1\}\([A-Z]*\)"\{0,1\}.*/\1/p' /etc/default/ufw; }

# other_firewall: what else decides about connections here, or nothing.
other_firewall() {
	for unit in firewalld nftables netfilter-persistent shorewall ferm; do
		if systemctl is-active --quiet "$unit" || systemctl is-enabled --quiet "$unit" 2>/dev/null; then
			echo "$unit"
			return
		fi
	done
	if command -v nft >/dev/null 2>&1; then
		# iptables, Docker, fail2ban and Tailscale make these; the rest is someone's own.
		other=$(nft list tables 2>/dev/null | awk '
			$2 ~ /^(ip|ip6)$/ && $3 ~ /^(filter|nat|mangle|raw|security|docker-bridges)$/ { next }
			$3 ~ /^(f2b-table|docker-.*|podman.*|netavark)$/ { next }
			{ print $2, $3; exit }')
		if [ -n "$other" ]; then
			echo "nftables (the table $other)"
			return
		fi
	fi
	ufw_on && return
	for t in iptables ip6tables; do
		command -v $t >/dev/null 2>&1 || continue
		if $t -w 5 -S INPUT 2>/dev/null | grep -Ev -- '^-A INPUT .*-j (ufw6?-|f2b-|ts-|DOCKER)|^-N |^-P INPUT ACCEPT' | grep -q .; then
			echo "rules made with $t"
			return
		fi
	done
}
