package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/sync/pull"
)

// TestRealObjects: a PostgreSQL database with what apps often have
// (extensions, a partitioned table, a table with FORCE ROW LEVEL SECURITY)
// goes the whole way: dump, load, look, swap, in a local postgres:17
// container without a network (t119-esc-..., removed after). The database in
// use also has a partial index whose function would make a marker if the
// look ran it there (T-122 second recheck, group b).
//
//	FERRYBOX_DB_TESTS=1 go test ./internal/apps/backup -run TestRealObjects -v
func TestRealObjects(t *testing.T) {
	if os.Getenv("FERRYBOX_DB_TESTS") != "1" {
		t.Skip("set FERRYBOX_DB_TESTS=1 to try dumps against local database containers")
	}
	ctx := context.Background()
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	box := escapeBox(t, "postgres:17-alpine", "POSTGRES_PASSWORD=t-"+hex.EncodeToString(b), "POSTGRES_USER=app", "POSTGRES_DB=shop")
	psql := []string{"psql", "-X", "-q", "-A", "-t", "-v", "ON_ERROR_STOP=1", "-U", "app", "-d", "shop", "-c"}
	ready(t, box, append(psql, "SELECT 1")...)
	time.Sleep(2 * time.Second) // the image starts the server twice
	ready(t, box, append(psql, "SELECT 1")...)
	run := func(q string) string {
		t.Helper()
		out, err := inBox(t, box, append(psql, q)...)
		if err != nil {
			t.Fatalf("%s: %v", clip(q), err)
		}
		return strings.TrimSpace(out)
	}
	run(`CREATE EXTENSION "uuid-ossp"; CREATE EXTENSION citext; CREATE EXTENSION pg_trgm; CREATE EXTENSION hstore; CREATE EXTENSION pgcrypto;
CREATE TABLE people (id uuid PRIMARY KEY DEFAULT uuid_generate_v4(), email citext UNIQUE, tags hstore, secret text);
INSERT INTO people (email, tags, secret) SELECT 'p' || g || '@example.com', 'a=>1', encode(digest('x' || g, 'sha256'), 'hex') FROM generate_series(1, 3) g;
CREATE INDEX people_trgm ON people USING gin ((email::text) gin_trgm_ops);
CREATE TABLE events (id int, at date NOT NULL, PRIMARY KEY (id, at)) PARTITION BY RANGE (at);
CREATE TABLE events_2025 PARTITION OF events FOR VALUES FROM ('2025-01-01') TO ('2026-01-01');
CREATE TABLE events_2026 PARTITION OF events FOR VALUES FROM ('2026-01-01') TO ('2027-01-01');
INSERT INTO events VALUES (1, '2025-05-01'), (2, '2026-05-01'), (3, '2026-06-01');
CREATE TABLE notes (id int PRIMARY KEY, owner text);
INSERT INTO notes VALUES (1, 'app'), (2, 'app');
ALTER TABLE notes ENABLE ROW LEVEL SECURITY; ALTER TABLE notes FORCE ROW LEVEL SECURITY;
CREATE POLICY mine ON notes USING (owner = current_user);
CREATE SCHEMA extensions; CREATE EXTENSION btree_gin WITH SCHEMA extensions;
CREATE INDEX events_gin ON events_2026 USING gin (id);`)

	var raw, dump bytes.Buffer
	if err := (Local{}).Run(ctx, []string{"docker", "exec", box, "pg_dump", "-U", "app", "--format=plain", "shop"}, nil, &raw); err != nil {
		t.Fatal("dump: ", err)
	}
	if _, err := io.Copy(&dump, pull.CheckedDump(Postgres, &raw)); err != nil {
		t.Fatal("dump: ", err)
	}

	// The trap, only in the database in use: harmless while it is made,
	// then a function that writes a marker as whoever plans a count.
	run(`CREATE FUNCTION fbx_mark(int) RETURNS int LANGUAGE sql IMMUTABLE AS 'SELECT $1';
CREATE TABLE trap (id int); INSERT INTO trap VALUES (1);
CREATE INDEX trap_i ON trap (id) WHERE fbx_mark(1) = 1;
CREATE OR REPLACE FUNCTION fbx_mark(int) RETURNS int LANGUAGE plpgsql IMMUTABLE AS $f$ BEGIN COPY (SELECT 1) TO PROGRAM 'touch /tmp/fbx-marker-live'; RETURN $1; END $f$;`)
	noMarker(t, box, "making the trap")

	e := &Engine{Run: Local{}}
	target := Target{Kind: Postgres, Container: box, Database: "shop"}
	p, err := e.Prepare(ctx, target, bytes.NewReader(dump.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("plan: %s, extensions %v %v, warnings %q", p.Dump.describe(), p.Dump.Extensions, p.Dump.ExtensionSchemas, p.Warnings)
	l, err := e.Load(ctx, p, bytes.NewReader(dump.Bytes()))
	if err != nil {
		t.Fatal("load: ", err)
	}
	t.Logf("loaded: %+v", l)
	rows := map[string]int64{}
	for _, tb := range l.Tables {
		rows[tb.Name] = tb.Rows
	}
	if len(rows) != 3 || rows["public.people"] != 3 || rows["public.events"] != 3 || rows["public.notes"] != 2 {
		t.Fatalf("the loaded copy: %v, want people 3, events 3 (its parts counted with it), notes 2", rows)
	}
	live, err := e.Look(ctx, target, "shop")
	if err != nil {
		t.Fatal("look at the one in use: ", err)
	}
	t.Logf("in use: %+v", live)
	noMarker(t, box, "the looks")
	for _, tb := range live.Tables {
		if strings.HasPrefix(tb.Name, "public.events_") {
			t.Errorf("a part of a partitioned table is listed: %s", tb.Name)
		}
	}
	if !live.About {
		t.Error("the look at the one in use is not marked as estimates")
	}
	for _, tb := range live.Tables { // never counted there: not known, not 0
		if tb.Name == "public.events" && tb.Rows != -1 {
			t.Errorf("events in use, never counted: %d rows, want -1 (not known)", tb.Rows)
		}
	}

	// Beside the tables: named, never copied, and never a value.
	if s, err := e.NotCopied(ctx, target); err != nil || s != "" {
		t.Errorf("a plain database: %q %v", s, err)
	}
	run("CREATE ROLE reader; ALTER DATABASE shop SET app.key TO 'marker-value'; ALTER ROLE reader IN DATABASE shop SET work_mem TO '8MB'")
	run("REVOKE CONNECT ON DATABASE shop FROM PUBLIC; GRANT CONNECT ON DATABASE shop TO reader")
	if s, err := e.NotCopied(ctx, target); err != nil || !strings.Contains(s, "(app.key, work_mem for reader)") || !strings.Contains(s, "only these in: app, reader") || strings.Contains(s, "marker-value") {
		t.Errorf("settings and connect rights: %q %v", s, err)
	}

	if _, err := e.Swap(ctx, target, p.Aside, p.Before, p.Key); err != nil {
		t.Fatal("swap: ", err)
	}
	noMarker(t, box, "the swap")
	if got := run("SELECT (SELECT count(*) FROM people) || ' ' || (SELECT count(*) FROM events) || ' ' || (SELECT count(*) FROM ONLY events_2026) || ' ' || (SELECT count(*) FROM notes)"); got != "3 3 2 2" {
		t.Errorf("after the swap: %s, want 3 3 2 2", got)
	}
	if got := run("SELECT string_agg(extname || '=' || nspname, ' ' ORDER BY extname) FROM pg_extension JOIN pg_namespace n ON n.oid = extnamespace"); got != "btree_gin=extensions citext=public hstore=public pg_trgm=public pgcrypto=public plpgsql=pg_catalog uuid-ossp=public" {
		t.Errorf("extensions after the swap: %s", got)
	}
	if got := run("SELECT uuid_generate_v4() IS NOT NULL AND 'P1@EXAMPLE.COM'::citext = 'p1@example.com' AND length(encode(digest('x', 'sha256'), 'hex')) = 64 AND similarity('abc', 'abd') > 0 AND ('a=>1'::hstore -> 'a') = '1'"); got != "t" {
		t.Errorf("the extensions do not work after the swap: %s", got)
	}
	if got := run("SELECT pg_get_userbyid(nspowner) FROM pg_namespace WHERE nspname = 'extensions'"); got != "app" {
		t.Errorf("the dump's schema extensions after the swap is %s's, want app's", got)
	}
	if got := run("SELECT relforcerowsecurity FROM pg_class WHERE relname = 'notes'"); got != "t" {
		t.Errorf("notes lost FORCE ROW LEVEL SECURITY: %s", got)
	}
	if got := run("SELECT count(*) FROM pg_roles WHERE rolname LIKE 'fbx\\_load\\_%'"); got != "0" {
		t.Errorf("a load role is left: %s", got)
	}
	if got := run("SELECT string_agg(DISTINCT pg_get_userbyid(relowner), ' ') FROM pg_class c JOIN pg_namespace n ON n.oid = relnamespace WHERE nspname = 'public'"); got != "app" {
		t.Errorf("owners after the swap: %s, want app", got)
	}
	if err := e.Drop(ctx, target, p.Before, p.Key); err != nil {
		t.Fatal("remove the old one: ", err)
	}
	noMarker(t, box, "the end")
}
