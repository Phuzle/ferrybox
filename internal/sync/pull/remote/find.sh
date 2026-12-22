# Finds a Node (20 or newer) or bun and runs $LOADER with it. $NODE is the
# one the user chose, $PID the app's process, if any.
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
if [ -n "$NODE" ]; then
	try "$NODE"
else
	if [ -n "$PID" ]; then
		e=$(readlink "/proc/$PID/exe" 2>/dev/null)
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
