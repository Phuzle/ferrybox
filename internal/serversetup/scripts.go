package serversetup

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/remotesh"
)

// Where a run is on the server. Root only.
const (
	remoteDir = "/var/lib/ferrybox/setup"
	stateDir  = "/etc/ferrybox"
	stateFile = stateDir + "/setup.json"
)

const (
	minFreeKB = 100 << 10 // what a step needs at the least, in /var/lib
	stateSize = 64        // of a step's state file
	followFor = 5         // seconds a follow waits for news
	partSize  = 64 << 10  // of the log, per follow

	stepLimit  = time.Hour // a step that takes longer is ended by systemd
	guardLimit = 10 * time.Minute
)

// runner runs one step in its systemd unit. $1 is <run folder>/<name>:
// $1.d has the plugin's files, $1.env its values, $1.log takes the output,
// and $1.state says how it goes. That file has its full size from the start
// and is written over in place, so it works on a full disk too.
//
// $1.started is made once and never again: whatever ferrybox asks for twice
// because an answer was lost, a step's scripts run once. The lock lets one
// step run at a time on a server, whoever started it; the scripts do not get
// it, or a daemon that they start would keep it.
const runner = `#!/bin/sh
# ferrybox server setup: runs one step and writes down how it ended.
b=$1
cd "$b.d" || exit 1
umask 022
(set -C; : > "$b.started") 2>/dev/null || exit 1
put() { printf '%-63s\n' "$1" 1<>"$b.state"; }
exec </dev/null >>"$b.log" 2>&1
exec 9>/run/ferrybox-setup.lock
flock -n 9 || { put busy; exit 0; }
put running
HOME=/root
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
LC_ALL=C.UTF-8
export HOME PATH LC_ALL
. "$b.env"
sh ./check.sh 9>&-
c=$?
case $c in
0) put "end done"; exit 0 ;;
1) ;;
*) put "end check $c"; exit 0 ;;
esac
sh ./install.sh 9>&-
put "end install $?"
`

func runnerVersion() string {
	sum := sha256.Sum256([]byte(runner + launchScript))
	return hex.EncodeToString(sum[:])
}

// launchScript starts a step, or says that it was started before. Files are
// only looked at once they are whole.
const launchScript = `set -u
umask 077
ans() { printf 'ferrybox:%s\n' "$*"; exit 0; }
top=` + remoteDir + `
d=$top/@RUN@
b=$d/@NAME@
unit=@UNIT@
[ "$(id -u)" = 0 ] || ans noroot
[ -d /run/systemd/system ] && command -v systemd-run >/dev/null 2>&1 && command -v flock >/dev/null 2>&1 || ans nosystemd
[ ! -e "$b.started" ] || ans started
case $(systemctl is-active "$unit") in active|activating) ans started ;; esac
mkdir -p "$d" || ans nowrite
chmod 700 /var/lib/ferrybox/setup "$d" || ans nowrite
free=$(df -Pk "$d" | awk 'NR == 2 { print $4 }')
case $free in ''|*[!0-9]*) free=0 ;; esac
[ "$free" -ge @FREE@ ] || ans "full $((free / 1024))"
if systemctl list-units --plain --no-legend 'ferrybox-setup-*' | awk '$3 == "active" || $3 == "activating" { n++ } END { exit n == 0 }'; then ans busy; fi
w() {
	mkdir -p "${1%/*}" && printf '%s' "$2" > "$1" && [ "$(($(wc -c < "$1")))" -eq "$3" ] || ans nowrite
}
@FILES@
printf '%-` + "63" + `s\n' new > "$b.state" && [ "$(($(wc -c < "$b.state")))" -eq ` + "64" + ` ] || ans nowrite
: > "$b.log" || ans nowrite
sync "$d" 2>/dev/null
systemd-run --quiet --collect --unit="$unit" --description="ferrybox server setup: @NAME@" --property=Type=exec --property=RuntimeMaxSec=@LIMIT@ /bin/sh "$b.run" "$b" >/dev/null || {
	case $(systemctl is-active "$unit") in active|activating) ans started ;; esac
	[ ! -e "$b.started" ] || ans started
	ans nostart
}
ans started
`

// followScript says how a step goes and gives the next part of its log. The
// state is read before the log's size: what the step wrote before it ended
// is then in the log.
const followScript = `b=` + remoteDir + `/@RUN@/@NAME@
off=@OFF@
i=0
if [ ! -e "$b.state" ]; then echo ferrybox:none; exit 0; fi
while :; do
	a=$(systemctl is-active @UNIT@)
	s=$(head -c 63 "$b.state")
	n=$(($(wc -c < "$b.log")))
	[ "$n" -le "$off" ] || break
	case $s in end*|busy*) break ;; esac
	case $a in inactive|failed|unknown) break ;; esac # nothing: systemd itself restarts (an update of it)
	[ $i -lt @WAIT@ ] || break
	i=$((i + 1))
	sleep 1
done
g=no; [ ! -e "$b.started" ] || g=yes
echo ferrybox:step "unit=$a" "started=$g" "size=$n" "state=$s"
tail -c "+$((off + 1))" "$b.log" | head -c @PART@
`

