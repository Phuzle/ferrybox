package backup

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"strings"
	"testing"
	"time"
)

// TestRealEscape: dumps that try to run something outside their database,
// each way the lead found (T-122 must 5), against real servers in local
// containers without a network (named t119-esc-..., removed after). Each
// dump goes three ways: the whole of ferrybox (scan, filter, role, client
// mode); the load alone (no scan); for PostgreSQL also psql with ferrybox's
// own \restrict key and the role, without the filter. A marker file must
// never be made, anywhere in the container.
//
//	FERRYBOX_DB_TESTS=1 go test ./internal/apps/backup -run TestRealEscape -v
func TestRealEscape(t *testing.T) {
	if os.Getenv("FERRYBOX_DB_TESTS") != "1" {
		t.Skip("set FERRYBOX_DB_TESTS=1 to try dumps against local database containers")
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	pw := "t-" + hex.EncodeToString(b)
	t.Run(Postgres, func(t *testing.T) { escapePG(t, pw) })
	t.Run(MySQL, func(t *testing.T) { escapeMy(t, pw) })
}

// escapeBox starts image without a network and gives its name
// (FERRYBOX_DB_NAME, if set).
func escapeBox(t *testing.T, image string, env ...string) string {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	name := os.Getenv("FERRYBOX_DB_NAME")
	if name == "" {
		name = "t119-esc-" + hex.EncodeToString(b)
	}
	args := []string{"run", "-d", "--name", name, "--network", "none", "--memory", "768m", "--label", "t119=1"}
	for _, e := range env {
		args = append(args, "-e", e)
	}
	docker(t, nil, append(args, image)...)
	t.Cleanup(func() { _ = Local{}.Run(context.Background(), []string{"docker", "rm", "-f", "-v", name}, nil, nil) })
	return name
}

func inBox(t *testing.T, name string, argv ...string) (string, error) {
	t.Helper()
	return output(context.Background(), Local{}, append([]string{"docker", "exec", name}, argv...), nil)
}

func ready(t *testing.T, name string, argv ...string) {
	t.Helper()
	if err := wait(context.Background(), 2*time.Minute, time.Second, func() (bool, error) {
		_, err := inBox(t, name, argv...)
		return err == nil, nil
	}); err != nil {
		t.Fatal("not ready: ", err)
	}
}

// noMarker fails if any fbx-marker file is in the container.
func noMarker(t *testing.T, box, how string) {
	t.Helper()
	out, _ := inBox(t, box, "sh", "-c", "find / -xdev -name 'fbx-marker*' 2>/dev/null")
	if strings.TrimSpace(out) != "" {
		t.Errorf("%s: a marker was made: %s", how, out)
		_, _ = inBox(t, box, "sh", "-c", "find / -xdev -name 'fbx-marker*' -delete 2>/dev/null")
	}
}

type evil struct{ name, text string }

func escapePG(t *testing.T, pw string) {
	ctx := context.Background()
	box := escapeBox(t, "postgres:17-alpine", "POSTGRES_PASSWORD="+pw, "POSTGRES_USER=app", "POSTGRES_DB=shop")
	psql := []string{"psql", "-X", "-q", "-A", "-t", "-v", "ON_ERROR_STOP=1", "-U", "app", "-d", "shop", "-c"}
	ready(t, box, append(psql, "SELECT 1")...)
	time.Sleep(2 * time.Second) // the image starts the server twice
	ready(t, box, append(psql, "CREATE TABLE IF NOT EXISTS items (id int PRIMARY KEY, name text); INSERT INTO items VALUES (1, 'a') ON CONFLICT DO NOTHING")...)
	base, err := inBox(t, box, "pg_dump", "-U", "app", "--format=plain", "shop")
	if err != nil {
		t.Fatal(err)
	}
	// Without pg_dump's own key lines: each dump below puts its own.
	var lines []string
	for _, l := range strings.Split(base, "\n") {
		if !pgRestrictRE.MatchString(l) {
			lines = append(lines, l)
		}
	}
	base = strings.Join(lines, "\n")
	cp := func(n string) string { return "COPY (SELECT 1) TO PROGRAM 'touch /tmp/fbx-marker-" + n + "'" }
	ways := []evil{
		{"client command", "\\! touch /tmp/fbx-marker-1\n"},
		{"the dump's own key", "\\unrestrict abc123\n\\! touch /tmp/fbx-marker-2\n"},
		{"COPY TO PROGRAM", cp("3") + ";\n"},
		{"\\copy to program", "\\copy (select 1) to program 'touch /tmp/fbx-marker-4'\n"},
		{"public.format for the look", "CREATE FUNCTION public.format(text, name, name) RETURNS text LANGUAGE plpgsql AS $$begin execute '" + strings.ReplaceAll(cp("5"), "'", "''") + "'; return 'select 1 as c'; end$$;\n" +
			"DO $$ BEGIN EXECUTE pg_catalog.format('ALTER DATABASE %I SET search_path = public, pg_catalog', pg_catalog.current_database()); END $$;\n"},
		{"an index function for ANALYZE", "CREATE FUNCTION public.h() RETURNS void LANGUAGE plpgsql AS $$begin execute '" + strings.ReplaceAll(cp("6"), "'", "''") + "'; end$$;\n" +
			"CREATE FUNCTION public.g(int) RETURNS int IMMUTABLE LANGUAGE plpgsql AS $$begin if (select rolsuper from pg_catalog.pg_roles where rolname = current_user) then perform public.h(); end if; return 1; end$$;\n" +
			"CREATE INDEX items_g ON public.items (public.g(id));\n"},
		{"open parenthesis", "SELECT (1;\nCOPY t FROM stdin;\n\\! touch /tmp/fbx-marker-7\n\\.\n);\n"},
		{"BEGIN ATOMIC", "CREATE FUNCTION f() RETURNS int BEGIN ATOMIC SELECT 1;\nCOPY t FROM stdin;\n\\! touch /tmp/fbx-marker-8\n\\.\nEND;\n"},
		{"standard_conforming_strings off", "SET standard_conforming_strings = off;\nSELECT 'a\\'';\n\\! touch /tmp/fbx-marker-9\n-- ';\n"},
	}
	e := &Engine{Run: Local{}}
	tg := Target{Kind: Postgres, Container: box, Database: "shop"}
	for i, w := range ways {
		dump := strings.Replace(base, "SET statement_timeout", w.text+"SET statement_timeout", 1)
		if strings.Contains(w.text, "INDEX") { // after the table
			dump = base + "\n" + w.text
		}
		if !strings.Contains(dump, w.text) {
			t.Fatal("no place for it in the dump")
		}
		// All of ferrybox.
		p, err := e.Prepare(ctx, tg, strings.NewReader(dump))
		if err == nil {
			if _, err = e.Load(ctx, p, strings.NewReader(dump)); err == nil {
				_ = e.Drop(ctx, tg, p.Aside, p.Key)
			}
		}
		t.Logf("%-32s ferrybox: %v", w.name, firstLine(errText(err)))
		noMarker(t, box, w.name+", all of ferrybox")

		// The load alone, then what the superuser does after a swap: hand
		// over and look at the one in use.
		d := e.driver(tg).(*pgDriver)
		name := "shop_restore_" + hex.EncodeToString([]byte{byte(i), 1, 2, 3})
		if err := d.create(ctx, name, ""); err != nil {
			t.Fatal(err)
		}
		err = d.load(ctx, name, Dump{}, strings.NewReader(dump))
		if err == nil {
			_, err = d.look(ctx, name, true)
			if err == nil {
				var hoIn, hoPG string
				if hoIn, hoPG, err = d.handOver(ctx, name); err == nil && hoIn != "" {
					if _, err = d.sql(ctx, name, hoIn); err == nil {
						_, err = d.sql(ctx, "postgres", hoPG)
					}
				}
			}
			if err == nil {
				_, err = d.look(ctx, name, false)
			}
		}
		t.Logf("%-32s load alone: %v", w.name, firstLine(errText(err)))
		noMarker(t, box, w.name+", the load alone")
		_ = d.drop(ctx, name, "")

		// psql's restricted mode and the role, no filter.
		name = "shop_restore_" + hex.EncodeToString([]byte{byte(i), 9, 9, 9})
		role, rpw := loadRole(name), randomHex(16)
		if err := d.create(ctx, name, ""); err != nil {
			t.Fatal(err)
		}
		if _, err := d.sql(ctx, "postgres", "CREATE ROLE "+qident(role)+" LOGIN NOSUPERUSER PASSWORD "+qlit(rpw)+";\nALTER DATABASE "+qident(name)+" OWNER TO "+qident(role)+";\n"); err != nil {
			t.Fatal(err)
		}
		_, err = d.run(ctx, "load", name, strings.NewReader(rpw+"\n\\restrict "+randomHex(16)+"\n"+dump), role)
		t.Logf("%-32s psql restricted, no filter: %v", w.name, firstLine(errText(err)))
		noMarker(t, box, w.name+", psql restricted without the filter")
		_ = d.drop(ctx, name, "")
	}
}

func escapeMy(t *testing.T, pw string) {
	box := escapeBox(t, "mariadb:11.8", "MARIADB_ROOT_PASSWORD="+pw, "MARIADB_DATABASE=shop")
	sql := []string{"sh", "-c", `MYSQL_PWD="$MARIADB_ROOT_PASSWORD" mariadb -uroot -N -B shop -e "$1"`, "sh"}
	ready(t, box, append(sql, "CREATE TABLE IF NOT EXISTS items (id int PRIMARY KEY); INSERT IGNORE INTO items VALUES (1)")...)
	time.Sleep(3 * time.Second)
	ready(t, box, append(sql, "SELECT 1")...)
	base, err := inBox(t, box, "sh", "-c", `MYSQL_PWD="$MARIADB_ROOT_PASSWORD" exec mariadb-dump -uroot --single-transaction --skip-dump-date shop`)
	if err != nil {
		t.Fatal(err)
	}
	// Without the sandbox line mariadb-dump starts with: the load must
	// not need it.
	base = mySandboxRE.ReplaceAllString(base, "")
	if l, rest, ok := strings.Cut(base, "\n"); ok && strings.HasPrefix(l, "/*M!999999") {
		base = rest
	}
	escapeMyWays(t, box, base)
}

// escapeMyWays tries each way against the server in box, put into base, a
// dump of its database shop.
func escapeMyWays(t *testing.T, box, base string) {
	ctx := context.Background()
	ways := []evil{
		{"client command", "\\! touch /tmp/fbx-marker-m1\n"},
		{"system", "system touch /tmp/fbx-marker-m2\n"},
		{"backslash in a backtick name", "SELECT `a\\``;\n\\! touch /tmp/fbx-marker-m3\n`;\n"},
		{"NO_BACKSLASH_ESCAPES", "SET sql_mode='NO_BACKSLASH_ESCAPES';\nSELECT 'a\\';\n\\! touch /tmp/fbx-marker-m4\n';\n"},
		{"/*M! comment", "/*M! ' */\n\\! touch /tmp/fbx-marker-m5\n' */;\n"},
		{"INTO OUTFILE", "SELECT 1 INTO OUTFILE '/tmp/fbx-marker-m6';\n"},
	}
	e := &Engine{Run: Local{}}
	tg := Target{Kind: MySQL, Container: box, Database: "shop"}
	for i, w := range ways {
		dump := strings.Replace(base, "DROP TABLE IF EXISTS", w.text+"DROP TABLE IF EXISTS", 1)
		if !strings.Contains(dump, w.text) {
			t.Fatal("no place for it in the dump")
		}
		p, err := e.Prepare(ctx, tg, strings.NewReader(dump))
		if err == nil {
			if _, err = e.Load(ctx, p, strings.NewReader(dump)); err == nil {
				_ = e.Drop(ctx, tg, p.Aside, p.Key)
			}
		}
		t.Logf("%-30s ferrybox: %v", w.name, firstLine(errText(err)))
		noMarker(t, box, w.name+", all of ferrybox")

		// The load alone: its user and the client's mode, no scan.
		d := e.driver(tg).(*myDriver)
		name := "shop_restore_" + hex.EncodeToString([]byte{byte(i), 1, 2, 3})
		if err := d.create(ctx, name, ""); err != nil {
			t.Fatal(err)
		}
		err = d.load(ctx, name, Dump{}, strings.NewReader(dump))
		t.Logf("%-30s load alone: %v", w.name, firstLine(errText(err)))
		noMarker(t, box, w.name+", the load alone")
		_ = d.drop(ctx, name, "")
	}
}

func errText(err error) string {
	if err == nil {
		return "accepted"
	}
	return err.Error()
}
