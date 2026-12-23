package main

import (
	"bufio"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/remotesh"
	"github.com/Phuzle/ferrybox/internal/setup"
	"github.com/Phuzle/ferrybox/internal/sync/pull"
)

// approveCommand makes the command that approves a draft in the daemon that
// has it: a development build names its own program, never the installed
// ferrybox, and a workspace that the program would not pick by itself is
// named too.
func approveCommand(workspace string) func(code string) string {
	program := "ferrybox"
	if ns.Default() != ns.Release {
		if exe, err := setup.Self(); err == nil {
			program = exe
		}
	}
	// Not ns.Name: the terminal may not have the daemon's environment.
	home, _ := os.UserHomeDir()
	return func(code string) string {
		return approveLine(program, filepath.Join(home, ns.Default()), workspace, code)
	}
}

func approveLine(program, usual, workspace, code string) string {
	quote := shellWord
	if runtime.GOOS == "windows" {
		quote = func(s string) string {
			if strings.Contains(s, " ") {
				return `"` + s + `"`
			}
			return s
		}
	}
	line := quote(program) + " approve "
	if workspace != usual {
		line += "-workspace " + quote(workspace) + " "
	}
	return line + code
}

// shellWord quotes s for sh, if it needs it.
func shellWord(s string) string {
	if s != "" && !strings.ContainsFunc(s, func(r rune) bool { return !plainRune(r) }) {
		return s
	}
	return remotesh.Quote(s)
}

func plainRune(r rune) bool {
	return r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("/._-:@+,", r)
}

// visible writes text from a browser so that it can do nothing in a
// terminal and hide nothing: plain words as they are, all else quoted, with
// every character that is not plain ASCII written out. Two spaces are too,
// as with enough of them a value would seem to go on as the next line.
func visible(s string) string {
	if s != "" && !strings.ContainsFunc(s, func(r rune) bool { return !plainRune(r) && !strings.ContainsRune("~=%[]", r) }) {
		return s
	}
	return strings.ReplaceAll(strconv.QuoteToASCII(s), "  ", `\x20\x20`)
}

