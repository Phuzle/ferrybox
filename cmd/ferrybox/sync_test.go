package main

import (
	"context"
	"io"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/daemon"
	secrets "github.com/Phuzle/ferrybox/internal/keys/store"
	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/pull"
)

// The CLI against a daemon, up to starting the client: the pulls themselves
// are tested in internal/sync/pull.
func TestSyncCLI(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs sh")
	}
	ws := shortTempDir(t)
	svc := &syncapi.Service{Addr: "127.0.0.1:0", NoMaintenance: true,
		OpenSecrets: func(string) (secrets.Store, error) { return secrets.NewMemory(), nil }}
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, HTTPAddr: "127.0.0.1:0",
		Services: []daemon.Service{svc, &pull.Puller{Sync: svc, Client: []byte("x")}}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	for _, c := range []struct {
		args string
		code int
		want string // in stdout or stderr
	}{
		{"", exitUsage, "sync connections add vps"},
		{"connections", exitOK, "No connections yet"},
		{"connections add vps web-1", exitOK, "Added vps (web-1)"},
		{"connections add vps web-1", exitError, "already"},
		{"connections add here -here", exitOK, "this machine"},
		{"connections add bad", exitUsage, "Usage"},
		{"connections add Bad! x", exitError, "not a valid connection name"},
		{"connections ls", exitOK, "(this machine)"},
		{"apps add shop -on nope -host", exitError, "no connection named"},
		{"apps add shop -on here", exitUsage, "Usage"},
		{"apps add shop -on here -docker a;b", exitError, "container"},
		{"apps add shop -on here -host -node /nonexistent/node", exitOK, "Saved shop"},
		{"jobs add shop -folder a=/x", exitUsage, "not <app>/<job>"},
		{"jobs add shop/data", exitUsage, "Usage"},
		{"jobs add shop/data -folder a=x", exitError, "not a full path"},
		{"jobs add shop/data -folder a=/x -max-size lots", exitUsage, "not a size"},
		{"jobs add shop/data -folder a=/x -container db", exitUsage, "-container is for a database"},
		{"jobs add shop/data -postgres main", exitError, "name the database"},
		{"jobs add shop/data -postgres main=postgres://u:p@h/db", exitError, "looks like a connection string"},
		{"jobs add shop/data -mysql main=app -user backup:s3cret@tcp(10.0.0.5:3306)", exitError, "the user cannot have a : or @"},
		{"jobs add shop/data -postgres main=app -password-env hunter2!", exitError, "name of an environment variable"},
		{"jobs add shop/data -postgres main=app -redis cache -container db -user u", exitOK, "Saved shop/data"},
		{"jobs add shop/data -folder a=/x -user u", exitUsage, "-user is for a database"},
		{"jobs add shop/data -postgres main=app -tool mysqldump", exitUsage, "-tool is for a mysql source"},
		{"jobs add shop/data -postgres main=app -mysql old=app -for main -tool mysqldump", exitUsage, "-tool is for a mysql source"},
		{"jobs add shop/data -postgres main=app -for old -user u", exitUsage, "-for old: no database"},
		{"jobs add shop/data -postgres main=app -port 0", exitUsage, "from 1 to 65535"},
		{"jobs add shop/data -mysql main=app -tool sh", exitError, "the tool is mysqldump or mariadb-dump"},
		{"jobs add shop/data -mongodb m=app -oplog", exitError, "leave the database out"},
		{"jobs add shop/data -mongodb m -uri-env mongodb://u:p@h", exitError, "name of an environment variable"},
		{"jobs add shop/data -mongodb m -uri-env URI -user u", exitError, "one or the other"},
		{"jobs add shop/data -folder a=/x -sqlite db=/y -max-size 2G", exitOK, "Saved shop/data"},
		{"apps ls -json", exitOK, `"maxBytes": 2147483648`},
		{"apps", exitOK, "a=/x, db=/y"},
		{"connections rm here", exitError, "in use"},
		{"check shop", exitError, "/nonexistent/node did not work"},
		{"run shop/nope", exitError, "not found"},
		{"run shop/data", exitError, "failed: /nonexistent/node did not work"},
		{"runs", exitOK, "shop/data"},
		{"runs ls shop/data -json", exitOK, `"code": "no_runtime"`},
		{"runs log 1", exitOK, "starting on this machine"},
		{"runs log x", exitUsage, "not a run id"},
		{"runs cancel 1", exitError, "no backup with id 1 is running"},
		{"schedule", exitOK, "No schedules yet"},
		{"schedule set shop/data", exitUsage, "say when it runs"},
		{"schedule set shop/data -every 6h -daily 03:00", exitUsage, "give one of"},
		{"schedule set shop/data -every 90m", exitUsage, "not a number of hours"},
		{"schedule set shop/data -weekly 03:00", exitUsage, "not a day and a time"},
		{"schedule set shop/data -daily 03:00 -alert-after 3", exitUsage, "not a time, such as"},
		{"schedule set shop/data -daily 25:00", exitError, "not a time of day"},
		{"schedule set shop/data -daily 03:00 -alert-after 5h", exitError, "allow at least 25 hours"},
		{"schedule set shop/nope -daily 03:00", exitError, "not found"},
		{"schedule set shop/data -weekly Sun@03:00", exitOK, "sun at 03:00; next run"},
		{"schedule set -alert-after 36h shop/data -daily 03:00", exitOK, "late after 36h without"},
		{"schedule ls", exitOK, "daily at 03:00"},
		{"schedule ls shop/data -json", exitOK, `"alertAfterSeconds": 129600`},
		{"schedule ls shop/nope", exitError, "has no schedule"},
		{"schedule pause shop/data", exitOK, "Paused shop/data"},
		{"schedule", exitOK, "paused"},
		{"schedule resume shop/data", exitOK, "Resumed"},
		{"schedule resume shop", exitUsage, "not <app>/<job>"},
		{"schedule rm shop/data", exitOK, "Removed"},
		{"schedule pause shop/data", exitError, "not found"},
		{"schedule set shop/data -alert-after 3d", exitOK, "not by ferrybox; late after 3d without"},
		{"jobs rm shop/data", exitOK, "Removed"},
		{"apps rm shop", exitOK, "Removed"},
		{"connections rm here", exitOK, "Removed"},
		{"connections rm here", exitError, "not found"},
		{"nope", exitUsage, "unknown command"},
	} {
		code, out, errOut := runCLI(append([]string{"sync", "-workspace", ws}, strings.Fields(c.args)...)...)
		if code != c.code || !strings.Contains(out+errOut, c.want) {
			t.Errorf("sync %s: %d, want %d with %q:\n%s%s", c.args, code, c.code, c.want, out, errOut)
		}
	}
}

