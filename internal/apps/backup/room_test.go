//go:build !windows

package backup

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// rdbHead is the start of an RDB file whose server used mem bytes.
func rdbHead(mem uint32) string {
	b := append([]byte("\xfa\x09redis-ver\x058.0.0\xfa\x08used-mem\xc2"), 0, 0, 0, 0)
	binary.LittleEndian.PutUint32(b[len(b)-4:], mem)
	return string(b)
}

// ints is s as the stand-in docker's JSON has bytes.
func ints(s string) (out []int) {
	for _, b := range []byte(s) {
		out = append(out, int(b))
	}
	return out
}

func (h *stubHost) put(key string, v any) {
	h.t.Helper()
	f := filepath.Join(h.dir, "s.json")
	b, _ := os.ReadFile(f)
	m := map[string]any{}
	_ = json.Unmarshal(b, &m)
	m[key] = v
	b, _ = json.Marshal(m)
	if err := os.WriteFile(f, b, 0o600); err != nil {
		h.t.Fatal(err)
	}
}

func TestRedisHead(t *testing.T) {
	for in, want := range map[string]int64{"REDIS0011" + rdbHead(300<<20): 300 << 20, "REDIS0011\xfa\x09redis-ver\x058.0.0\xff": 0, "REDIS0011" + rdbHead(1<<31): 0} {
		server, mem := redisHead([]byte(in))
		if server != "8.0.0" || mem != want {
			t.Errorf("%q: %s %d, want %d", in, server, mem, want)
		}
	}
	if got := redisLimit(10, 1<<62); got > 1<<51 || got < 0 {
		t.Errorf("a limit out of reason: %d", got)
	}
	if got := redisLimit(100<<20, 0); got != 600<<20+redisBase {
		t.Errorf("no word on memory: %d", got)
	}
}

// A redis dump that does not fit in the host's memory is refused before
// anything is made, and the container of one that fits has a limit.
func TestRedisMemory(t *testing.T) {
	ctx := context.Background()
	h := newStubHost(t, 0)
	dump := "REDIS0011" + rdbHead(200<<20) + "\xff12345678"
	h.put("head", ints(rdbHead(200<<20)))
	h.put("mem", 500<<20)
	e := &Engine{Run: h}
	tg := Target{Kind: Redis, Container: "live"}
	// 300 MiB and 64 for its own container, 200 for the one in use, 128 left.
	if _, err := e.Prepare(ctx, tg, strings.NewReader(dump)); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "too little memory") {
		t.Fatalf("500 MiB free: %v", err)
	}
	h.put("mem", 700<<20)
	p, err := e.Prepare(ctx, tg, strings.NewReader(dump))
	if err != nil {
		t.Fatal(err)
	}
	if want := int64(2*len(dump)) + 2*1000 + DefaultMargin; p.Need != want {
		t.Errorf("the disk needed is %d, want %d (with the copy of the one in use, twice)", p.Need, want)
	}
	if len(h.state().C) != 1 || len(h.state().V) != 0 {
		t.Fatalf("the check made something: %+v", h.state())
	}
	if _, err := e.Load(ctx, p, strings.NewReader(dump)); err != nil {
		t.Fatal(err)
	}
	if log := h.log(); !strings.Contains(log, "run --memory 381681664 --memory-swap 381681664") {
		t.Errorf("no limit of 364 MiB:\n%s", log)
	}
}

