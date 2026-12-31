package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

// TestRealMySQL8: MySQL itself (TestReal has MariaDB) goes the whole way:
// dump, load, look, swap, back, swap again, remove the old one; then the
// dump goes through a test restore. One local container at a time, without
// a network, removed with its volume. FERRYBOX_DB_NAME names it.
//
//	FERRYBOX_DB_TESTS=1 go test ./internal/apps/backup -run TestRealMySQL8 -v
func TestRealMySQL8(t *testing.T) {
	if os.Getenv("FERRYBOX_DB_TESTS") != "1" {
		t.Skip("set FERRYBOX_DB_TESTS=1 to load dumps into local database containers")
	}
	const image = "mysql:8.4"
	ctx := context.Background()
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	pw := "t-" + hex.EncodeToString(b) // made now, never kept
	box := os.Getenv("FERRYBOX_DB_NAME")
	if box == "" {
		box = "t119-mysql8-" + hex.EncodeToString(b[:3])
	}
	remove := func() { _ = Local{}.Run(ctx, []string{"docker", "rm", "-f", "-v", box}, nil, nil) }
	docker(t, nil, "run", "-d", "--name", box, "--network", "none", "--memory", "1g", "--label", "t119=1",
		"-e", "MYSQL_ROOT_PASSWORD="+pw, "-e", "MYSQL_DATABASE=shop", "-e", "MYSQL_USER=app", "-e", "MYSQL_PASSWORD="+pw, image)
	t.Cleanup(remove)
	if err := wait(ctx, 3*time.Minute, time.Second, func() (bool, error) {
		var logs bytes.Buffer
		err := (Local{}).Run(ctx, []string{"docker", "logs", box}, nil, &logs)
		if err != nil {
			return false, err
		}
		_, err = inBox(t, box, "sh", "-c", `MYSQL_PWD="$MYSQL_ROOT_PASSWORD" mysql -uroot -h127.0.0.1 -e "SELECT 1"`)
		return strings.Contains(logs.String(), readyMark[MySQL]) && err == nil, nil
	}); err != nil {
		t.Fatal("not ready: ", err)
	}
	as := func(user, q string) string {
		t.Helper()
		out, err := inBox(t, box, "sh", "-c", `MYSQL_PWD="$MYSQL_ROOT_PASSWORD" exec mysql -u"$1" -N -B --default-character-set=utf8mb4 shop -e "$2"`, "sh", user, q)
		if err != nil {
			t.Fatalf("%s: %v", clip(q), err)
		}
		return strings.TrimSpace(out)
	}
	t.Logf("server %s", as("root", "SELECT VERSION()"))
	as("root", `CREATE TABLE people (id int PRIMARY KEY AUTO_INCREMENT, name varchar(80) NOT NULL, extra json, pic varbinary(16), up varchar(80) AS (UPPER(name)) STORED, UNIQUE (name));
INSERT INTO people (name, extra, pic) VALUES ('Zoë 🙂', '{"a": 1}', x'00ff0a27'), ('it''s; -- not a comment', NULL, NULL), ('back\\slash', '[]', x'');
CREATE TABLE orders (id int PRIMARY KEY, person int NOT NULL, at date NOT NULL, FOREIGN KEY (person) REFERENCES people (id) ON DELETE CASCADE);
INSERT INTO orders VALUES (1, 1, '2026-01-02'), (2, 2, '2026-02-03');
CREATE TABLE events (id int, y int, PRIMARY KEY (id, y)) PARTITION BY RANGE (y) (PARTITION p0 VALUES LESS THAN (2026), PARTITION p1 VALUES LESS THAN MAXVALUE);
INSERT INTO events VALUES (1, 2025), (2, 2026);`)
	const state = `SELECT CONCAT((SELECT COUNT(*) FROM people), ' ', (SELECT COUNT(*) FROM orders), ' ', (SELECT COUNT(*) FROM events), ' ', (SELECT MD5(GROUP_CONCAT(id, name, up, IFNULL(extra, '-'), IFNULL(HEX(pic), '-') ORDER BY id)) FROM people))`
	before := as("app", state)

	e := &Engine{Run: Local{}}
	target := Target{Kind: MySQL, Container: box, Database: "shop"}
	var dump bytes.Buffer
	if err := e.Dump(ctx, target, &dump); err != nil {
		t.Fatal("dump: ", err)
	}
	open := func() *bytes.Reader { return bytes.NewReader(dump.Bytes()) }

	as("root", "DELETE FROM people WHERE id = 1; INSERT INTO people (name) VALUES ('oops'); CREATE TABLE later (id int);")
	damaged := as("app", state)
	if damaged == before {
		t.Fatal("damage did nothing")
	}

	// Refused before anything changes.
	if _, err := e.Prepare(ctx, target, bytes.NewReader(dump.Bytes()[:dump.Len()/2])); !errors.Is(err, ErrRefused) {
		t.Fatalf("a cut-off dump: %v", err)
	}
	if _, err := e.Prepare(ctx, target, bytes.NewReader(makeNewer(t, MySQL, dump.Bytes()))); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "older than") {
		t.Fatalf("a dump from a newer version: %v", err)
	}
	as("root", "CREATE VIEW names AS SELECT name FROM people")
	if _, err := e.Prepare(ctx, target, open()); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "views") {
		t.Fatalf("a database with a view: %v", err)
	}
	as("root", "DROP VIEW names")

	p, err := e.Prepare(ctx, target, open())
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("plan: %s into %s, warnings %q", p.Dump.describe(), p.Aside, p.Warnings)
	l, err := e.Load(ctx, p, open())
	if err != nil {
		t.Fatal("load: ", err)
	}
	t.Logf("loaded: %+v", l)
	if len(l.Tables) != 3 || l.Rows() != 7 {
		t.Fatalf("the restored database: %+v, want 3 tables with 7 rows", l)
	}
	live, err := e.Look(ctx, target, "")
	if err != nil || len(live.Tables) != 4 {
		t.Fatalf("the one in use: %+v %v", live, err)
	}
	if got := as("app", state); got != damaged {
		t.Fatalf("the load changed the one in use: %s, want %s", got, damaged)
	}
	if got := as("root", "SELECT COUNT(*) FROM mysql.user WHERE User LIKE 'fbx%'"); got != "0" {
		t.Errorf("the load's user is left: %s", got)
	}

	step := func(what, in, out, want string) {
		t.Helper()
		if _, err := e.Swap(ctx, target, in, out, p.Key); err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		// As the app's own user: its rights are by the database's name.
		if got := as("app", state); got != want {
			t.Fatalf("after %s: %s, want %s", what, got, want)
		}
		if ok, err := e.Swapped(ctx, target, in, out, p.Key); err != nil || !ok {
			t.Fatalf("after %s: swapped says %v %v", what, ok, err)
		}
	}
	step("the swap", p.Aside, p.Before, before)
	// The foreign key came along and points at the table beside it.
	if got := as("root", "SELECT CONCAT(UNIQUE_CONSTRAINT_SCHEMA, '.', REFERENCED_TABLE_NAME) FROM information_schema.REFERENTIAL_CONSTRAINTS WHERE CONSTRAINT_SCHEMA = 'shop' AND TABLE_NAME = 'orders'"); got != "shop.people" {
		t.Errorf("orders' foreign key is on %q, want shop.people", got)
	}
	step("going back", p.Before, p.Aside, damaged)
	step("the second swap", p.Aside, p.Before, before)

	if err := e.Drop(ctx, target, "shop", p.Key); err == nil {
		t.Fatal("dropped the one in use")
	}
	if err := e.Drop(ctx, target, p.Before, p.Key); err != nil {
		t.Fatal("remove the old one: ", err)
	}
	if got := as("app", state); got != before {
		t.Fatalf("after removing the old one: %s, want %s", got, before)
	}
	if got := as("root", "SELECT GROUP_CONCAT(SCHEMA_NAME) FROM information_schema.SCHEMATA WHERE SCHEMA_NAME LIKE 'shop%'"); got != "shop" {
		t.Errorf("databases left: %s", got)
	}

	// MySQL's client and server hold what TestRealEscape asks of MariaDB's.
	escapeMyWays(t, box, dump.String())

	// The same dump through a test restore, once this server is gone.
	remove()
	sb := &Sandbox{Run: Local{}, Dir: t.TempDir(), Prefix: box + "-"}
	tl, err := sb.LoadDump(ctx, MySQL, "shop", open())
	if err != nil {
		t.Fatal("test restore: ", err)
	}
	if len(tl.Tables) != 3 || tl.Rows() != 7 {
		t.Fatalf("test restore: %+v", tl)
	}
}
