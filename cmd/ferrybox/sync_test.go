package main

import (
	"context"
	"runtime"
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
		{"jobs add shop/data -folder a=/x -container db", exitUsage, "Usage"},
		{"jobs add shop/data -postgres main", exitError, "name the database"},
		{"jobs add shop/data -postgres main=postgres://u:p@h/db", exitError, "looks like a connection string"},
		{"jobs add shop/data -postgres main=app -password-env hunter2!", exitError, "name of an environment variable"},
		{"jobs add shop/data -postgres main=app -redis cache -container db -user u", exitOK, "Saved shop/data"},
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