func TestParseSize(t *testing.T) {
	for in, want := range map[string]int64{"1": 1, "2k": 2 << 10, "500M": 500 << 20, "200GiB": 200 << 30, "1TB": 1 << 40} {
		if got, err := parseSize(in); err != nil || got != want {
			t.Errorf("%s: %d %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "G", "-1", "1.5G", "99999999T", "9223372036854775807"} {
		if n, err := parseSize(bad); err == nil {
			t.Errorf("%q: %d", bad, n)
		}
	}
}

func TestDatabaseOptions(t *testing.T) {
	parse := func(args string) ([]pull.Source, error) {
		var o databaseOptions
		fs := newFlagSet("x", io.Discard)
		o.flags(fs)
		if err := fs.Parse(strings.Fields(args)); err != nil {
			t.Fatalf("%s: %v", args, err)
		}
		srcs := []pull.Source{{Kind: "folder", Name: "f", Path: "/x"}, {Kind: pull.KindPostgres, Name: "main", Database: "shop"},
			{Kind: pull.KindMySQL, Name: "old", Database: "shop"}, {Kind: pull.KindMongoDB, Name: "docs"}}
		return srcs, o.apply(srcs)
	}
	got, err := parse("-for old -user root -tool mariadb-dump -port 05432 -for docs -uri-env URI -oplog")
	if err != nil {
		t.Fatal(err)
	}
	want := []pull.Source{{Kind: "folder", Name: "f", Path: "/x"}, {Kind: pull.KindPostgres, Name: "main", Database: "shop"},
		{Kind: pull.KindMySQL, Name: "old", Database: "shop", User: "root", Tool: "mariadb-dump", Port: 5432},
		{Kind: pull.KindMongoDB, Name: "docs", URIEnv: "URI", Oplog: true}}
	if !slices.Equal(got, want) {
		t.Errorf("%+v", got)
	}
	// What is for all comes first, wherever it stands before the first -for.
	got, err = parse("-container db -user backup -password-env PW -for main -user admin -for main -port 1")
	if err != nil {
		t.Fatal(err)
	}
	for i, user := range []string{"", "admin", "backup", "backup"} {
		if s := got[i]; s.User != user || i > 0 && (s.Container != "db" || s.PasswordEnv != "PW") || (s.Port == 1) != (i == 1) {
			t.Errorf("%+v", s)
		}
	}
	if got[0] != want[0] {
		t.Errorf("a folder got database options: %+v", got[0])
	}
}
