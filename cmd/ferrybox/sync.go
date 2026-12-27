package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/sync/pull"
)

var syncCommands = []command{
	{"connections", "the servers backups are pulled from", syncGroup("connections", &syncConnectionsCommands)},
	{"apps", "the apps that ferrybox fetches over ssh, and how each runs on its server", syncGroup("apps", &syncAppsCommands)},
	{"jobs", "what is backed up of an app: folders, files, databases", syncGroup("jobs", &syncJobsCommands)},
	{"schedule", "when jobs run by themselves, and when a missing backup is late", syncGroup("schedule", &syncScheduleCommands)},
	{"check", "log in and check that an app can be backed up; copies nothing", syncCheck},
	{"run", "back up a job now, and follow it", syncRun},
	{"runs", "list runs, read a run's log, cancel one", syncGroup("runs", &syncRunsCommands)},
	{"test", "restore a backup to a private folder, look whether it works, and delete it", syncTest},
	{"tests", "how test restores went, and how often apps are tested", syncGroup("tests", &syncTestsCommands)},
}

var (
	syncConnectionsCommands = []command{
		{"add", "add a server: add <name> <ssh host>, or add <name> -here", syncConnectionsAdd},
		{"ls", "list them", syncConnectionsList},
		{"rm", "remove one no app uses", syncConnectionsRemove},
	}
	syncAppsCommands = []command{
		{"add", "add an app, or change how it is reached", syncAppsAdd},
		{"ls", "list the apps with their jobs and last runs", syncAppsList},
		{"rm", "stop pulling an app; its backups stay", syncAppsRemove},
	}
	syncJobsCommands = []command{
		{"add", "add a job, or change what it backs up", syncJobsAdd},
		{"rm", "remove a job; its backups stay", syncJobsRemove},
	}
	syncRunsCommands = []command{
		{"ls", "list runs, newest first: ls [app[/job]]", syncRunsList},
		{"log", "print a run's log: log <id>", syncRunsLog},
		{"cancel", "cancel a run: cancel <id>", syncRunsCancel},
	}
	syncWS string
	// syncPoll is how often `sync run` asks how the run is doing.
	syncPoll = 500 * time.Millisecond
)

func runSync(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("sync", stderr)
	fs.StringVar(&syncWS, "workspace", "", "workspace `dir` (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" sync [-workspace dir] <command> ...")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Backs up apps on your servers: "+prog+" serve logs in with ssh and fetches what changed.")
		fmt.Fprintln(stderr, "Nothing is installed or left listening there. With Node 20 or newer, or bun, only what changed is sent.")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "  "+prog+" sync connections add vps my-ssh-host")
		fmt.Fprintln(stderr, "  "+prog+" sync apps add shop -on vps -docker shop-web")
		fmt.Fprintln(stderr, "  "+prog+" sync jobs add shop/data -folder uploads=/app/uploads -sqlite db=/app/data/app.db")
		fmt.Fprintln(stderr, "  "+prog+" sync check shop")
		fmt.Fprintln(stderr, "  "+prog+" sync run shop/data")
		fmt.Fprintln(stderr, "  "+prog+" sync schedule set shop/data -daily 03:00")
		fmt.Fprintln(stderr, "  "+prog+" sync test shop/data")
		fmt.Fprintln(stderr)
		writeCommands(stderr, syncCommands)
	}
	syncWS = ""
	if code, ok := parse(fs, args); !ok {
		return code
	}
	return runCommand(fs, "sync", syncCommands, stdout, stderr)
}

// syncGroup runs one of a group's subcommands; alone it is `ls` where there
// is one. The table is a pointer: it is filled in after this is made.
func syncGroup(name string, cmds *[]command) func([]string, io.Writer, io.Writer) int {
	return func(args []string, stdout, stderr io.Writer) int {
		fs := newFlagSet("sync "+name, stderr)
		fs.Usage = func() {
			fmt.Fprintf(stderr, "Usage: %s sync %s <command> ...\n", prog, name)
			writeCommands(stderr, *cmds)
		}
		if code, ok := parse(fs, args); !ok {
			return code
		}
		return runCommand(fs, "sync "+name, *cmds, stdout, stderr)
	}
}

