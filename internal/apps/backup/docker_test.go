package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/sync/pull"
)

// These tests load real dumps into throwaway local database containers
// (named t119-...). They run only with FERRYBOX_DB_TESTS=1 and the images
// already pulled; one kind at a time with -run to spare the machine:
//
//	FERRYBOX_DB_TESTS=1 go test ./internal/apps/backup -run 'TestReal/postgres' -v

type realKind struct {
	kind, image string
	env         []string
	seed        string // run in the live database
	damage      string
	dump        []string // argv in the container, dump on stdout
	count       string   // prints the rows of items in the live database
	tool        []string // runs seed, damage and count
}

func realKinds(pw string) []realKind {
	return []realKind{
		{
			kind: Postgres, image: "postgres:17-alpine", env: []string{"POSTGRES_PASSWORD=" + pw, "POSTGRES_USER=app", "POSTGRES_DB=shop"},
			tool:   []string{"psql", "-X", "-q", "-A", "-t", "-v", "ON_ERROR_STOP=1", "-U", "app", "-d", "shop", "-c"},
			seed:   "CREATE TABLE items (id int PRIMARY KEY, name text); INSERT INTO items SELECT g, 'item ' || g FROM generate_series(1, 3) g;",
			damage: "DELETE FROM items WHERE id > 1; INSERT INTO items VALUES (9, 'oops');",
			count:  "SELECT count(*) FROM items",
			dump:   []string{"pg_dump", "-U", "app", "--format=plain", "shop"},
		},
		{
			kind: MySQL, image: "mariadb:11.8", env: []string{"MARIADB_ROOT_PASSWORD=" + pw, "MARIADB_DATABASE=shop"},
			tool:   []string{"sh", "-c", `MYSQL_PWD="$MARIADB_ROOT_PASSWORD" mariadb -uroot -N -B shop -e "$1"`, "sh"},
			seed:   "CREATE TABLE items (id int PRIMARY KEY, name text); INSERT INTO items VALUES (1,'a'),(2,'b'),(3,'c');",
			damage: "DELETE FROM items WHERE id > 1; INSERT INTO items VALUES (9, 'oops');",
			count:  "SELECT COUNT(*) FROM items",
			dump: []string{"sh", "-c", `MYSQL_PWD="$MARIADB_ROOT_PASSWORD" exec mariadb-dump -uroot --single-transaction --quick --routines --triggers --events ` +
				`--hex-blob --no-tablespaces --default-character-set=utf8mb4 --comments --skip-dump-date -- shop`},
		},
		{
			kind: MongoDB, image: "mongo:8", env: []string{"MONGO_INITDB_ROOT_USERNAME=root", "MONGO_INITDB_ROOT_PASSWORD=" + pw},
			tool: []string{"sh", "-c", `exec mongosh --quiet --norc -u root -p "$MONGO_INITDB_ROOT_PASSWORD" --authenticationDatabase admin shop --eval "$1"`, "sh"},
			seed: "db.items.insertMany([{_id: 1}, {_id: 2}, {_id: 3}]); db.orders.insertOne({_id: 1})", damage: "db.items.deleteMany({_id: {$gt: 1}}); db.items.insertOne({_id: 9})",
			count: "print(db.items.countDocuments({}))",
			dump:  []string{"sh", "-c", `exec mongodump --quiet --archive -u root -p "$MONGO_INITDB_ROOT_PASSWORD" --authenticationDatabase admin --db=shop`},
		},
		{
			kind: Redis, image: "redis:8-alpine",
			tool: []string{"sh", "-c", `for c in $1; do redis-cli $(echo "$c" | tr , ' ') >/dev/null; done; redis-cli DBSIZE`, "sh"},
			seed: "SET,a,1 SET,b,2 SET,c,3", damage: "DEL,b DEL,c SET,oops,9",
			count: "", dump: []string{"redis-cli", "--rdb", "-"},
		},
	}
}

