package main

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// completeCommand is the hidden command the completion scripts run for
// names: `ferrybox __complete hosts|groups|keys|forwards|apps|profiles|sessions|containers|servers|alerts|rules|channels`.
// It prints one name per line, optionally followed by a tab and a short
// description. It only reads: ~/.ssh/config, ~/.aws/config, and the
// workspace's database opened read-only (never created, never migrated),
// so it needs no daemon. Anything that goes wrong prints nothing; a shell
// waiting on a completion must not see errors or hang.
const completeCommand = "__complete"

// completeKinds are the kinds __complete knows.
var completeKinds = map[string]func(ctx context.Context) []string{
	"hosts":      completeHosts,
	"groups":     completeGroups,
	"keys":       completeKeys,
	"forwards":   completeForwards,
	"apps":       completeApps,
	"tenants":    completeApps, // completion scripts from before ask for this
	"profiles":   completeProfiles,
	"sessions":   completeSessions,
	"plugins":    completePlugins,
	"containers": completeContainers,
	"servers":    completeServers,
	"alerts":     completeAlerts,
	"rules":      completeRules,
	"channels":   completeChannels,
}

// completeTimeout bounds one __complete run.
const completeTimeout = 2 * time.Second

func runComplete(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 || completeKinds[args[0]] == nil {
		fmt.Fprintln(stderr, "Usage: "+prog+" "+completeCommand+" hosts|groups|keys|forwards|apps|profiles|sessions|plugins|containers|servers|alerts|rules|channels")
		return exitUsage
	}
	ctx, cancel := context.WithTimeout(context.Background(), completeTimeout)
	defer cancel()
	for _, line := range completeKinds[args[0]](ctx) {
		fmt.Fprintln(stdout, line)
	}
	return exitOK
}

// completeLine is name, with desc after a tab if there is one. Tabs and
// line breaks inside either would break the scripts' parsing.
func completeLine(name, desc string) string {
	clean := strings.NewReplacer("\t", " ", "\n", " ", "\r", " ")
	name, desc = clean.Replace(name), compDesc(clean.Replace(desc))
	if desc == "" {
		return name
	}
	return name + "\t" + desc
}

func completeHosts(context.Context) []string {
	home, err := os.UserHomeDir()
	if err != nil {
		return nil
	}
	c, err := sshm.Load(sshm.Paths{Home: home})
	if err != nil {
		return nil
	}
	var out []string
	seen := map[string]bool{}
	for _, h := range c.Hosts(sshm.LocalUser()) {
		if h.Name == "" || seen[h.Name] || strings.ContainsAny(h.Name, "*?!") {
			continue
		}
		seen[h.Name] = true
		out = append(out, h.Name)
	}
	sort.Strings(out)
	return out
}

func completeProfiles(context.Context) []string {
	c := completeAWS()
	if c == nil {
		return nil
	}
	var out []string
	for _, p := range c.Profiles() {
		out = append(out, completeLine(p.Name, p.Kind))
	}
	return out
}

func completeSessions(context.Context) []string {
	c := completeAWS()
	if c == nil {
		return nil
	}
	var out []string
	for _, s := range c.SSOSessions() {
		out = append(out, completeLine(s.Name, s.StartURL))
	}
	return out
}

func completeAWS() *aws.Config {
	p, err := aws.DefaultPaths()
	if err != nil {
		return nil
	}
	c, err := aws.Load(p)
	if err != nil {
		return nil
	}
	return c
}

func completeKeys(ctx context.Context) []string {
	return completeQuery(ctx, `SELECT name, type FROM keys ORDER BY name`, func(r []string) string {
		return completeLine(r[0], r[1])
	})
}

func completeGroups(ctx context.Context) []string {
	return completeQuery(ctx, `SELECT name FROM ssh_groups ORDER BY name`, func(r []string) string { return completeLine(r[0], "") })
}

