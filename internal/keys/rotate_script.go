package keys

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/Phuzle/ferrybox/internal/remotesh"
)

// guardSeconds is how long the server waits for "keep" after it removed the
// old line, before it puts the line back by itself.
const guardSeconds = 60

// rotateScript is the server's side of a key rotation, run like
// remoteScript. stdin has the old key ("type blob") on its first line and
// the new key's authorized_keys line on the second. @MODE@ is look, add or
// remove. Every answer is a line "ferrybox:<word>", some with
// " name=value" fields after it (see parseAnswer).
//
// look changes nothing. add appends the new key's line, with the options
// (from=, restrict...) that the old key's line has, so the new key can do no
// more than the old one could.
//
// remove takes the old key's line out, and puts it back unless it is told
// to keep the change:
//
//	server: ferrybox:ready     nothing changed yet
//	client: go                 (after checking how this login got in)
//	server: ferrybox:removed
//	client: keep               (after another login with the new key worked)
//	server: ferrybox:kept
//
// Anything but "keep" puts the line back: the client closing or dying (stdin
// ends), a signal, or @SECS@ seconds of silence (a watcher, for a connection
// that hangs). If this shell itself is killed, the watcher puts it back.
//
// Only the one key's lines ever move. Removing writes the other lines, as
// they are at that moment, to a temporary file that replaces the old one
// (same mode and owner, or nothing happens); if the file changed meanwhile it
// starts over. Putting back appends just the removed lines to the file as it
// is then, so what someone else changed in between stays.
//
// The shell can miss a signal (one that comes just before its read, or, in
// zsh, during a fork), and a watcher can die as it starts: zsh hands a HUP
// that is waiting during the fork to the child too, which ends by it. So the
// watcher itself takes the line out, once it ignores every signal but its
// own. If the shell does not answer its TERM in five seconds, it puts the
// line back alone, and calls it for five more.
//
// "restored" is said only when the old line was seen in the file: a count
// that failed once passed for "it is there".
//
// From the mv on, this shell uses no $(...). ksh runs one in its own process,
// where an ignored signal is not quite ignored: a second one there breaks the
// shell itself, which then lost its last answer, its functions, or hung. The
// commands of a pipeline are real processes, so their exit status says it.
//
// The watcher ends its own sleep and is waited for, so nothing is left
// running, or left for PID 1 of a container. It sleeps a second at a time:
// told to end before its trap is set, it leaves no more than that. It keeps
// the sleep's pid itself: $! before the first sleep is 0 in zsh, and "kill 0"
// ends the whole group, this shell too, before its last answer.
//
// While "removed" is written, a signal is only noted, and acted on right
// after. zsh runs a trap inside its own write, before it has emptied its
// output buffer, and the first builtin in the trap would write "removed" a
// second time. So the trap has no builtin on that path, and it is one trap
// with a flag: to replace a trap zsh first sets the signal back to its
// default, and a signal in that gap kills the shell.
const rotateScript = `m=@MODE@
umask 077
set -f
k=
n=
IFS= read -r k
IFS= read -r n
bad() { echo ferrybox:badkey; exit 3; }
set -- $k
[ $# -ge 2 ] || bad
t=$1
b=$2
set -- $n
[ $# -ge 2 ] || bad
nt=$1
nb=$2
for w in "$t" "$nt"; do case $w in ''|*[!a-z0-9@.-]*) bad ;; esac; done
for w in "$b" "$nb"; do case $w in ''|*[!A-Za-z0-9+/=]*) bad ;; esac; done
[ "$b" != "$nb" ] || bad
cd || exit 1
f=.ssh/authorized_keys

` + lineMatcher + `
q() { awk -v act="$1" -v t="$2" -v b="$3" "$p" "$f"; }
# lines: how many lines hold the key.
lines() {
	[ -f "$f" ] || { echo 0; return; }
	c=$(q count "$1" "$2") || return 1
	echo "${c#* }"
}
say() { echo "ferrybox: $1" >&2; }
# add_lines appends lines to the file, after ending its last line.
add_lines() {
	if [ -s "$f" ]; then
		# A tail that fails means an empty line too many, never two keys on one.
		tail -c 1 "$f" | wc -l | grep -q 1 || echo >> "$f" || return 1
	fi
	printf '%s\n' "$1" >> "$f"
}

old=$(lines "$t" "$b") && new=$(lines "$nt" "$nb") || { say "cannot read $f"; exit 1; }
link=0
[ -L "$f" ] && link=1
opts=none
id=
if [ -f "$f" ]; then
	opts=$(q opts "$t" "$b") || exit 1
	set -- $(ls -Li "$f")
	id=$(id -u):$1:$(q filter "$nt" "$nb" | cksum | tr ' ' .)
fi
facts="old=$old new=$new link=$link opts=${opts%% *} id=$id"

if [ "$m" = look ]; then echo "ferrybox:look $facts"; exit 0; fi

if [ "$m" = add ]; then
	if [ "$new" != 0 ]; then echo "ferrybox:present $facts"; exit 0; fi
	if [ "$old" = 0 ]; then echo "ferrybox:absent $facts"; exit 0; fi
	if [ $link = 1 ]; then echo ferrybox:link; exit 5; fi
	case $opts in
	forced|mixed) echo "ferrybox:$opts"; exit 6 ;;
	"some "*) n="${opts#some } $n" ;;
	esac
	add_lines "$n" || { say "cannot write $f"; exit 1; }
	if command -v restorecon >/dev/null 2>&1; then restorecon -F "$f" >/dev/null 2>&1; fi
	echo "ferrybox:added $facts"
	exit 0
fi

echo ferrybox:ready
a=
IFS= read -r a
if [ "$a" != go ]; then echo ferrybox:unchanged; exit 0; fi
if [ "$new" = 0 ]; then echo ferrybox:nonew; exit 7; fi
if [ $link = 1 ]; then echo ferrybox:link; exit 5; fi
if [ "$(lines "$t" "$b")" = 0 ]; then echo ferrybox:gone; exit 0; fi

r=
w=
mine=
# there: is the old line in the file? 0 yes, 1 no, 2 the count failed.
there() {
	[ -f "$f" ] || return 1
	q count "$t" "$b" | awk '{ exit $2 ? 10 : 11 }'
	case $? in 10) return 0 ;; 11) return 1 ;; *) return 2 ;; esac
}
# put: the old lines back (unless someone already did), nothing else. It is
# true only once the line was seen in the file. A count that fails says
# nothing, so it is taken again; if it never works, a line too many is better
# than a lost login.
put() {
	trap '' HUP TERM INT PIPE
	[ -z "$r" ] || rm -f "$r"
	[ -n "$mine" ] || return 0
	j=0
	while [ $j -lt 10 ]; do
		j=$((j + 1))
		there
		have=$?
		case $have in
		0) return 0 ;;
		1) add_lines "$mine" ;;
		esac
	done
	[ $have = 1 ] || add_lines "$mine"
	return 1
}
end_watch() {
	if [ -n "$w" ]; then kill -USR1 "$w" 2>/dev/null; wait "$w" 2>/dev/null; fi
}
# watch starts the watcher, which takes the line out: it never goes without
# one. Only end_watch ends it.
watch() {
	(
		trap '' HUP TERM INT PIPE
		s=
		trap '[ -z "$s" ] || kill -USR1 "$s" 2>/dev/null; wait; exit 0' USR1
		mv -f "$r" "$f" || { rm -f "$r"; exit 1; }
		i=0
		while [ $i -lt @SECS@ ]; do sleep 1 & s=$!; wait $s; s=; i=$((i + 1)); done
		i=0
		while [ $i -lt 10 ] && kill -TERM $$ 2>/dev/null; do
			[ $i -ne 5 ] || put
			sleep 1 & s=$!; wait $s; s=
			i=$((i + 1))
		done
		put
	) </dev/null >/dev/null 2>&1 &
	w=$!
}
lost_it() { say "the old line could not be put back into $f"; exit 1; }
# undo puts the line back and ends the watcher. If it cannot, the watcher
# stays, to try again when its time is up.
undo() {
	put || lost_it
	end_watch
	put || lost_it
}
back() {
	undo
	echo ferrybox:restored
	exit 8
}
hold=
late=
trap 'case $hold in 1) late=1 ;; *) back ;; esac' HUP TERM INT PIPE

mode=$(ls -ld "$f" | awk '{ s = substr($1, 2, 9); v = 0; for (i = 1; i <= 9; i++) { v = v * 2; if (substr(s, i, 1) ~ /[rwxst]/) v++ } printf "%o", v }')
case $mode in ''|*[!0-7]*) say "cannot read the mode of $f"; exit 1 ;; esac
owner() { ls -ln "$1" | awk '{ print $3 ":" $4 }'; }
own=$(owner "$f")
try=0
while :; do
	try=$((try + 1))
	if [ $try -gt 5 ]; then say "$f keeps changing; nothing was removed"; exit 1; fi
	was=$(cksum < "$f") || exit 1
	r=$(mktemp "$f.ferrybox-XXXXXX") || { r=; say "cannot make a temporary file next to $f"; exit 1; }
	c=$(q count "$t" "$b") && lost=$(q mine "$t" "$b") && q filter "$t" "$b" > "$r" || { rm -f "$r"; say "cannot write $r"; exit 1; }
	left=$(wc -l < "$r")
	if [ $((left + 0)) -ne $((${c% *} - ${c#* })) ]; then rm -f "$r"; say "the new $f came out wrong; nothing was removed"; exit 1; fi
	[ "$(owner "$r")" = "$own" ] || chown "$own" "$r" 2>/dev/null
	if [ "$(owner "$r")" != "$own" ] || ! chmod "$mode" "$r"; then rm -f "$r"; echo ferrybox:owner; exit 9; fi
	if [ "$(cksum < "$f")" != "$was" ]; then rm -f "$r"; continue; fi
	mine=$lost
	watch
	# Each ls takes about as long as the mv; the sleeps are for a slow server.
	i=0
	while [ $i -lt 210 ] && ls "$r" >/dev/null 2>&1; do
		i=$((i + 1))
		[ $i -lt 200 ] || sleep 1
	done
	break
done
# Checked here, not in the loop: a signal can make bash skip the rest of it.
if ls "$r" >/dev/null 2>&1 || { there; [ $? != 1 ]; }; then
	undo
	say "cannot replace $f; nothing was removed"
	exit 1
fi
r=
if command -v restorecon >/dev/null 2>&1; then restorecon -F "$f" >/dev/null 2>&1; fi
hold=1
echo ferrybox:removed
hold=
[ -z "$late" ] || back
a=
IFS= read -r a
if [ "$a" = keep ]; then
	trap '' HUP TERM INT PIPE
	end_watch
	# Too late: the watcher has put it back.
	there
	[ $? = 1 ] || back
	echo ferrybox:kept
	exit 0
fi
back
`

func rotateCommand(mode string, seconds int) string {
	switch mode {
	case "look", "add", "remove":
	default:
		panic(fmt.Sprintf("keys: bad rotate mode %q", mode))
	}
	cmd, err := remotesh.Command(strings.NewReplacer("@MODE@", mode, "@SECS@", strconv.Itoa(seconds)).Replace(rotateScript))
	if err != nil {
		panic(err) // a fixed script
	}
	return cmd
}
