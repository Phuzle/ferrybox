package backup

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"os"
	"strings"
	"testing"
)

// TestRealRights: who may connect to a PostgreSQL database is the same after
// a restore as before it, and nobody gets into the restored copy before the
// swap. One local postgres:17 container without a network, removed with its
// volume; its users connect over its own loopback.
//
//	FERRYBOX_DB_TESTS=1 go test ./internal/apps/backup -run TestRealRights -v
func TestRealRights(t *testing.T) {
	if os.Getenv("FERRYBOX_DB_TESTS") != "1" {
		t.Skip("set FERRYBOX_DB_TESTS=1 to load dumps into local database containers")
	}
	b := make([]byte, 8)
	_, _ = rand.Read(b)
	box := escapeBox(t, "postgres:17-alpine", "POSTGRES_PASSWORD=t-"+hex.EncodeToString(b), "POSTGRES_USER=admin")
	psql := []string{"psql", "-X", "-q", "-A", "-t", "-v", "ON_ERROR_STOP=1", "-h", "127.0.0.1"}
	ready(t, box, append(psql, "-U", "admin", "-d", "postgres", "-c", "SELECT 1")...) // only the last start listens there
	run := func(db, q string) string {
		t.Helper()
		out, err := inBox(t, box, append(psql, "-U", "admin", "-d", db, "-c", q)...)
		if err != nil {
			t.Fatalf("%s: %v", clip(q), err)
		}
		return strings.TrimSpace(out)
	}
	// Two that get in, one that does not, one with a name to quote.
	users := []string{"reader", "writer", "guest", `O'dd "one`}
	run("postgres", `CREATE ROLE reader LOGIN; CREATE ROLE writer LOGIN; CREATE ROLE guest LOGIN; CREATE ROLE "O'dd ""one" LOGIN; CREATE ROLE shop_owner LOGIN`)

	for _, c := range []struct {
		name, owner, rights string
		in                  string // of users, who gets in: "1101"
	}{
		{"closed", "admin", `REVOKE ALL ON DATABASE closed FROM PUBLIC; GRANT CONNECT ON DATABASE closed TO reader WITH GRANT OPTION;
			SET ROLE reader; GRANT CONNECT ON DATABASE closed TO writer; RESET ROLE; GRANT CREATE, TEMPORARY ON DATABASE closed TO writer`, "1100"},
		{"owned", "shop_owner", `REVOKE CONNECT ON DATABASE owned FROM PUBLIC; GRANT CONNECT ON DATABASE owned TO writer, "O'dd ""one"`, "0101"},
		{"plain", "shop_owner", "", "1111"},
		{"self", "shop_owner", `REVOKE ALL ON DATABASE self FROM PUBLIC, shop_owner`, "0000"},
	} {
		t.Run(c.name, func(t *testing.T) {
			ctx := context.Background()
			run("postgres", "CREATE DATABASE "+c.name+" OWNER "+c.owner)
			run(c.name, "CREATE TABLE items (id int PRIMARY KEY); INSERT INTO items VALUES (1), (2), (3)")
			if c.rights != "" {
				run("postgres", c.rights)
			}
			// rights is who has what, by whoever granted it.
			rights := func(db string) string {
				return run("postgres", "SELECT coalesce(string_agg(DISTINCT x, ' ' ORDER BY x), 'none') FROM (SELECT (CASE WHEN a.grantee = 0 THEN 'PUBLIC' ELSE pg_get_userbyid(a.grantee)::text END) || ':' || a.privilege_type || CASE WHEN bool_or(a.is_grantable) AND a.grantee <> d.datdba THEN '*' ELSE '' END AS x FROM pg_database d, aclexplode(coalesce(d.datacl, acldefault('d', d.datdba))) a WHERE d.datname = "+qlit(db)+" GROUP BY a.grantee, a.privilege_type, d.datdba) r")
			}
			ownerOf := func(db string) string {
				return run("postgres", "SELECT pg_get_userbyid(datdba) FROM pg_database WHERE datname = "+qlit(db))
			}
			getsIn := func(db string) string {
				s := ""
				for _, u := range users {
					out, err := inBox(t, box, append(psql, "-U", u, "-d", db, "-c", "SELECT 1")...)
					switch {
					case err == nil && strings.TrimSpace(out) == "1":
						s += "1"
					case err != nil && strings.Contains(err.Error(), "permission denied for database"):
						s += "0"
					default:
						t.Fatalf("%s into %s: %q %v", u, db, out, err)
					}
				}
				return s
			}
			want := rights(c.name)
			t.Logf("rights: %s", want)
			if got := getsIn(c.name); got != c.in {
				t.Fatalf("before: %s get in, want %s", got, c.in)
			}

			e := &Engine{Run: Local{}}
			target := Target{Kind: Postgres, Container: box, Database: c.name}
			var dump bytes.Buffer
			if err := e.Dump(ctx, target, &dump); err != nil {
				t.Fatal("dump: ", err)
			}
			run(c.name, "DELETE FROM items WHERE id > 1")
			p, err := e.Prepare(ctx, target, bytes.NewReader(dump.Bytes()))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := e.Load(ctx, p, bytes.NewReader(dump.Bytes())); err != nil {
				t.Fatal("load: ", err)
			}
			if got := getsIn(p.Aside); got != "0000" {
				t.Errorf("the copy before the swap: %s get in, want nobody", got)
			}
			after := func(what, items, want, in string) {
				t.Helper()
				if got := run(c.name, "SELECT count(*) FROM items"); got != items {
					t.Errorf("%s: %s items, want %s", what, got, items)
				}
				if got := rights(c.name); got != want {
					t.Errorf("%s: rights %s, want %s", what, got, want)
				}
				if got := ownerOf(c.name); got != c.owner {
					t.Errorf("%s: %s owns it, want %s", what, got, c.owner)
				}
				if got := getsIn(c.name); got != in {
					t.Errorf("%s: %s get in, want %s", what, got, in)
				}
			}
			swap := func(in, out string) {
				t.Helper()
				if _, err := e.Swap(ctx, target, in, out, p.Key); err != nil {
					t.Fatal(err)
				}
			}

			// Rights that can't be carried over: nothing is renamed.
			run("postgres", "UPDATE pg_database SET datacl = coalesce(datacl, acldefault('d', datdba)) || makeaclitem(999999, datdba, 'CONNECT', false) WHERE datname = "+qlit(c.name))
			if _, err := e.Swap(ctx, target, p.Aside, p.Before, p.Key); err == nil {
				t.Fatal("swapped, though a right could not be carried over")
			} else {
				t.Logf("not carried over: %s", firstLine(err.Error()))
			}
			if ok, err := e.Swapped(ctx, target, p.Aside, p.Before, p.Key); err != nil || ok {
				t.Fatalf("after a failed swap: swapped %v %v", ok, err)
			}
			if got := getsIn(p.Aside); got != "0000" {
				t.Errorf("the copy after a failed swap: %s get in, want nobody", got)
			}
			run("postgres", "UPDATE pg_database SET datacl = NULL WHERE datname = "+qlit(c.name))
			if c.rights != "" {
				run("postgres", c.rights)
			}
			after("after a failed swap", "1", want, c.in)

			swap(p.Aside, p.Before)
			after("after the swap", "3", want, c.in)
			if got := rights(p.Before); got != want {
				t.Errorf("the old one, kept: rights %s, want %s", got, want)
			}

			// Rights changed on the restored one: going back, the old one
			// still has its own.
			run("postgres", "REVOKE ALL ON DATABASE "+c.name+" FROM PUBLIC, reader CASCADE; GRANT CONNECT ON DATABASE "+c.name+" TO guest WITH GRANT OPTION")
			changed := rights(c.name)
			swap(p.Before, p.Aside)
			after("after going back", "1", want, c.in)
			if got := rights(p.Aside); got != changed {
				t.Errorf("the restored one, aside again: rights %s, want its own %s", got, changed)
			}

			// Changed on the one in use before the next swap: carried over.
			run("postgres", "GRANT TEMPORARY ON DATABASE "+c.name+" TO reader")
			want = rights(c.name)
			swap(p.Aside, p.Before)
			after("after the second swap", "3", want, c.in)
			if got := run("postgres", "SELECT count(*) FROM pg_roles WHERE rolname LIKE 'fbx%'"); got != "0" {
				t.Errorf("%s load roles are left", got)
			}
			if err := e.Drop(ctx, target, p.Before, p.Key); err != nil {
				t.Fatal("remove the old one: ", err)
			}
			after("after removing the old one", "3", want, c.in)
		})
	}
}
