# Finds a Node (20 or newer) or bun and runs $LOADER with it. $NODE is the
# one the user chose, $PID the app's process, if any.
#
# The app's own program is used only if the app runs as the user this login
# is. Else a broken-into app of a user with fewer rights, say www, would get
# this login's, say root's, at the next backup.
unset NODE_OPTIONS BUN_OPTIONS NODE_PATH NODE_REPL_EXTERNAL_MODULE
old=
try() {
	[ -n "$1" ] || return 0
	v=$("$1" -e 'process.stdout.write("FBXV"+process.versions.node)' </dev/null 2>/dev/null) || return 0
	case $v in
	FBXV[2-9][0-9].*) exec "$1" -e "$LOADER" ;;
	FBXV*) old=${v#FBXV} ;;
	esac
}
# own: process $1 has this user as its real, effective, saved and file system
# user. Who owns /proc/$1 says nothing: a process can make root own it.
own() {
	[ -r "/proc/$1/status" ] || return 1
	while read -r k a b c d _; do
		[ "$k" = Uid: ] || continue
		[ "$a $b $c $d" = "$ME $ME $ME $ME" ]
		return
	done <"/proc/$1/status"
	return 1
}
ME=$(id -u 2>/dev/null)
# A container's HOME may be the app user's, while this is root.
if [ "$ME" = 0 ] && ! [ -O "$HOME" ]; then export HOME=/root; fi
if [ -n "$NODE" ]; then
	try "$NODE"
else
	if [ -n "$PID" ] && own "$PID" && e=$(readlink "/proc/$PID/exe" 2>/dev/null) && own "$PID"; then
		case ${e##*/} in node | nodejs | bun) try "$e" ;; esac
	fi
	try "$(command -v node 2>/dev/null)"
	try "$(command -v bun 2>/dev/null)"
	for p in "$HOME"/.nvm/versions/node/*/bin/node "$HOME"/.local/share/fnm/node-versions/*/installation/bin/node \
		"$HOME"/.local/share/mise/installs/node/*/bin/node "$HOME"/.asdf/installs/nodejs/*/bin/node \
		"$HOME"/.volta/bin/node "$HOME"/.bun/bin/bun /usr/local/bin/node /opt/homebrew/bin/node /usr/bin/node \
		/usr/local/bin/bun /opt/homebrew/bin/bun /nodejs/bin/node; do
		[ -x "$p" ] && try "$p"
	done
fi
if [ -n "$old" ]; then echo "FBX:old $old"; else echo "FBX:none"; fi
# Without one the daemon reads the data itself, over this same login: it is
# kept until stdin ends.
[ -n "$NODE" ] || while read -r _; do :; done