func runCommand(fs *flag.FlagSet, name string, cmds []command, stdout, stderr io.Writer) int {
	args := fs.Args()
	if len(args) == 0 {
		for _, c := range cmds {
			if c.name == "ls" {
				return c.run(nil, stdout, stderr)
			}
		}
		fs.Usage()
		return exitUsage
	}
	for _, c := range cmds {
		if c.name == args[0] {
			return c.run(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintf(stderr, prog+" %s: unknown command %q\n", name, args[0])
	return exitUsage
}

// syncArgs parses flags and want positional arguments (fewer when optional),
// in any order: `add shop -on vps`.
func syncArgs(fs *flag.FlagSet, args []string, usage string, min, max int, stderr io.Writer) (pos []string, code int, ok bool) {
	fs.Usage = func() {
		fmt.Fprintf(stderr, "Usage: %s %s\n", fs.Name(), usage)
		fs.PrintDefaults()
	}
	for {
		if code, ok := parse(fs, args); !ok {
			return nil, code, false
		}
		if fs.NArg() == 0 {
			break
		}
		pos, args = append(pos, fs.Arg(0)), fs.Args()[1:]
	}
	if len(pos) < min || len(pos) > max {
		fs.Usage()
		return nil, exitUsage, false
	}
	return pos, 0, true
}

// syncDo sends one request to the daemon.
func syncDo(ctx context.Context, method, path string, in, out any) error {
	ws, err := daemon.ResolveWorkspace(syncWS)
	if err != nil {
		return err
	}
	return api.NewSocketClient(ws.SocketPath()).Do(ctx, method, path, in, out)
}

// syncCall is syncDo with a time limit, for all but what waits on a server.
func syncCall(method, path string, in, out any) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	return syncDo(ctx, method, path, in, out)
}

func syncFail(fs *flag.FlagSet, stderr io.Writer, err error) int {
	fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
	return exitError
}

func syncConnectionsAdd(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("sync connections add", stderr)
	here := fs.Bool("here", false, "this machine, without ssh")
	pos, code, ok := syncArgs(fs, args, "<name> <ssh host> | <name> -here", 1, 2, stderr)
	if !ok {
		return code
	}
	if (len(pos) == 2) == *here {
		fs.Usage()
		return exitUsage
	}
	host, where := "", "this machine"
	if !*here {
		host, where = pos[1], pos[1]
	}
	if err := syncCall(http.MethodPost, "/v1/sync/connections", map[string]string{"name": pos[0], "host": host}, nil); err != nil {
		return syncFail(fs, stderr, err)
	}
	fmt.Fprintf(stdout, "Added %s (%s).\n", pos[0], where)
	return exitOK
}

func syncConnectionsList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("sync connections ls", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	if _, code, ok := syncArgs(fs, args, "[-json]", 0, 0, stderr); !ok {
		return code
	}
	var resp struct {
		Connections []pull.Connection `json:"connections"`
	}
	if err := syncCall(http.MethodGet, "/v1/sync/connections", nil, &resp); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, resp.Connections)
	}
	if len(resp.Connections) == 0 {
		fmt.Fprintln(stdout, "No connections yet. Add one: "+prog+" sync connections add <name> <ssh host>")
		return exitOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "NAME\tHOST\tAPPS")
	for _, c := range resp.Connections {
		host := c.Host
		if host == "" {
			host = "(this machine)"
		}
		fmt.Fprintf(tw, "%s\t%s\t%d\n", c.Name, host, c.Apps)
	}
	tw.Flush()
	return exitOK
}

func syncConnectionsRemove(args []string, stdout, stderr io.Writer) int {
	return syncRemove("sync connections rm", "<name>", args, stdout, stderr, func(n string) (string, error) {
		return "/v1/sync/connections/" + url.PathEscape(n), nil
	})
}

func syncRemove(name, usage string, args []string, stdout, stderr io.Writer, path func(string) (string, error)) int {
	fs := newFlagSet(name, stderr)
	pos, code, ok := syncArgs(fs, args, usage, 1, 1, stderr)
	if !ok {
		return code
	}
	p, err := path(pos[0])
	if err == nil {
		err = syncCall(http.MethodDelete, p, nil, nil)
	}
	if err != nil {
		return syncFail(fs, stderr, err)
	}
	fmt.Fprintf(stdout, "Removed %s.\n", pos[0])
	return exitOK
}

