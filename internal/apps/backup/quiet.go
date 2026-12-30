package backup

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"path"
	"regexp"
	"strings"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// A swap and the way back run as one command on the host, inside quietScript:
// it takes the host's lock as deployments, restarts and going back do (the
// protocol of T-114: apps.HostLock, flock -w 30 on fd 9, busy is the line
// ferrybox:busy and the answer 409 with apps.ErrDeploying), stops the
// environment's own web, worker and job containers (not its data services),
// runs the swap, and starts them again. fd 9 is kept away from every
// command it runs. It goes on when ferrybox stops or the link breaks (HUP
// is ignored and output goes to files first), so a swap that started also
// ends on the host; ferrybox looks at what is there when it starts again.

// ErrBusy: a deployment or another change holds the host (409 deploying).
var ErrBusy = fmt.Errorf("%w: a deployment or another change runs on the host; wait until it ends", apps.ErrDeploying)

// hostLock is the lock's file; a test sets its own.
var hostLock = apps.HostLock

// hostLockShell is apps.HostLockShell, the one text of the host's lock,
// for path (a test's own lock file; apps.HostLock on a host).
func hostLockShell(path string) string {
	return strings.Replace(apps.HostLockShell, apps.HostLock, path, 1)
}

// busyLine is what hostLockShell says when the host is busy.
const busyLine = "ferrybox:busy"

// warnPrefix starts a line on stdout that is a warning, not output.
const warnPrefix = "ferrybox-warning: "

// quietScript is the swap's wrapper for lock (apps.HostLock on a host). With
// an owner it first checks the host's OwnerFile, as every change on a host
// does ("ferrybox:owner" when another ferrybox manages it). With a key it
// leaves two files next to the lock: .swap-<key> holds its pid while it
// waits for and holds the lock, so settleScript can tell a swap that has
// not run yet from one that ended; .swap-<key>.stopped lists the app's
// containers while they are stopped, so a swap that was killed (or a host
// that restarted) leaves the list, and settleScript starts them again.
func quietScript(lock string, ownerKey ...string) string {
	owner, key := "", ""
	if len(ownerKey) > 0 {
		owner = ownerKey[0]
	}
	if len(ownerKey) > 1 {
		key = ownerKey[1]
	}
	var b strings.Builder
	b.WriteString(`set -u
trap '' HUP PIPE
app=$1 env=$2; shift 3
fail() { echo "ferrybox: $1" >&2; exit 1; }
command -v flock >/dev/null 2>&1 || fail "flock is not on the host"
`)
	if owner != "" {
		b.WriteString(ownerCheck(owner))
	}
	m := ""
	if key != "" {
		m = path.Join(path.Dir(lock), ".swap-"+key)
		b.WriteString(`m=` + m + `
echo $$ >"$m" || fail "could not write $m"
trap 'rm -f "$m"' EXIT
`)
	}
	b.WriteString(hostLockShell(lock) + `t=$(mktemp -d) || fail "no temporary folder"
trap 'rm -rf "$t"` + map[bool]string{true: ` "$m"`}[m != ""] + `' EXIT
ps=$(docker ps --filter "label=` + apps.LabelApp + `=$app" --filter "label=` + apps.LabelEnvironment + `=$env" --format '{{.ID}} {{.Label "com.docker.compose.project"}}' 2>"$t/e" 9>&-) ||
  fail "could not list the app's containers, so nothing was changed: $(tail -n 3 "$t/e")"
ids=$(printf '%s\n' "$ps" | awk -v d="${app}_${env}_data" 'NF && $2 != d { print $1 }')
if [ -n "$ids" ]; then
`)
	if m != "" {
		b.WriteString(`  printf '%s\n' $ids >"$m.stopped" || fail "could not write $m.stopped"
`)
	}
	b.WriteString(`  if ! docker stop $ids >/dev/null 2>"$t/e" 9>&-; then
    docker start $ids >/dev/null 2>&1 9>&-
`)
	if m != "" {
		b.WriteString(`    rm -f "$m.stopped"
`)
	}
	b.WriteString(`    fail "could not stop the app, so nothing was changed: $(tail -n 3 "$t/e")"
  fi
fi
"$@" >"$t/o" 2>"$t/e" 9>&-; rc=$?
if [ -n "$ids" ] && ! docker start $ids >/dev/null 2>&1 9>&-; then
  echo "` + warnPrefix + `the app did not start again: start it on the environment's page" >>"$t/o"
fi
`)
	if m != "" {
		b.WriteString(`rm -f "$m.stopped"
`)
	}
	b.WriteString(`cat "$t/o"; cat "$t/e" >&2
exit $rc
`)
	return b.String()
}

