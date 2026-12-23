package keys

import (
	"fmt"
	"strings"

	"github.com/Phuzle/ferrybox/internal/remotesh"
)

// remoteScript runs on the server under sh (sent with remotesh, so the
// user's login shell does not matter), with the public key (one
// authorized_keys line) on stdin. The key never appears in argv or in the
// script. @MODE@ is install, uninstall or uninstall-force.
//
// It prints one result line, "ferrybox:<word>", and exits 0 (added, present,
// removed, absent), 3 (badkey: stdin is not a public key line), 4 (last:
// uninstall would leave authorized_keys with no key; uninstall-force
// overrides) or 5 (link: authorized_keys is a symlink, which uninstall does
// not replace).
//
// A line holds our key when, as sshd reads it, its key type and base64 blob
// are ours: comment lines do not count, fields may be split by spaces or
// tabs, and leading options are stepped over (quotes and \" inside them
// included), so a key named inside another line's options is not ours.
//
// Uninstall never writes authorized_keys in place: it writes the new
// contents to a temporary file next to it (mktemp), checks that it has
// exactly the old line count minus the removed lines, gives it the old
// file's mode, and renames it over the old file. Any failure leaves the old
// file as it was.
const remoteScript = `m=@MODE@
umask 077
set -f
k=
IFS= read -r k
set -- $k
if [ $# -lt 2 ]; then echo ferrybox:badkey; exit 3; fi
t=$1
b=$2
case $t in ''|*[!a-z0-9@.-]*) echo ferrybox:badkey; exit 3 ;; esac
case $b in ''|*[!A-Za-z0-9+/=]*) echo ferrybox:badkey; exit 3 ;; esac
cd || exit 1
f=.ssh/authorized_keys

` + lineMatcher + `
# has: 0 if the file holds our key, 1 if not, 2 or more on an error.
has() {
	awk -v act=find -v t="$t" -v b="$b" "$p" "$f"
}

if [ "$m" = install ]; then
	[ -d .ssh ] || { mkdir .ssh && chmod 700 .ssh; } || exit 1
	[ -f "$f" ] || { : > "$f" && chmod 600 "$f"; } || exit 1
	has
	s=$?
	if [ $s = 0 ]; then echo ferrybox:present; exit 0; fi
	if [ $s != 1 ]; then echo "ferrybox: cannot read $f" >&2; exit 1; fi
	if [ -s "$f" ] && [ -n "$(tail -c 1 "$f")" ]; then echo >> "$f" || exit 1; fi
	{ printf '%s\n' "$k"; } >> "$f" || exit 1
	if command -v restorecon >/dev/null 2>&1; then restorecon -F .ssh "$f" >/dev/null 2>&1; fi
	echo ferrybox:added
	exit 0
fi

if [ ! -f "$f" ]; then echo ferrybox:absent; exit 0; fi
has
s=$?
if [ $s = 1 ]; then echo ferrybox:absent; exit 0; fi
if [ $s != 0 ]; then echo "ferrybox: cannot read $f" >&2; exit 1; fi
if [ -L "$f" ]; then echo ferrybox:link; exit 5; fi

c=$(awk -v act=count -v t="$t" -v b="$b" "$p" "$f") || exit 1
set -- $c
total=$1
removed=$2
if [ "$removed" -lt 1 ]; then echo "ferrybox: cannot read $f" >&2; exit 1; fi

r=$(mktemp "$f.ferrybox-XXXXXX") || { echo "ferrybox: cannot make a temporary file next to $f" >&2; exit 1; }
trap 'rm -f "$r"' EXIT
awk -v act=filter -v t="$t" -v b="$b" "$p" "$f" > "$r" || { echo "ferrybox: cannot write $r" >&2; exit 1; }
n=$(wc -l < "$r") || exit 1
if [ $((n + 0)) -ne $((total - removed)) ]; then
	echo "ferrybox: the new $f came out with $((n + 0)) lines, not $((total - removed)); nothing changed" >&2
	exit 1
fi
left=$(awk -v act=keys "$p" "$r") || exit 1
if [ "$left" = 0 ] && [ "$m" = uninstall ]; then echo ferrybox:last; exit 4; fi
mode=$(ls -ld "$f" | awk '{ s = substr($1, 2, 9); v = 0; for (i = 1; i <= 9; i++) { v = v * 2; if (substr(s, i, 1) ~ /[rwxst]/) v++ } printf "%o", v }')
case $mode in ''|*[!0-7]*) echo "ferrybox: cannot read the mode of $f" >&2; exit 1 ;; esac
chmod "$mode" "$r" || exit 1
mv -f "$r" "$f" || exit 1
if command -v restorecon >/dev/null 2>&1; then restorecon -F "$f" >/dev/null 2>&1; fi
echo ferrybox:removed
`

