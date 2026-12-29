package backup

import (
	"bytes"
	"context"
	"fmt"
	"io"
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

func quietScript(lock string) string {
	return `set -u
trap '' HUP PIPE
app=$1 env=$2; shift 3
fail() { echo "ferrybox: $1" >&2; exit 1; }
command -v flock >/dev/null 2>&1 || fail "flock is not on the host"
` + hostLockShell(lock) + `t=$(mktemp -d) || fail "no temporary folder"
trap 'rm -rf "$t"' EXIT
ids=$(docker ps --filter "label=` + apps.LabelApp + `=$app" --filter "label=` + apps.LabelEnvironment + `=$env" --format '{{.ID}} {{.Label "com.docker.compose.project"}}' 9>&- | awk -v d="${app}_${env}_data" '$2 != d { print $1 }')
if [ -n "$ids" ]; then
  if ! docker stop $ids >/dev/null 2>"$t/e" 9>&-; then
    docker start $ids >/dev/null 2>&1 9>&-
    fail "could not stop the app, so nothing was changed: $(tail -n 3 "$t/e")"
  fi
fi
"$@" >"$t/o" 2>"$t/e" 9>&-; rc=$?
if [ -n "$ids" ] && ! docker start $ids >/dev/null 2>&1 9>&-; then
  echo "` + warnPrefix + `the app did not start again: start it on the environment's page" >>"$t/o"
fi
cat "$t/o"; cat "$t/e" >&2
exit $rc
`
}

var placeNameRE = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,62}$`)

// quietRunner runs every command inside quietScript, for t's environment.
type quietRunner struct {
	r        Runner
	app, env string
	warn     *[]string
}

func (q quietRunner) Run(ctx context.Context, argv []string, stdin io.Reader, stdout io.Writer) error {
	if !placeNameRE.MatchString(q.app) || !placeNameRE.MatchString(q.env) {
		return refuse("the app or environment name %q/%q is not one a swap handles", clip(q.app), clip(q.env))
	}
	var out bytes.Buffer
	err := q.r.Run(ctx, append([]string{"sh", "-c", quietScript(hostLock), "sh", q.app, q.env, "--"}, argv...), stdin, &out)
	if err == nil && strings.TrimSpace(out.String()) == busyLine {
		return ErrBusy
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