// ownerCheck ends a host script with "ferrybox:owner" unless the host's
// OwnerFile names owner (checked to be a plain id first).
func ownerCheck(owner string) string {
	return `grep -q '"id" *: *"` + owner + `"' ` + apps.OwnerFile + ` 2>/dev/null || { echo ferrybox:owner; exit 0; }
`
}

var ownerRE = regexp.MustCompile(`^[A-Za-z0-9_.-]{1,128}$`)

// settleScript is run after a swap whose end ferrybox did not see. Under
// the host's lock it says whether the swap with key may still run
// ("ferrybox:pending": its quietScript is alive and waits for the lock), and
// else starts what a cut-off swap left stopped ("ferrybox:started" or
// "ferrybox:notstarted"), then "ferrybox:known": what is on the server now is
// how it stays.
func settleScript(lock, owner, key string) string {
	m := path.Join(path.Dir(lock), ".swap-"+key)
	s := "set -u\n"
	if owner != "" {
		s += ownerCheck(owner)
	}
	return s + hostLockShell(lock) + `m=` + m + `
if [ -f "$m" ]; then
  p=$(cat "$m" 2>/dev/null)
  if [ -n "$p" ] && kill -0 "$p" 2>/dev/null; then echo ferrybox:pending; exit 0; fi
fi
if [ -s "$m.stopped" ]; then
  if docker start $(cat "$m.stopped") >/dev/null 2>&1 9>&-; then echo ferrybox:started; else echo ferrybox:notstarted; fi
fi
rm -f "$m" "$m.stopped"
echo ferrybox:known
`
}

// afterCut runs settleScript for t's environment: known says what is on the
// server now is final, warn what it did. A database that is not an app's
// (no environment, no host lock) is always known.
func (e *Engine) afterCut(ctx context.Context, t Target, key string) (known bool, warn []string, err error) {
	if t.App == "" && t.Environment == "" {
		return true, nil, nil
	}
	if !keyRE.MatchString(key) || (e.Owner != "" && !ownerRE.MatchString(e.Owner)) {
		return false, nil, refuse("the restore's key or this ferrybox's id is not one a swap handles")
	}
	var out bytes.Buffer
	// /bin/sh, not sh: a host login may treat a bare "sh -c" as the swap.
	if err := e.Run.Run(ctx, []string{"/bin/sh", "-c", settleScript(hostLock, e.Owner, key), "sh"}, nil, &out); err != nil {
		return false, nil, err
	}
	for _, l := range strings.Split(out.String(), "\n") {
		switch strings.TrimSpace(l) {
		case busyLine:
			return false, nil, ErrBusy
		case "ferrybox:owner":
			return false, nil, apps.ErrOtherOwner
		case "ferrybox:pending":
			return false, nil, nil
		case "ferrybox:started":
			warn = append(warn, "the swap was cut off with the app stopped; ferrybox started it again")
		case "ferrybox:notstarted":
			warn = append(warn, "the swap was cut off with the app stopped, and ferrybox could not start it: start it on the environment's page")
		case "ferrybox:known":
			return true, warn, nil
		}
	}
	return false, nil, fmt.Errorf("the host gave no answer ferrybox knows: %q", clip(out.String()))
}

var placeNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// quietRunner runs every command inside quietScript, for t's environment.
type quietRunner struct {
	r          Runner
	app, env   string
	owner, key string
	warn       *[]string
}

func (q quietRunner) Run(ctx context.Context, argv []string, stdin io.Reader, stdout io.Writer) error {
	if !placeNameRE.MatchString(q.app) || !placeNameRE.MatchString(q.env) {
		return refuse("the app or environment name %q/%q is not one a swap handles", clip(q.app), clip(q.env))
	}
	if (q.owner != "" && !ownerRE.MatchString(q.owner)) || (q.key != "" && !keyRE.MatchString(q.key)) {
		return refuse("the restore's key or this ferrybox's id is not one a swap handles")
	}
	var out bytes.Buffer
	err := q.r.Run(ctx, append([]string{"sh", "-c", quietScript(hostLock, q.owner, q.key), "sh", q.app, q.env, "--"}, argv...), stdin, &out)
	if err == nil {
		switch strings.TrimSpace(out.String()) {
		case busyLine:
			return ErrBusy
		case "ferrybox:owner":
			return apps.ErrOtherOwner
		}
	}
	for _, l := range strings.SplitAfter(out.String(), "\n") {
		if w, ok := strings.CutPrefix(strings.TrimRight(l, "\n"), warnPrefix); ok {
			if q.warn != nil {
				*q.warn = append(*q.warn, w)
			}
			continue
		}
		if stdout != nil {
			_, _ = io.WriteString(stdout, l)
		}
	}
	return err
}