// What a restore does not bring along is said where the user looks before
// the swap, and stays said after it.
func TestNotCopied(t *testing.T) {
	ctx := context.Background()
	f := &fakePG{dbs: map[string]int64{"shop": 1}, free: 10 << 30, beside: "setting\tsearch_path\nsetting\twork_mem for shop_read\nconnect\tapp\nconnect\tshop_read\nclosed\t\n"}
	m := testManager(t, f)
	tg := Target{Kind: Postgres, Container: "db", Database: "shop"}
	_, err := m.Begin(ctx, "s", "db", "x", tg, opener(pgDump), "")
	var need *ConfirmNeeded
	if !errors.As(err, &need) {
		t.Fatal(err)
	}
	r, err := m.Begin(ctx, "s", "db", "x", tg, opener(pgDump), need.Token)
	if err != nil {
		t.Fatal(err)
	}
	r = waitState(t, m, r.ID)
	want := "The settings of shop are not in a backup: after the swap, set them again (search_path, work_mem for shop_read). " +
		"Only some users may connect to shop now. After the swap every user of this server may, until you take that away again and let only these in: app, shop_read."
	if r.State != StateReady || r.NotCopied != want {
		t.Fatalf("%s %q", r.State, r.NotCopied)
	}
	if r, err = yes(t, ctx, m.Swap, r.ID); err != nil || r.State != StateSwapped || r.NotCopied != want {
		t.Fatalf("after the swap: %+v %v", r, err)
	}
	f.beside = ""
	if s, err := m.Engine.NotCopied(ctx, tg); err != nil || s != "" {
		t.Fatalf("nothing beside it: %q %v", s, err)
	}
	f.failSQL = "pg_db_role_setting"
	if _, err := m.Engine.NotCopied(ctx, tg); err == nil {
		t.Fatal("a question that failed gave no error")
	}
}

func TestEmptyDump(t *testing.T) {
	ctx := context.Background()
	const head = "--\n-- PostgreSQL database dump\n--\nSET statement_timeout = 0;\n"
	mongo := func(docs ...[]byte) string {
		b := []byte{0x6d, 0xe2, 0x99, 0x81}
		b = append(b, bsonDocOf(bsonString("server_version", "8.0.4"))...)
		for _, d := range docs {
			b = append(b, d...)
		}
		return string(b) + "\xff\xff\xff\xff"
	}
	for name, c := range map[string]struct {
		kind, dump string
		want       bool
	}{
		"postgres, none":  {Postgres, head, true},
		"postgres, one":   {Postgres, head + "CREATE TABLE public.items (\n    id integer\n);\n", false},
		"postgres, other": {Postgres, head + "CREATE UNLOGGED TABLE public.items (id integer);\n", false},
		"postgres, big":   {Postgres, head + strings.Repeat("-- x\n", 1<<18), false},
		"mysql, none":     {MySQL, "-- MySQL dump\n", true},
		"mysql, one":      {MySQL, "CREATE TABLE `items` (\n  `id` int\n);\n", false},
		"mongodb, none":   {MongoDB, mongo(), true},
		"mongodb, one":    {MongoDB, mongo(bsonDocOf(bsonString("db", "shop"), bsonString("collection", "items"))), false},
		"redis":           {Redis, "REDIS0011\xff12345678", false},
	} {
		opened := 0
		s := &Service{Snapshots: func(_ context.Context, d Data, tag string) (Opener, error) {
			if d.Target.Database != "shop" || tag != "t1" {
				t.Errorf("%s: asked for %q at %q", name, d.Target.Database, tag)
			}
			return func(context.Context) (io.ReadCloser, error) {
				opened++
				return io.NopCloser(strings.NewReader(c.dump)), nil
			}, nil
		}}
		d := Data{Service: "db", Target: Target{Kind: c.kind, Container: "db"}}
		l := Link{Tenant: "app-1", Job: "db", Database: "shop"}
		for range 2 {
			if got := s.emptyDump(ctx, d, l, "t1"); got != c.want {
				t.Errorf("%s: %v", name, got)
			}
		}
		if opened != 1 {
			t.Errorf("%s: read %d times", name, opened)
		}
	}
	s := &Service{Snapshots: func(context.Context, Data, string) (Opener, error) { return nil, ErrNotFound }}
	if s.emptyDump(ctx, Data{}, Link{}, "t1") {
		t.Error("a snapshot that can't be read is said to be empty")
	}
}