func TestReal(t *testing.T) {
	if os.Getenv("FERRYBOX_DB_TESTS") != "1" {
		t.Skip("set FERRYBOX_DB_TESTS=1 to load dumps into local database containers")
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	pw := "t-" + hex.EncodeToString(b) // made now, never kept
	for _, k := range realKinds(pw) {
		t.Run(k.kind, func(t *testing.T) { testReal(t, k) })
	}
}

func docker(t *testing.T, stdin io.Reader, args ...string) string {
	t.Helper()
	out, err := output(context.Background(), Local{}, append([]string{"docker"}, args...), stdin)
	if err != nil {
		t.Fatalf("docker %s: %v", strings.Join(args[:min(3, len(args))], " "), err)
	}
	return strings.TrimSpace(out)
}

func testReal(t *testing.T, k realKind) {
	ctx := context.Background()
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	name := "t119-" + k.kind + "-" + hex.EncodeToString(b)
	net := name + "-net"
	docker(t, nil, "network", "create", "--internal", "--label", "t119=1", net)
	t.Cleanup(func() {
		// Everything this test made: its container, and the restores'
		// containers and volumes (named after it).
		out, _ := output(ctx, Local{}, []string{"docker", "ps", "-aq", "--filter", "name=^/" + name}, nil)
		for _, id := range strings.Fields(out) {
			_ = Local{}.Run(ctx, []string{"docker", "rm", "-f", id}, nil, nil)
		}
		out, _ = output(ctx, Local{}, []string{"docker", "volume", "ls", "-q", "--filter", "name=^" + name}, nil)
		for _, v := range strings.Fields(out) {
			_ = Local{}.Run(ctx, []string{"docker", "volume", "rm", v}, nil, nil)
		}
		_ = Local{}.Run(ctx, []string{"docker", "network", "rm", net}, nil, nil)
	})
	args := []string{"run", "-d", "--name", name, "--network", net, "--memory", "768m", "--label", "t119=1"}
	for _, e := range k.env {
		args = append(args, "-e", e)
	}
	docker(t, nil, append(args, k.image)...)
	run := func(q string) string {
		t.Helper()
		var out string
		err := wait(ctx, 90*time.Second, time.Second, func() (bool, error) {
			o, err := output(ctx, Local{}, append(append([]string{"docker", "exec", name}, k.tool...), q), nil)
			out = strings.TrimSpace(o)
			return err == nil, nil
		})
		if err != nil {
			t.Fatalf("%s in the container: %v (%s)", clip(q), err, out)
		}
		return out
	}
	count := func() string {
		t.Helper()
		if k.kind == Redis {
			return run("")
		}
		return run(k.count)
	}
	run(k.seed)
	if k.kind == MongoDB || k.kind == MySQL {
		time.Sleep(time.Second) // the image's first start restarts the server once
		run(k.count)
	}
	before := count()

	// Dump with the real tool, as Sync stores it.
	var raw, dump bytes.Buffer
	if err := (Local{}).Run(ctx, append([]string{"docker", "exec", name}, k.dump...), nil, &raw); err != nil {
		t.Fatal("dump: ", err)
	}
	if _, err := io.Copy(&dump, pull.CheckedDump(k.kind, &raw)); err != nil {
		t.Fatal("dump: ", err)
	}
	run(k.damage)
	damaged := count()
	if damaged == before {
		t.Fatalf("damage did nothing: %s", damaged)
	}

	e := &Engine{Run: Local{}}
	target := Target{Kind: k.kind, Container: name, Database: "shop"}
	if k.kind == Redis {
		target.Database = ""
	}

	// Refused before anything changes.
	cut := dump.Bytes()[:dump.Len()/2]
	if _, err := e.Prepare(ctx, target, bytes.NewReader(cut)); !errors.Is(err, ErrRefused) {
		t.Fatalf("a cut-off dump: %v", err)
	}
	if newerDump := makeNewer(t, k.kind, dump.Bytes()); newerDump != nil {
		if _, err := e.Prepare(ctx, target, bytes.NewReader(newerDump)); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "newer") && !strings.Contains(err.Error(), "older than") {
			t.Fatalf("a dump from a newer version: %v", err)
		}
	}
	if _, err := (&Engine{Run: Local{}, Margin: 1 << 60}).Prepare(ctx, target, bytes.NewReader(dump.Bytes())); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "disk") {
		t.Fatalf("too little disk: %v", err)
	}
	if got := count(); got != damaged {
		t.Fatalf("a refusal changed the database: %s, want %s", got, damaged)
	}

	// The dump step of a fill, and a test restore in a server of its own.
	var again bytes.Buffer
	if err := e.Dump(ctx, target, &again); err != nil {
		t.Fatal("dump: ", err)
	}
	if _, err := Inspect(k.kind, &again); err != nil {
		t.Fatal("the engine's dump: ", err)
	}
	sb := &Sandbox{Run: Local{}, Dir: t.TempDir(), Prefix: name + "-sandbox-", Image: func(Dump) string { return k.image }}
	tl, err := sb.LoadDump(ctx, k.kind, target.Database, bytes.NewReader(dump.Bytes()))
	if err != nil {
		t.Fatal("test restore: ", err)
	}
	t.Logf("test restore: %+v", tl)
	if tl.Rows() != map[string]int64{Postgres: 3, MySQL: 3, MongoDB: 4, Redis: 3}[k.kind] {
		t.Fatalf("test restore: %+v", tl)
	}

	// Load next to the one in use, and look.
	p, err := e.Prepare(ctx, target, bytes.NewReader(dump.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("plan: %s into %s, free %s", p.Dump.describe(), p.Aside, bytesText(p.Free))
	l, err := e.Load(ctx, p, bytes.NewReader(dump.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("loaded: %+v", l)
	if want := map[string]int64{Postgres: 3, MySQL: 3, MongoDB: 4, Redis: 3}[k.kind]; l.Rows() != want {
		t.Fatalf("the restored database has %d rows, want %d: %+v", l.Rows(), want, l)
	}
	if got := count(); got != damaged {
		t.Fatalf("the load changed the database in use: %s, want %s", got, damaged)
	}
	if _, err := e.Prepare(ctx, target, bytes.NewReader(dump.Bytes())); !errors.Is(err, ErrRefused) {
		t.Fatalf("a second load of the same dump: %v", err)
	}

	// Swap, back, and swap again.
	if _, err := e.Swap(ctx, target, p.Aside, p.Before, p.Key); err != nil {
		t.Fatal("swap: ", err)
	}
	if got := count(); got != before {
		t.Fatalf("after the swap: %s, want %s", got, before)
	}
	if _, err := e.Swap(ctx, target, p.Before, p.Aside, p.Key); err != nil {
		t.Fatal("back: ", err)
	}
	if got := count(); got != damaged {
		t.Fatalf("after going back: %s, want %s", got, damaged)
	}
	if _, err := e.Swap(ctx, target, p.Aside, p.Before, p.Key); err != nil {
		t.Fatal("swap again: ", err)
	}
	if got := count(); got != before {
		t.Fatalf("after the second swap: %s, want %s", got, before)
	}
	live := target.Database
	if k.kind == Redis {
		live = target.Container
	}
	if err := e.Drop(ctx, target, live, p.Key); err == nil {
		t.Fatal("dropped the one in use")
	}
	// The old one stays until the user removes it.
	if ok, err := e.driver(target).exists(ctx, p.Before); err != nil || !ok {
		t.Fatalf("the old one is gone after the swap: %v", err)
	}
	if err := e.Drop(ctx, target, p.Before, p.Key); err != nil {
		t.Fatal("remove the old one: ", err)
	}
	if got := count(); got != before {
		t.Fatalf("after removing the old one: %s, want %s", got, before)
	}
}

// makeNewer gives the dump as if a newer server made it, nil if a kind's
// dump cannot be changed that way here.
func makeNewer(t *testing.T, kind string, d []byte) []byte {
	var re, to string
	switch kind {
	case Postgres:
		re, to = "-- Dumped from database version ", "-- Dumped from database version 99"
	case MySQL:
		re, to = "-- Server version\t", "-- Server version\t99"
	case MongoDB, Redis:
		// The version's digits become 9s, so the length stays.
		key := map[string]string{MongoDB: "server_version\x00", Redis: "redis-ver"}[kind]
		i := bytes.Index(d, []byte(key))
		if i < 0 {
			t.Fatalf("no version in the %s dump", kind)
		}
		out := append([]byte{}, d...)
		for j := i + len(key) + 1; j < i+len(key)+12 && j < len(out); j++ {
			if out[j] >= '0' && out[j] <= '9' {
				out[j] = '9'
			}
		}
		return out
	}
	i := bytes.Index(d, []byte(re))
	if i < 0 {
		t.Fatalf("no version line in the %s dump", kind)
	}
	j := i + len(re) + bytes.IndexAny(d[i+len(re):], ".")
	return append(append(append([]byte{}, d[:i]...), to...), d[j:]...)
}
