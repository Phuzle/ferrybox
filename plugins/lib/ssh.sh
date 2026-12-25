# shellcheck shell=sh
# What sshd does now, after lib/common.sh.

sshd_bin=/usr/sbin/sshd
[ -x "$sshd_bin" ] || { fail_code=2; fail "There is no OpenSSH server here ($sshd_bin)."; }

# The server's side of this connection: "client port server port", as
# $SSH_CONNECTION has it.
connection=${FB_SSH_CONNECTION:-}
client_addr='' server_addr='' server_port=''
if [ -n "$connection" ]; then
	matches "$connection" '[0-9A-Fa-f:.]+(%[A-Za-z0-9_.-]+)? [0-9]{1,5} [0-9A-Fa-f:.]+(%[A-Za-z0-9_.-]+)? [0-9]{1,5}' ||
		fail "FB_SSH_CONNECTION is not what sshd gives as SSH_CONNECTION."
	read -r client_addr _ server_addr server_port <<-END
		$connection
	END
	client_addr=${client_addr%%%*} server_addr=${server_addr%%%*}
fi

# sshd_says [-C ...]: the settings that sshd takes from its files.
sshd_says() {
	"$sshd_bin" -T "$@" || fail "sshd does not accept its own settings (sshd -T, see above)."
}
