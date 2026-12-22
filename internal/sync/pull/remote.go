package pull

import (
	_ "embed"
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/Phuzle/ferrybox/internal/remotesh"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// What runs on the server. The scripts are fixed text; the only values put
// into them are the container, process or unit name and the Node path, each
// checked and quoted. Everything else about a backup (paths, names) goes over
// stdin as JSON, where no shell sees it.
var (
	//go:embed remote/loader.js
	loaderJS string
	//go:embed remote/find.sh
	findSh string
	//go:embed remote/docker.sh
	dockerSh string
	// For servers without Node or bun (stream.go).
	//go:embed remote/folder.sh
	folderSh string
	//go:embed remote/file.sh
	fileSh string
	//go:embed remote/sqlite.sh
	sqliteSh string
	//go:embed remote/inner.sh
	innerSh string
)

// holdSh keeps the login open for the daemon's own commands (stream.go),
// until it closes stdin.
const holdSh = "while read -r _; do :; done"

// How an app runs on its server.
const (
	RuntimeDocker  = "docker"
	RuntimePM2     = "pm2"
	RuntimeSystemd = "systemd"
	RuntimeHost    = "host" // no process to look at: files on the host
)

var (
	pm2RE  = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@:-]{0,99}$`)
	unitRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.@:\\-]{0,254}$`)
)

func checkTarget(runtime, target string) error {
	switch runtime {
	case RuntimeDocker:
		return sshm.ValidContainer(target)
	case RuntimePM2:
		if !pm2RE.MatchString(target) {
			return fmt.Errorf("%q is not a pm2 process name ferrybox takes (letters, digits, _ . @ : -)", target)
		}
	case RuntimeSystemd:
		if !unitRE.MatchString(target) {
			return fmt.Errorf("%q is not a systemd unit name", target)
		}
	case RuntimeHost:
		if target != "" {
			return errors.New("an app that is just files on the host has no container, process or unit")
		}
	default:
		return fmt.Errorf("%q is not a runtime: docker, pm2, systemd or host", runtime)
	}
	return nil
}

// checkPath checks a path on a server: absolute, or in the login's home.
func checkPath(p string) error {
	if !strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "~/") {
		return fmt.Errorf("%q is not a full path: start it with / or ~/", p)
	}
	if len(p) > 4096 || strings.ContainsFunc(p, func(r rune) bool { return r < 0x20 || r == 0x7f }) {
		return fmt.Errorf("%q has a control character or is too long", p)
	}
	return nil
}

// stripComments drops a script's comment lines: they are for the reader of
// this repository, and the script travels on a command line.
func stripComments(s, mark string) string {
	var out []string
	for _, l := range strings.Split(s, "\n") {
		if t := strings.TrimSpace(l); t != "" && !strings.HasPrefix(t, mark) {
			out = append(out, strings.TrimLeft(l, " \t"))
		}
	}
	return strings.Join(out, "\n") + "\n"
}

// clientScript is the sh script that starts the client for app.
func clientScript(app App) (string, error) {
	if err := checkTarget(app.Runtime, app.Target); err != nil {
		return "", err
	}
	if app.Node != "" {
		if err := checkPath(app.Node); err != nil || strings.HasPrefix(app.Node, "~") {
			return "", fmt.Errorf("the Node path %q is not a full path", app.Node)
		}
	}
	q := remotesh.Quote
	loader := stripComments(loaderJS, "//")
	find := "LOADER=" + q(loader) + "\nNODE=" + q(app.Node) + "\n"
	body := stripComments(findSh, "#")
	switch app.Runtime {
	case RuntimeDocker:
		// PID 1 is the app, and the client looks at it (appProcess in pull.ts).
		// It starts in /: the image's own folder may be the app user's to
		// write, and bun runs what a bunfig.toml there names.
		run := stripComments(dockerSh, "#")
		args := `"$D" exec -i -w / -e NODE_OPTIONS= -e BUN_OPTIONS= -e NODE_PATH= -e FERRYBOX_PULL_PID=1 ` + q(app.Target) + " "
		if app.Node != "" {
			// Straight to Node: the image may have no shell.
			return run + "exec " + args + q(app.Node) + " -e " + q(loader) + "\n", nil
		}
		// An image without a shell is read from outside (docker cp), over
		// this same login.
		return run + args + "sh -c " + q(find+"PID=1\n"+body) + "\nc=$?\n" +
			"case $c in 126 | 127) echo; echo FBX:noshell; " + holdSh + " ;; esac\nexit $c\n", nil
	case RuntimePM2:
		// pm2 keeps <name>-<id>.pid for each process.
		find += `PID=
for f in "${PM2_HOME:-$HOME/.pm2}/pids/"` + q(app.Target) + `-*.pid; do
n=${f##*-}
case ${n%.pid} in *[!0-9]* | "") continue ;; esac
[ -r "$f" ] && PID=$(cat "$f") && break
done
`
	case RuntimeSystemd:
		find += "PID=$(systemctl show -p MainPID --value -- " + q(app.Target) + " 2>/dev/null </dev/null)\n"
	default:
		find += "PID=\n"
	}
	// The client reads its outbox's place from the app's own environment.
	return find + `case $PID in *[!0-9]* | "" | 0) PID= ;; *) export FERRYBOX_PULL_PID="$PID" ;; esac` + "\n" + body, nil
}
