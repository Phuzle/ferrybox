# Writes a consistent copy of the live SQLite database $1 to stdout. With $2
# it only looks whether it could. The copy is a file only this user can
# read, in a folder of its own, and is gone before the first byte is sent:
# whatever happens after that, a killed connection included, leaves nothing.
fail() { echo "ferrybox: $1" >&2; exit 3; }
f=$1
case $f in "~/"*) f=$HOME/${f#??} ;; esac
command -v sqlite3 >/dev/null 2>&1 || fail "sqlite3 is not installed there: a SQLite database needs it, or Node 20 or newer, or bun"
[ -f "$f" ] || fail "$f is not a file"
[ -r "$f" ] || fail "$f cannot be read by this login"
[ -z "$2" ] || exit 0
umask 077
d=
trap 'trap "" HUP INT TERM PIPE; [ -z "$d" ] || rm -rf "$d"' EXIT
# Not while mktemp runs: ended after it made the folder, it would not say which.
# A signal lost here is no harm: the guard ends the next command too.
trap '' HUP INT TERM PIPE
d=$(mktemp -d "${TMPDIR:-/tmp}/ferrybox-pull-XXXXXXXX") || fail "cannot make a temporary folder"
# PIPE: the messages of a command that was ended go to a connection that is gone.
trap 'exit 143' HUP INT TERM PIPE
cd "$d" || fail "cannot open the temporary folder"
sqlite3 -init /dev/null -readonly "$f" ".backup main copy" </dev/null >&2 || fail "sqlite3 could not copy $f"
exec 4<copy
cd /
rm -rf "$d"
d=
cat <&4