func runApprove(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("approve", stderr)
	syncWS = ""
	fs.StringVar(&syncWS, "workspace", "", "workspace `dir` (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	pos, code, ok := syncArgs(fs, args, "[-workspace dir] <code>\n\nShows a backup that was filled in in the dashboard, and sets it up if you say yes.\nThe dashboard gives the code. A request ends after 15 minutes.", 1, 1, stderr)
	if !ok {
		return code
	}
	if !stdinIsTTY() {
		fmt.Fprintf(stderr, "%s: this asks a question: run it in a terminal\n", fs.Name())
		return exitError
	}
	fail := func(err error) int {
		// The daemon's words may repeat the browser's.
		fmt.Fprintf(stderr, "%s: %s\n", fs.Name(), printable(err.Error()))
		return exitError
	}
	path := "/v1/sync/approvals/" + url.PathEscape(pos[0])
	var a pull.Approval
	if err := syncCall(http.MethodGet, path, nil, &a); err != nil {
		return fail(err)
	}
	host, _ := os.Hostname()
	writeApproval(stdout, a, host)

	in := bufio.NewReader(keysStdin)
	for {
		fmt.Fprint(stdout, "Approve this? [y/N] ")
		line, err := in.ReadString('\n')
		if err != nil {
			fmt.Fprintf(stdout, "\nNothing was decided. The request waits until %s.\n", localTime(a.Expires))
			return exitError
		}
		switch strings.ToLower(strings.TrimSpace(line)) {
		case "y", "yes":
			if err := syncCall(http.MethodPost, path+"/approve", nil, nil); err != nil {
				return fail(fmt.Errorf("nothing was set up: %w", err))
			}
			fmt.Fprintf(stdout, "%s/%s is set up. Its first backup starts now: %s sync runs ls %s/%s\n", a.Draft.App, a.Draft.Job, prog, a.Draft.App, a.Draft.Job)
			return exitOK
		case "", "n", "no":
			if err := syncCall(http.MethodPost, path+"/refuse", nil, nil); err != nil {
				return fail(err)
			}
			fmt.Fprintln(stdout, "Refused. Nothing was set up.")
			return exitOK
		}
		fmt.Fprintln(stdout, "Please answer y or n.")
	}
}

// printable drops from a message what a terminal would act on.
func printable(s string) string {
	return strings.Map(func(r rune) rune {
		if !strconv.IsPrint(r) {
			return -1
		}
		return r
	}, s)
}

var sourceNames = map[string]string{"folder": "Folder", "file": "File", "sqlite": "SQLite file",
	pull.KindPostgres: "PostgreSQL", pull.KindMySQL: "MySQL", pull.KindMongoDB: "MongoDB", pull.KindRedis: "Redis"}

// writeApproval prints all that approving a would do. What needs a second
// look comes last, next to the question. thisHost is this machine's name.
func writeApproval(w io.Writer, a pull.Approval, thisHost string) {
	d := a.Draft
	here := d.Connection.Host == ""
	inContainer := d.Runtime == pull.RuntimeDocker
	where := thisMachine
	if !here {
		where = visible(d.Connection.Host)
	}
	isNew := func(is bool) string {
		if is {
			return " (new)"
		}
		return " (exists)"
	}
	fmt.Fprintf(w, "A browser asked to back up %s:\n\n", visible(d.App))
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	row := func(label, text string) { fmt.Fprintf(tw, "  %s\t%s\n", label, text) }
	host := where
	if a.Address != "" && a.Address != d.Connection.Host {
		host += ", which is " + visible(a.Address)
	}
	row("Host", host)
	row("Connection", visible(d.Connection.Name)+isNew(a.NewConnection))
	app := visible(d.App) + isNew(a.NewApp)
	switch d.Runtime {
	case pull.RuntimeDocker:
		app += ", in the container " + visible(d.Target)
	case pull.RuntimeHost:
		app += ", files on the host itself"
	default:
		app += ", run by " + visible(d.Runtime) + " as " + visible(d.Target)
	}
	row("App", app)
	row("Job", visible(d.Job)+" (new)")
	outside, sentTo := 0, []string{}
	for _, s := range d.Sources {
		label := sourceNames[s.Kind]
		if label == "" {
			label = "Unknown" // never the browser's words: they would set the width of the column
		}
		if s.Path != "" {
			text := visible(s.Path)
			if !inContainer {
				outside++
				text = "! " + text
			}
			row(label, text+", saved as "+visible(s.Name))
			continue
		}
		text := "every database"
		if s.Database != "" {
			text = "the database " + visible(s.Database)
		}
		if s.Host != "" {
			text = "! " + text + " on " + visible(s.Host)
		}
		if s.Port != 0 {
			text += ", port " + strconv.Itoa(s.Port)
		}
		if s.Container != "" {
			text += ", in the container " + visible(s.Container)
		}
		if s.User != "" {
			text += ", as " + visible(s.User)
		}
		env := s.PasswordEnv
		if s.URIEnv != "" {
			env = s.URIEnv
		}
		if env != "" {
			text += ", with the login in $" + visible(env)
		}
		if s.Tool != "" {
			text += ", with " + visible(s.Tool)
		}
		if s.Oplog {
			text += ", with the oplog"
		}
		row(label, text+", saved as "+visible(s.Name))
		if s.Host != "" {
			sentTo = append(sentTo, visible(s.Host))
		}
	}
	row("Runs", timingText(d.Schedule)+", and once now")
	switch {
	case d.Schedule.AlertAfter < 0:
		row("Late", "you are never told")
	case d.Schedule.AlertAfter > 0:
		row("Late", "after "+spanText(time.Duration(d.Schedule.AlertAfter)*time.Second)+" without a good backup")
	}
	row("Kept", fmt.Sprintf("%s, and always the newest %d", plural(d.KeepDays, "day", "days"), d.KeepLast))
	size := d.MaxBytes
	if size == 0 {
		size = pull.DefaultMaxBytes
	}
	row("Limit", fmt.Sprintf("%s of new data in a run", sizeText(size)))
	tw.Flush()
	fmt.Fprintln(w)

	note := func(format string, args ...any) { fmt.Fprintf(w, "  ! "+format+"\n", args...) }
	noted := true
	switch {
	case here:
		note("This reads from %s, as you.", thisMachine)
	case isHere(d.Connection.Host, thisHost) || isHere(a.Address, thisHost):
		note("The host %s is %s. This reads from it, as the user of that login.", where, thisMachine)
	default:
		noted = false
	}
	if outside > 0 {
		noted = true
		note("%s read from the host itself, not from inside a container. ferrybox cannot tell if they are the app's.", plural(outside, "path is", "paths are"))
	}
	for _, h := range sentTo {
		noted = true
		note("A database login is sent to %s, as seen from the app.", h)
	}
	if noted {
		fmt.Fprintln(w)
	}
	fmt.Fprintf(w, "%s in all. Say yes only if you filled this in yourself.\n", plural(len(d.Sources), "source", "sources"))
}

func plural(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return strconv.Itoa(n) + " " + many
}

var thisMachine = map[bool]string{true: "this Mac", false: "this machine"}[runtime.GOOS == "darwin"]

// isHere says whether host is a name or address of this machine.
func isHere(host, thisHost string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" {
		return false
	}
	if ip := net.ParseIP(strings.Trim(host, "[]")); ip != nil {
		if ip.IsLoopback() || ip.IsUnspecified() {
			return true
		}
		addrs, _ := net.InterfaceAddrs()
		for _, a := range addrs {
			if n, ok := a.(*net.IPNet); ok && n.IP.Equal(ip) {
				return true
			}
		}
		return false
	}
	short := func(s string) string { return strings.TrimSuffix(strings.ToLower(s), ".local") }
	return host == "localhost" || strings.HasSuffix(host, ".localhost") || thisHost != "" && short(host) == short(thisHost)
}