func completeApps(ctx context.Context) []string {
	return completeQuery(ctx, `SELECT name, CASE disabled WHEN 0 THEN '' ELSE 'disabled' END FROM sync_tenants ORDER BY name`,
		func(r []string) string { return completeLine(r[0], r[1]) })
}

// completeContainers are the containers with a history of the last 30 days.
func completeContainers(ctx context.Context) []string {
	return completeQuery(ctx, `SELECT name FROM docker_series WHERE name != '' AND seen >= unixepoch() / 3600 - 720 ORDER BY name`,
		func(r []string) string { return completeLine(r[0], "") })
}

// completeServers are those whose Docker ferrybox looks after.
func completeServers(ctx context.Context) []string {
	return completeQuery(ctx, `SELECT host FROM docker_places ORDER BY host`, func(r []string) string { return completeLine(r[0], "") })
}

// completeAlerts are those that go on; Docker's have ids like docker::7.
func completeAlerts(ctx context.Context) []string {
	return append(completeQuery(ctx, `SELECT id, host, title FROM alerts WHERE ended IS NULL ORDER BY at DESC`,
		func(r []string) string { return completeLine(r[0], strings.TrimSpace(r[1]+" "+r[2])) }),
		completeQuery(ctx, `SELECT 'docker::' || id, title FROM docker_alerts WHERE ended IS NULL ORDER BY id DESC`,
			func(r []string) string { return completeLine(r[0], r[1]) })...)
}

func completeRules(ctx context.Context) []string {
	return completeQuery(ctx, `SELECT id, value ->> 'kind' FROM alert_rules ORDER BY place`, func(r []string) string { return completeLine(r[0], r[1]) })
}

func completeChannels(ctx context.Context) []string {
	return completeQuery(ctx, `SELECT id, value ->> 'name', place FROM alert_channels
		UNION SELECT 'desktop', 'this computer''s notifications', -1 WHERE EXISTS (SELECT 1 FROM alert_rules) ORDER BY 3`,
		func(r []string) string { return completeLine(r[0], r[1]) })
}

func completeForwards(ctx context.Context) []string {
	return completeQuery(ctx, `SELECT id, host, kind, bind_addr, bind_port, target_host, target_port FROM ssh_forwards ORDER BY id`,
		func(r []string) string {
			f := sshm.Forward{Host: r[1], Kind: r[2], BindAddr: r[3], TargetHost: r[5]}
			f.BindPort, _ = strconv.Atoi(r[4])
			f.TargetPort, _ = strconv.Atoi(r[6])
			return completeLine(r[0], f.Host+" "+f.String())
		})
}

// completeQuery runs query on the workspace's database, read-only, and
// maps each row (as strings) through line. A missing database, table or
// column gives nothing.
func completeQuery(ctx context.Context, query string, line func([]string) string) []string {
	ws, err := daemon.ResolveWorkspace("")
	if err != nil {
		return nil
	}
	path := filepath.Join(ws.Dir, db.FileName)
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	dsn := "file:" + (&url.URL{Path: path}).EscapedPath() + "?mode=ro&_pragma=busy_timeout(500)"
	// With no -wal file (no daemon has it open) the main file holds
	// everything: read it as immutable, which creates no -wal or -shm file
	// as a read-only open of a WAL database would.
	if _, err := os.Stat(path + "-wal"); err != nil {
		dsn += "&immutable=1"
	}
	out, err := completeRows(ctx, dsn, query, line)
	if err != nil {
		return nil
	}
	return out
}

func completeRows(ctx context.Context, dsn, query string, line func([]string) string) ([]string, error) {
	d, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	defer d.Close()
	rows, err := d.QueryContext(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	cols, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	var out []string
	for rows.Next() {
		vals := make([]sql.NullString, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		r := make([]string, len(cols))
		for i, v := range vals {
			r[i] = v.String
		}
		out = append(out, line(r))
	}
	return out, rows.Err()
}