// remoteCommand is the command line given to ssh for mode. Only fixed text
// goes in it.
func remoteCommand(mode string) string {
	switch mode {
	case "install", "uninstall", "uninstall-force":
	default:
		panic(fmt.Sprintf("keys: bad remote mode %q", mode))
	}
	cmd, err := remotesh.Command(strings.Replace(remoteScript, "@MODE@", mode, 1))
	if err != nil {
		panic(err) // a fixed script
	}
	return cmd
}

// lineMatcher sets p to the awk program that finds a key's lines (type t,
// blob b) in authorized_keys as sshd reads them. act picks what it does:
// find (exit 0 if there is one), count (all lines, our lines), filter (every
// other line), mine (our lines), opts (none, "some <options>", forced: they
// have command=, or mixed: our lines differ) or keys (lines that hold a key).
const lineMatcher = `p='
function skipopts(l,   i, c, q) {
	q = 0
	for (i = 1; i <= length(l); i++) {
		c = substr(l, i, 1)
		if (q && c == "\\") { i++; continue }
		if (c == "\"") q = !q
		else if (!q && (c == " " || c == "\t")) break
	}
	return substr(l, i)
}
function hasopt(o, name,   i, c, q, w) {
	q = 0; w = ""
	for (i = 1; i <= length(o) + 1; i++) {
		c = i <= length(o) ? substr(o, i, 1) : ","
		if (q && c == "\\") { w = w c substr(o, i + 1, 1); i++; continue }
		if (c == "\"") q = !q
		if (!q && c == ",") {
			w = tolower(w)
			if (w == name || index(w, name "=") == 1) return 1
			w = ""
		} else w = w c
	}
	return 0
}
function ours(l,   n, f, r) {
	sub(/\r$/, "", l)
	sub(/^[ \t]+/, "", l)
	if (l == "" || substr(l, 1, 1) == "#") return 0
	n = split(l, f, /[ \t]+/)
	if (n >= 2 && f[1] == t && f[2] == b) return 1
	r = skipopts(l)
	if (hasopt(substr(l, 1, length(l) - length(r)), "cert-authority")) return 0
	sub(/^[ \t]+/, "", r)
	n = split(r, f, /[ \t]+/)
	return n >= 2 && f[1] == t && f[2] == b
}
function iskey(l) {
	sub(/\r$/, "", l)
	return l !~ /^[ \t]*(#|$)/
}
# optsof is the options before the key in one of our lines ("" for none).
function optsof(l,   f, r) {
	sub(/\r$/, "", l)
	sub(/^[ \t]+/, "", l)
	split(l, f, /[ \t]+/)
	if (f[1] == t && f[2] == b) return ""
	r = skipopts(l)
	return substr(l, 1, length(l) - length(r))
}
act == "find" { if (ours($0)) { found = 1; exit } }
act == "count" { total++; if (ours($0)) removed++ }
act == "filter" { if (!ours($0)) print }
act == "mine" { if (ours($0)) print }
act == "opts" { if (ours($0)) { o = optsof($0); if (seen++ && o != opts) mixed = 1; opts = o } }
act == "keys" { if (iskey($0)) keys++ }
END {
	if (act == "find") exit !found
	if (act == "count") print total + 0, removed + 0
	if (act == "keys") print keys + 0
	if (act == "opts") {
		if (mixed) print "mixed"
		else if (hasopt(opts, "command")) print "forced"
		else if (opts != "") print "some " opts
		else print "none"
	}
}'
`