func syncAppsAdd(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("sync apps add", stderr)
	on := fs.String("on", "", "the `connection` it is reached over")
	docker := fs.String("docker", "", "it runs in this `container`")
	pm2 := fs.String("pm2", "", "it is this pm2 `process`")
	systemd := fs.String("systemd", "", "it is this systemd `unit`")
	host := fs.Bool("host", false, "just files on the server")
	node := fs.String("node", "", "full `path` of the Node or bun to use there (default: found by itself). It runs as the user of the login,\nso it must not be a file others can write")
	pos, code, ok := syncArgs(fs, args, "<app> -on <connection> (-docker <container> | -pm2 <process> | -systemd <unit> | -host) [-node <path>]", 1, 1, stderr)
	if !ok {
		return code
	}
	in := map[string]string{"connection": *on, "node": *node}
	kinds := 0
	for kind, target := range map[string]string{pull.RuntimeDocker: *docker, pull.RuntimePM2: *pm2, pull.RuntimeSystemd: *systemd} {
		if target != "" {
			in["runtime"], in["target"] = kind, target
			kinds++
		}
	}
	if *host {
		in["runtime"] = pull.RuntimeHost
		kinds++
	}
	if kinds != 1 || *on == "" {
		fs.Usage()
		return exitUsage
	}
	if err := syncCall(http.MethodPut, "/v1/sync/pulls/"+url.PathEscape(pos[0]), in, nil); err != nil {
		return syncFail(fs, stderr, err)
	}
	fmt.Fprintf(stdout, "Saved %s. Say what to back up: %s sync jobs add %s/<job> -folder <name>=<path>\n", pos[0], prog, pos[0])
	return exitOK
}

func syncAppsList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("sync apps ls", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	if _, code, ok := syncArgs(fs, args, "[-json]", 0, 0, stderr); !ok {
		return code
	}
	var resp struct {
		Apps []pull.App `json:"apps"`
	}
	if err := syncCall(http.MethodGet, "/v1/sync/pulls", nil, &resp); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, resp.Apps)
	}
	if len(resp.Apps) == 0 {
		fmt.Fprintln(stdout, "No apps are pulled yet. See "+prog+" sync -h.")
		return exitOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "APP/JOB\tON\tRUNS AS\tSOURCES\tLAST RUN")
	for _, a := range resp.Apps {
		as := strings.TrimSpace(a.Runtime + " " + a.Target)
		if len(a.Jobs) == 0 {
			fmt.Fprintf(tw, "%s\t%s\t%s\t(no job yet)\t-\n", a.Tenant, a.Connection, as)
		}
		for _, j := range a.Jobs {
			var src []string
			for _, s := range j.Sources {
				src = append(src, s.Name+"="+s.What())
			}
			last := "-"
			if j.LastRun != nil {
				last = j.LastRun.State + " " + localTime(j.LastRun.Started)
			}
			fmt.Fprintf(tw, "%s/%s\t%s\t%s\t%s\t%s\n", a.Tenant, j.Job, a.Connection, as, strings.Join(src, ", "), last)
		}
	}
	tw.Flush()
	return exitOK
}

func localTime(s string) string {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil {
		return s
	}
	return t.Local().Format("2006-01-02 15:04:05")
}

func syncAppsRemove(args []string, stdout, stderr io.Writer) int {
	return syncRemove("sync apps rm", "<app>", args, stdout, stderr, func(n string) (string, error) {
		return "/v1/sync/pulls/" + url.PathEscape(n), nil
	})
}

// jobPath is the API path of an app/job.
func jobPath(ref string) (string, error) {
	app, job, ok := strings.Cut(ref, "/")
	if !ok || app == "" || job == "" {
		return "", fmt.Errorf("%q is not <app>/<job>", ref)
	}
	return "/v1/sync/pulls/" + url.PathEscape(app) + "/jobs/" + url.PathEscape(job), nil
}

