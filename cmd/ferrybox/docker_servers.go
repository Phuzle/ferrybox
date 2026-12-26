package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/docker"
)

// dockerOn is the server that a docker command is about, "" for this computer.
var dockerOn string

// dockerOnFlag gives every docker command -on. The commands about the servers
// have their own words, and "alerts settings" had an -on before: there it goes
// after "docker".
func dockerOnFlag(fs *flag.FlagSet, name string) {
	if name != "docker" && !strings.HasPrefix(name, "docker ") || strings.HasPrefix(name, "docker servers") || name == "docker alerts settings" {
		return
	}
	fs.StringVar(&dockerOn, "on", dockerOn, "the `server` it is about, by its ssh name (default this computer)")
}

// dockerAt is a path of the daemon for the place that -on names.
func dockerAt(path string) string {
	if dockerOn == "" {
		return path
	}
	sep := "?"
	if strings.Contains(path, "?") {
		sep = "&"
	}
	return path + sep + "at=" + url.QueryEscape(dockerOn)
}

// dockerOnArg is what to add to a command that is suggested.
func dockerOnArg() string {
	if dockerOn == "" {
		return ""
	}
	return " -on " + dockerOn
}

// dockerThere is " on web1", or nothing for this computer.
func dockerThere() string {
	if dockerOn == "" {
		return ""
	}
	return " on " + dockerOn
}

var dockerServersCommands = []command{
	{"ls", "list this computer and the servers, with how Docker is there", dockerServersList},
	{"add", "look after Docker on a server too: add <ssh host>", dockerServersAdd},
	{"remove", "forget a server and its history here (asks first)", dockerServersRemove},
}

// dockerServers is `ls` when nothing else is said.
func dockerServers(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker servers", stderr)
	asJSON := fs.Bool("json", false, "print the list as JSON")
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: %s docker servers [-json] | <command> ...\n", prog)
		fmt.Fprintln(stderr, "The servers whose Docker ferrybox looks after, over ssh. Nothing is installed there.")
		fmt.Fprintf(stderr, "Every docker command takes -on <server>: %s docker containers -on web1\n", prog)
		writeCommands(stderr, dockerServersCommands)
		fs.PrintDefaults()
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() == 0 && *asJSON {
		return dockerServersList([]string{"-json"}, stdout, stderr)
	}
	return runCommand(fs, "docker servers", dockerServersCommands, stdout, stderr)
}

func dockerServersList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker servers ls", stderr)
	asJSON := fs.Bool("json", false, "print the list as JSON")
	if _, code, ok := syncArgs(fs, args, "[-json]", 0, 0, stderr); !ok {
		return code
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	var list docker.PlaceList
	if err := dockerPlaces(ctx, http.MethodGet, "", nil, &list); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, list)
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tDOCKER\tRUNNING\tSTOPPED\tPROBLEMS")
	for _, p := range list.Places {
		fmt.Fprintf(tw, "%s\t%s\t%d\t%d\t%d\n", p.Name, dockerHealth(p.Status), p.Containers.Running, p.Containers.Stopped, p.Containers.Problems)
	}
	tw.Flush()
	if len(list.Places) == 1 {
		fmt.Fprintf(stdout, "\nAdd a server: %s docker servers add <ssh host>\n", prog)
	}
	return exitOK
}

// dockerPlaces asks the daemon about the servers, which no -on changes.
func dockerPlaces(ctx context.Context, method, rest string, in, out any) error {
	on := dockerOn
	dockerOn = ""
	defer func() { dockerOn = on }()
	return dockerDo(ctx, method, "/v1/docker/places"+rest, in, out)
}

func dockerServersAdd(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker servers add", stderr)
	asJSON := fs.Bool("json", false, "print the server as JSON")
	pos, code, ok := syncArgs(fs, args, "[-json] <ssh host>\n\nConnects over ssh and looks whether Docker answers. It is added only if it does.\nNothing is installed or changed on the server.\n", 1, 1, stderr)
	if !ok {
		return code
	}
	if !*asJSON {
		fmt.Fprintf(stderr, "Connecting to %s. This can take half a minute.\n", pos[0])
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Minute)
	defer cancel()
	var p docker.Place
	if err := dockerPlaces(ctx, http.MethodPost, "", docker.NewPlace{Host: pos[0]}, &p); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, p)
	}
	running := strconv.Itoa(p.Containers.Running) + " containers run"
	if p.Containers.Running == 1 {
		running = "1 container runs"
	}
	running = " " + running + " there."
	if p.Status.Health == docker.Checking {
		running = "" // its first list is not here yet
	}
	fmt.Fprintf(stdout, "ferrybox looks after Docker on %s now.%s\nSee its containers: %s docker containers -on %s\n", p.At, running, prog, p.At)
	return exitOK
}

// composeOfServer are the projects on a server that were started from here.
func composeOfServer(host string) (string, error) {
	on := dockerOn
	dockerOn = host
	defer func() { dockerOn = on }()
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	var list docker.ComposeList
	if err := dockerDo(ctx, http.MethodGet, composePath, nil, &list); err != nil {
		return "", err
	}
	var names []string
	for _, p := range list.Projects {
		names = append(names, p.Name)
	}
	return strings.Join(names, ", "), nil
}

func dockerServersRemove(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("docker servers remove", stderr)
	yes := fs.Bool("y", false, "do not ask")
	pos, code, ok := syncArgs(fs, args, "[-y] <server>\n\nForgets the server, with its charts, alerts and rules here. Nothing changes on\nthe server.\n", 1, 1, stderr)
	if !ok {
		return code
	}
	if !*yes {
		if !stdinIsTTY() {
			fmt.Fprintf(stderr, "%s: this cannot be undone, so it needs -y without a terminal\n", fs.Name())
			return exitError
		}
		if files, err := composeOfServer(pos[0]); err != nil {
			fmt.Fprintln(stderr, "The compose files of projects that were started there from here go too.")
		} else if files != "" {
			fmt.Fprintf(stderr, "The compose files of %s go too. These projects stay on the server, and ferrybox cannot change them after that.\n", files)
		}
		if !confirm(stderr, fmt.Sprintf("Forget %s, with its charts, alerts and rules here? Nothing changes on the server.", pos[0])) {
			return exitError
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Minute)
	defer cancel()
	if err := dockerPlaces(ctx, http.MethodDelete, "/"+url.PathEscape(pos[0]), nil, nil); err != nil {
		return syncFail(fs, stderr, err)
	}
	fmt.Fprintf(stdout, "ferrybox forgot %s. Nothing changed there.\n", pos[0])
	return exitOK
}