const factsScript = `b=` + remoteDir + `/@RUN@/@NAME@
grep '^FERRYBOX_FACT [a-z_]*=' "$b.log" | tail -n 20 | cut -c 1-1000
`

const guardScript = `cd ` + remoteDir + `/@RUN@/@NAME@.d || exit 1
sh lib/guard.sh @CMD@ @ID@
`

const readStateScript = `if [ -f ` + stateFile + ` ]; then echo ferrybox:file; head -c 32768 ` + stateFile + `; else echo ferrybox:none; fi
`

const writeStateScript = `umask 022
mkdir -p ` + stateDir + ` || exit 1
t=` + stateFile + `.ferrybox-new
printf '%s' @TEXT@ > "$t" && [ "$(($(wc -c < "$t")))" -eq @SIZE@ ] || { rm -f "$t"; exit 1; }
chmod 644 "$t" && mv -f "$t" ` + stateFile + `
`

// Patterns of what ferrybox puts into the scripts' text. Everything else goes
// through remotesh.Quote.
var (
	runPattern  = regexp.MustCompile(`^[a-z0-9]{6,20}$`)
	namePattern = regexp.MustCompile(`^[a-z0-9]+(-[a-z0-9]+)*$`)
)

// unitOf is one try at one step on the server.
type unitOf struct {
	run     string
	step    string
	attempt int
}

// name is the try's files' name: the step's own, and with a number from the
// second try on.
func (u unitOf) name() string {
	if u.attempt > 1 {
		return u.step + "-" + strconv.Itoa(u.attempt)
	}
	return u.step
}

func (u unitOf) unit() string { return "ferrybox-setup-" + u.run + "-" + u.name() }

// guard is the id of its guard: a new one per try.
func (u unitOf) guard() string { return u.run + "-" + u.step + "-" + strconv.Itoa(max(1, u.attempt)) }

// fill puts the try's names into a script.
func (u unitOf) fill(script string, more ...string) (string, error) {
	if !runPattern.MatchString(u.run) || !namePattern.MatchString(u.step) {
		return "", fmt.Errorf("bad run %q or step %q", u.run, u.step)
	}
	return strings.NewReplacer(append([]string{"@RUN@", u.run, "@NAME@", u.name(), "@UNIT@", u.unit()}, more...)...).Replace(script), nil
}

// launch is the script that starts plugin p with env.
func (u unitOf) launch(p Plugin, env map[string]string, limit time.Duration) (string, error) {
	var files strings.Builder
	w := func(path, text string) {
		fmt.Fprintf(&files, "w \"$b\"%s %s %d\n", path, quote(text), len(text))
	}
	for _, f := range p.Files {
		if !filePattern.MatchString(f.Name) || strings.ContainsRune(f.Text, 0) {
			return "", fmt.Errorf("%s has a file ferrybox cannot send: %q", p.ID, f.Name)
		}
		w(".d/"+f.Name, f.Text)
	}
	e, err := envFile(env)
	if err != nil {
		return "", err
	}
	w(".env", e)
	w(".run", runner)
	// The files last: nothing in them is replaced.
	script, err := u.fill(launchScript, "@FREE@", strconv.Itoa(minFreeKB), "@LIMIT@", strconv.Itoa(int(limit.Seconds())))
	return strings.Replace(script, "@FILES@\n", files.String(), 1), err
}

var filePattern = regexp.MustCompile(`^(lib/)?[a-z0-9][a-z0-9-]*\.(sh|json)$`)

var envPattern = regexp.MustCompile(`^FB_[A-Z0-9_]+$`)

// envFile are the values as lines for sh, each quoted.
func envFile(env map[string]string) (string, error) {
	var b strings.Builder
	for _, k := range slices.Sorted(maps.Keys(env)) {
		v := env[k]
		if !envPattern.MatchString(k) || !valuePattern.MatchString(v) || len(v) > 4000 {
			return "", fmt.Errorf("the value of %s has a character that ferrybox does not send", k)
		}
		fmt.Fprintf(&b, "export %s=%s\n", k, quote(v))
	}
	return b.String(), nil
}

// valuePattern is what any value may be: no quotes, no $, no backslash,
// nothing a shell reads, whatever a script does with it.
var valuePattern = regexp.MustCompile(`^[A-Za-z0-9 ._:/@+,=%-]*$`)

func quote(s string) string { return remotesh.Quote(s) }