func syncJobsAdd(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("sync jobs add", stderr)
	var srcs []pull.Source
	for _, k := range []struct{ kind, usage string }{
		{"folder", "back up a folder: `name=path`; may be repeated"},
		{"file", "back up one file: `name=path`; may be repeated"},
		{"sqlite", "back up a live SQLite database: `name=path`; may be repeated"},
	} {
		fs.Func(k.kind, k.usage, func(v string) error {
			name, path, ok := strings.Cut(v, "=")
			if !ok || path == "" {
				return errors.New("want name=path")
			}
			srcs = append(srcs, pull.Source{Kind: k.kind, Name: name, Path: path})
			return nil
		})
	}
	for _, k := range []struct{ kind, usage string }{
		{pull.KindPostgres, "dump a PostgreSQL database with pg_dump: `name=database`; may be repeated"},
		{pull.KindMySQL, "dump a MySQL or MariaDB database with its own tool: `name=database`; may be repeated"},
		{pull.KindMongoDB, "dump MongoDB with mongodump: `name[=database]`, every database without one; may be repeated"},
		{pull.KindRedis, "dump a Redis server with redis-cli: `name`; may be repeated"},
	} {
		fs.Func(k.kind, k.usage, func(v string) error {
			name, db, _ := strings.Cut(v, "=")
			srcs = append(srcs, pull.Source{Kind: k.kind, Name: name, Database: db})
			return nil
		})
	}
	var opts databaseOptions
	opts.flags(fs)
	maxSize := fs.String("max-size", "", "stop a run that stores more new data than this `size`, such as 200G (default 50G)")
	pos, code, ok := syncArgs(fs, args, "<app>/<job> (-folder | -file | -sqlite) <name>=<path>... (-postgres | -mysql) <name>=<database>... -mongodb <name>... -redis <name>... [<database options>] [-for <name> <database options>]... [-max-size <size>]", 1, 1, stderr)
	if !ok {
		return code
	}
	path, err := jobPath(pos[0])
	var limit int64
	if err == nil && *maxSize != "" {
		limit, err = parseSize(*maxSize)
	}
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
		return exitUsage
	}
	if len(srcs) == 0 {
		fs.Usage()
		return exitUsage
	}
	if err := opts.apply(srcs); err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
		return exitUsage
	}
	if err := syncCall(http.MethodPut, path, map[string]any{"sources": srcs, "maxBytes": limit}, nil); err != nil {
		return syncFail(fs, stderr, err)
	}
	app, _, _ := strings.Cut(pos[0], "/")
	fmt.Fprintf(stdout, "Saved %s. Check it: %s sync check %s. Back it up: %s sync run %s\n", pos[0], prog, app, prog, pos[0])
	return exitOK
}

// databaseOption is one option of -container and the like. name is the
// source it is for, or "" for every one that takes it.
type databaseOption struct {
	name, flag string
	kind       string // the only kind that takes it, or ""
	set        func(*pull.Source)
}

// databaseOptions are the options of a job's databases, in the order given.
// After -for they are for one source.
type databaseOptions struct {
	name  string
	named []string
	list  []databaseOption
}

func (o *databaseOptions) flags(fs *flag.FlagSet) {
	text := func(flag, kind, usage string, set func(s *pull.Source, v string)) {
		fs.Func(flag, usage, func(v string) error {
			o.list = append(o.list, databaseOption{o.name, flag, kind, func(s *pull.Source) { set(s, v) }})
			return nil
		})
	}
	text("container", "", "databases: run the dump tool in this `container` (an app added with -docker always uses its own)", func(s *pull.Source, v string) { s.Container = v })
	text("host", "", "databases: the server's `host`, as seen from where the tool runs", func(s *pull.Source, v string) { s.Host = v })
	fs.Func("port", "databases: the server's `port`", func(v string) error {
		n, err := strconv.ParseUint(v, 10, 16)
		if err != nil || n == 0 {
			return errors.New("want a number from 1 to 65535")
		}
		o.list = append(o.list, databaseOption{o.name, "port", "", func(s *pull.Source) { s.Port = int(n) }})
		return nil
	})
	text("user", "", "databases: the `user` to log in as (default: the one the container's variables name)", func(s *pull.Source, v string) { s.User = v })
	text("password-env", "", "databases: the environment `variable` that holds the password where the tool runs; never the password.\nIf it is empty there, <variable>_FILE may name a file with it", func(s *pull.Source, v string) { s.PasswordEnv = v })
	text("uri-env", pull.KindMongoDB, "MongoDB: the environment `variable` that holds a mongodb:// URI where the tool runs, instead of host, port, user and password; never the URI", func(s *pull.Source, v string) { s.URIEnv = v })
	text("tool", pull.KindMySQL, "MySQL and MariaDB: the dump `tool`, mysqldump or mariadb-dump (default: the one that is there)", func(s *pull.Source, v string) { s.Tool = v })
	fs.BoolFunc("oplog", "MongoDB: also record writes made during the dump; needs a replica set, and every database", func(v string) error {
		on, err := strconv.ParseBool(v)
		if err != nil {
			return errors.New("want true or false")
		}
		o.list = append(o.list, databaseOption{o.name, "oplog", pull.KindMongoDB, func(s *pull.Source) { s.Oplog = on }})
		return nil
	})
	fs.Func("for", "databases: the options after this are for the source of this `name` only, such as a login of its own; may be repeated", func(v string) error {
		if v == "" {
			return errors.New("want the name of a database")
		}
		o.name, o.named = v, append(o.named, v)
		return nil
	})
}

