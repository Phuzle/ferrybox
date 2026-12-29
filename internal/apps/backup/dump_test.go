package backup

import (
	"bytes"
	"encoding/binary"
	"errors"
	"strings"
	"testing"
)

const pgDump = `--
-- PostgreSQL database dump
--

\restrict abc123

-- Dumped from database version 17.2 (Debian 17.2-1)
-- Dumped by pg_dump version 17.2 (Debian 17.2-1)

SET statement_timeout = 0;
CREATE TABLE public.items (id integer, name text);
ALTER TABLE public.items OWNER TO app;
COPY public.items (id, name) FROM stdin;
1	\N
2	\\! not a command, data
\.

--
-- PostgreSQL database dump complete
--

\unrestrict abc123

`

const myDump = `/*M!999999\- enable the sandbox mode */
-- MariaDB dump 10.19-11.8.2-MariaDB, for debian-linux-gnu (aarch64)
--
-- Host: localhost    Database: shop
-- ------------------------------------------------------
-- Server version	11.8.2-MariaDB-ubu2404

/*!40101 SET NAMES utf8mb4 */;
CREATE TABLE ` + "`items`" + ` (id int);
INSERT INTO ` + "`items`" + ` VALUES (1),(2);
/*!50003 CREATE*/ /*!50017 DEFINER=` + "`root`@`localhost`" + `*/ /*!50003 TRIGGER t BEFORE INSERT ON items FOR EACH ROW SET NEW.id = NEW.id */;

-- Dump completed
`

func TestInspectSQL(t *testing.T) {
	d, err := Inspect(Postgres, strings.NewReader(pgDump))
	if err != nil {
		t.Fatal(err)
	}
	if d.Server != "17.2" || d.Tool != "17.2" || d.Size != int64(len(pgDump)) || len(d.Sum) != 64 {
		t.Fatalf("%+v", d)
	}
	if d, err := Inspect(MySQL, strings.NewReader(myDump)); err != nil || d.Server != "11.8.2-MariaDB-ubu2404" {
		t.Fatalf("%+v %v", d, err)
	}
	bad := map[string][]string{
		Postgres: {`\connect postgres`, `\! rm -rf /`, `DROP DATABASE shop;`, `ALTER ROLE app SUPERUSER;`, `CREATE ROLE x;`, `COPY t FROM PROGRAM 'id';`, `SET ROLE postgres;`, `ALTER SYSTEM SET x = 1;`},
		MySQL:    {"USE `other`;", "DROP DATABASE shop;", "/*!40000 DROP DATABASE IF EXISTS `shop`*/;", `\! id`, "system id", "GRANT ALL ON *.* TO x;", "CREATE USER x;", "SELECT 1 INTO OUTFILE '/tmp/x';", "LOAD DATA INFILE '/etc/passwd' INTO TABLE t;", "SET GLOBAL general_log = 1;"},
	}
	for kind, lines := range bad {
		base := pgDump
		if kind == MySQL {
			base = myDump
		}
		for _, l := range lines {
			i := strings.Index(base, "CREATE TABLE")
			dump := base[:i] + l + "\n" + base[i:]
			if _, err := Inspect(kind, strings.NewReader(dump)); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "outside") {
				t.Errorf("%s %q: %v", kind, l, err)
			}
		}
	}
	// Cut off: refused before anything else.
	for kind, dump := range map[string]string{Postgres: pgDump, MySQL: myDump} {
		if _, err := Inspect(kind, strings.NewReader(dump[:len(dump)/2])); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "early") {
			t.Errorf("%s cut off: %v", kind, err)
		}
	}
	if _, err := Inspect("sqlite", strings.NewReader("x")); !errors.Is(err, ErrRefused) {
		t.Error(err)
	}
}

func bsonString(key, val string) []byte {
	b := []byte{0x02}
	b = append(b, key...)
	b = append(b, 0)
	b = binary.LittleEndian.AppendUint32(b, uint32(len(val)+1))
	b = append(b, val...)
	return append(b, 0)
}

func bsonDocOf(fields ...[]byte) []byte {
	body := bytes.Join(fields, nil)
	b := binary.LittleEndian.AppendUint32(nil, uint32(len(body)+5))
	return append(append(b, body...), 0)
}

func TestInspectMongoAndRedis(t *testing.T) {
	a := binary.LittleEndian.AppendUint32(nil, 0x8199e26d)
	a = append(a, bsonDocOf(bsonString("version", "0.1"), bsonString("server_version", "8.0.4"), bsonString("tool_version", "100.10"))...)
	a = append(a, bsonDocOf(bsonString("db", "shop"), bsonString("collection", "items"))...)
	a = append(a, bsonDocOf(bsonString("db", "shop"), bsonString("collection", "orders"))...)
	a = binary.LittleEndian.AppendUint32(a, 0xffffffff)
	a = append(a, []byte("data")...)
	a = binary.LittleEndian.AppendUint32(a, 0xffffffff)
	d, err := Inspect(MongoDB, bytes.NewReader(a))
	if err != nil || d.Server != "8.0.4" || len(d.Databases) != 1 || d.Databases[0] != "shop" {
		t.Fatalf("%+v %v", d, err)
	}
	if _, err := Inspect(MongoDB, bytes.NewReader(a[:len(a)-3])); !errors.Is(err, ErrRefused) {
		t.Fatal(err)
	}

	r := []byte("REDIS0012")
	r = append(r, 0xfa, 9)
	r = append(r, "redis-ver"...)
	r = append(r, 5)
	r = append(r, "8.2.1"...)
	r = append(r, 0xfa, 10)
	r = append(r, "redis-bits"...)
	r = append(r, 0xc0, 64)
	r = append(r, 0xff, 1, 2, 3, 4, 5, 6, 7, 8)
	d, err = Inspect(Redis, bytes.NewReader(r))
	if err != nil || d.Server != "8.2.1" {
		t.Fatalf("%+v %v", d, err)
	}
	if _, err := Inspect(Redis, bytes.NewReader(r[:len(r)-12])); !errors.Is(err, ErrRefused) {
		t.Fatal(err)
	}
}

func TestNewer(t *testing.T) {
	for _, c := range []struct {
		a, b  string
		major bool
		want  bool
	}{
		{"18.1", "17.9", true, true}, {"17.9", "17.2", true, false}, {"17.9", "17.2", false, true},
		{"8.4.3", "8.0.40", false, true}, {"11.8.2-MariaDB", "11.8.10-MariaDB", false, false},
		{"5.5.5-10.11.6-MariaDB", "11.8.2-MariaDB", false, false}, {"", "17", true, false},
	} {
		if got := newer(c.a, c.b, c.major); got != c.want {
			t.Errorf("newer(%q, %q, %v) = %v", c.a, c.b, c.major, got)
		}
	}
}

func TestTargetCheck(t *testing.T) {
	for _, bad := range []Target{
		{Kind: Postgres, Container: "db", Database: "shop; DROP"},
		{Kind: Postgres, Container: "db", Database: ""},
		{Kind: Postgres, Container: "-x", Database: "shop"},
		{Kind: Redis, Container: "cache", Database: "0"},
		{Kind: "sqlite", Container: "db", Database: "shop"},
	} {
		if err := bad.Check(); !errors.Is(err, ErrRefused) {
			t.Errorf("%+v: %v", bad, err)
		}
	}
	if err := (Target{Kind: MySQL, Container: "shop_production_db", Database: "shop-1"}).Check(); err != nil {
		t.Error(err)
	}
}