// apply sets the options on srcs. Those for one source come after those for
// all, and win.
func (o *databaseOptions) apply(srcs []pull.Source) error {
	isDB := func(s pull.Source) bool { return s.Path == "" }
	for _, name := range o.named {
		if !slices.ContainsFunc(srcs, func(s pull.Source) bool { return s.Name == name && isDB(s) }) {
			return fmt.Errorf("-for %s: no database of this job has that name", name)
		}
	}
	for _, all := range []bool{true, false} {
		for _, d := range o.list {
			if (d.name == "") != all {
				continue
			}
			used := false
			for i := range srcs {
				if s := &srcs[i]; isDB(*s) && (d.name == "" || d.name == s.Name) && (d.kind == "" || d.kind == s.Kind) {
					d.set(s)
					used = true
				}
			}
			if !used {
				what := "a database"
				if d.kind != "" {
					what = "a " + d.kind + " source"
				}
				return fmt.Errorf("-%s is for %s, and there is none it could be for", d.flag, what)
			}
		}
	}
	return nil
}

// parseSize reads "500M", "200G" or "1T" (powers of 1024).
func parseSize(s string) (int64, error) {
	n := strings.TrimSuffix(strings.TrimSuffix(strings.ToUpper(s), "B"), "I")
	shift := 0
	if n != "" {
		if i := strings.IndexByte("KMGT", n[len(n)-1]); i >= 0 {
			n, shift = n[:len(n)-1], 10*(i+1)
		}
	}
	v, err := strconv.ParseInt(n, 10, 64)
	if err != nil || v < 1 || v > (1<<62)>>shift {
		return 0, fmt.Errorf("%q is not a size, such as 500M or 200G", s)
	}
	return v << shift, nil
}

func syncJobsRemove(args []string, stdout, stderr io.Writer) int {
	return syncRemove("sync jobs rm", "<app>/<job>", args, stdout, stderr, jobPath)
}

func syncCheck(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("sync check", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	pos, code, ok := syncArgs(fs, args, "<app>", 1, 1, stderr)
	if !ok {
		return code
	}
	ctx, stop := logFollowContext()
	defer stop()
	var res pull.CheckResult
	if err := syncDo(ctx, http.MethodPost, "/v1/sync/pulls/"+url.PathEscape(pos[0])+"/check", nil, &res); err != nil {
		return syncFail(fs, stderr, err)
	}
	code = exitOK
	if !res.OK {
		code = exitError
	}
	if *asJSON {
		if c := printJSON(stdout, stderr, res); c != exitOK {
			return c
		}
		return code
	}
	if res.Mode == "stream" {
		fmt.Fprintf(stdout, "ok    login\nnote  %s\n", res.Runtime)
	} else if res.Runtime != "" {
		fmt.Fprintf(stdout, "ok    login and client (%s)\n", res.Runtime)
	}
	for _, s := range res.Sources {
		word := "ok   "
		if !s.OK {
			word = "FAIL "
		}
		fmt.Fprintf(stdout, "%s %s: %s\n", word, s.Name, s.Detail)
	}
	if res.Error != "" {
		fmt.Fprintf(stdout, "FAIL  %s\n", res.Error)
	}
	return code
}

type runLog struct {
	Run   pull.Run       `json:"run"`
	Lines []pull.LogLine `json:"lines"`
}

func syncRun(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("sync run", stderr)
	detach := fs.Bool("d", false, "do not follow it")
	pos, code, ok := syncArgs(fs, args, "<app>/<job> [-d]", 1, 1, stderr)
	if !ok {
		return code
	}
	path, err := jobPath(pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
		return exitUsage
	}
	var run pull.Run
	if err := syncCall(http.MethodPost, path+"/run", nil, &run); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *detach {
		fmt.Fprintf(stdout, "Started run %d. Its log: %s sync runs log %d\n", run.ID, prog, run.ID)
		return exitOK
	}
	ctx, stop := logFollowContext()
	defer stop()
	base := "/v1/sync/runs/" + strconv.FormatInt(run.ID, 10)
	var since int64
	cancelled, told := false, false
	for {
		var l runLog
		if err := syncCall(http.MethodGet, base+"/log?since="+strconv.FormatInt(since, 10), nil, &l); err != nil {
			return syncFail(fs, stderr, err)
		}
		for _, line := range l.Lines {
			fmt.Fprintln(stdout, line.Text)
			since = line.ID
		}
		if l.Run.State != pull.StateRunning {
			if l.Run.State != pull.StateDone {
				return exitError
			}
			return exitOK
		}
		if l.Run.Waiting && !told {
			told = true
			fmt.Fprintf(stderr, "Waiting for your answer: %s prompts\n", prog)
		}
		select {
		case <-ctx.Done():
			if !cancelled {
				cancelled = true
				stop() // a second Ctrl-C ends this command at once
				fmt.Fprintln(stderr, "Cancelling...")
				if err := syncCall(http.MethodPost, base+"/cancel", nil, nil); err != nil {
					// It may have ended just now; the log says.
					fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
				}
			}
			time.Sleep(syncPoll)
		case <-time.After(syncPoll):
		}
	}
}

func syncRunsList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("sync runs ls", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	n := fs.Int("n", 20, "how `many`")
	pos, code, ok := syncArgs(fs, args, "[<app>[/<job>]] [-n many] [-json]", 0, 1, stderr)
	if !ok {
		return code
	}
	q := url.Values{"limit": {strconv.Itoa(*n)}}
	if len(pos) == 1 {
		app, job, _ := strings.Cut(pos[0], "/")
		q.Set("tenant", app)
		q.Set("job", job)
	}
	var resp struct {
		Runs []pull.Run `json:"runs"`
	}
	if err := syncCall(http.MethodGet, "/v1/sync/runs?"+q.Encode(), nil, &resp); err != nil {
		return syncFail(fs, stderr, err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, resp.Runs)
	}
	if len(resp.Runs) == 0 {
		fmt.Fprintln(stdout, "No runs yet.")
		return exitOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tAPP/JOB\tSTARTED\tSTATE\tFILES\tNEW DATA\tRESULT")
	for _, r := range resp.Runs {
		result := r.Tag
		if r.Mode == "stream" && result != "" {
			result += " (sent in full)"
		}
		if r.Error != "" {
			result = r.Error
		}
		if len(result) > 80 {
			result = strings.ToValidUTF8(result[:77], "") + "..."
		}
		fmt.Fprintf(tw, "%d\t%s/%s\t%s\t%s\t%d\t%d\t%s\n", r.ID, r.Tenant, r.Job, localTime(r.Started), r.State, r.Files, r.Stored, dash(result))
	}
	tw.Flush()
	return exitOK
}

func runID(s string) (string, error) {
	if n, err := strconv.ParseInt(s, 10, 64); err != nil || n < 1 {
		return "", fmt.Errorf("%q is not a run id (see %s sync runs ls)", s, prog)
	}
	return s, nil
}

func syncRunsLog(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("sync runs log", stderr)
	pos, code, ok := syncArgs(fs, args, "<id>", 1, 1, stderr)
	if !ok {
		return code
	}
	id, err := runID(pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
		return exitUsage
	}
	var l runLog
	if err := syncCall(http.MethodGet, "/v1/sync/runs/"+id+"/log", nil, &l); err != nil {
		return syncFail(fs, stderr, err)
	}
	for _, line := range l.Lines {
		fmt.Fprintf(stdout, "%s  %s\n", localTime(line.At), line.Text)
	}
	return exitOK
}

func syncRunsCancel(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("sync runs cancel", stderr)
	pos, code, ok := syncArgs(fs, args, "<id>", 1, 1, stderr)
	if !ok {
		return code
	}
	id, err := runID(pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
		return exitUsage
	}
	var run pull.Run
	if err := syncCall(http.MethodPost, "/v1/sync/runs/"+id+"/cancel", nil, &run); err != nil {
		return syncFail(fs, stderr, err)
	}
	fmt.Fprintf(stdout, "Run %s: %s.\n", id, run.State)
	return exitOK
}
