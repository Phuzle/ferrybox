//go:build !windows

package backup

import (
	"context"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// 1. CREATE EXTENSION runs with search_path=pg_catalog and names no schema:
// PostgreSQL makes it in the first schema of search_path.
type stubPsql struct{ dir string }

func (s stubPsql) Run(ctx context.Context, argv []string, in io.Reader, out io.Writer) error {
	for i, a := range argv {
		if a == "-c" { // docker exec ... C sh -c SCRIPT sh args
			c := exec.Command("sh", append([]string{"-c", argv[i+1]}, argv[i+2:]...)...)
			c.Env = append(os.Environ(), "PATH="+s.dir+":"+os.Getenv("PATH"))
			c.Stdin, c.Stdout = in, out
			return c.Run()
		}
	}
	return nil
}

func TestR3BExtensionSchema(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	_ = os.WriteFile(filepath.Join(dir, "psql"), []byte("#!/bin/sh\n[ \"$1\" != --version ] || { echo 'psql (PostgreSQL) 17.6'; exit; }\n{ echo \"== $PGOPTIONS | $*\"; cat; } >>"+log+"\n"), 0o755)
	p := &pgDriver{r: stubPsql{dir}, t: Target{Kind: Postgres, Container: "c", Database: "shop"}}
	_ = p.load(context.Background(), "shop_restore_abcd1234", Dump{Extensions: []string{"uuid-ossp"}}, strings.NewReader(""))
	b, _ := os.ReadFile(log)
	for _, part := range strings.Split(string(b), "== ") {
		if strings.Contains(part, "CREATE EXTENSION") {
			t.Log(part)
			if strings.Contains(part, "search_path=pg_catalog") && !regexp.MustCompile(`(?i)SCHEMA|SET search_path`).MatchString(part) {
				t.Error("the extension is made in pg_catalog; the dump says public.uuid_generate_v4()")
			}
		}
	}
}

// 2. Ordinary functions with a parameter named begin.
func TestR3BOrdinaryDumps(t *testing.T) {
	for name, s := range map[string]string{
		"parameter begin": "CREATE FUNCTION public.slots(begin timestamp without time zone, \"end\" timestamp without time zone) RETURNS integer\n    LANGUAGE sql\n    AS $$ select 1 $$;\n",
		"policy begin":    "CREATE POLICY p ON public.items USING ((begin < now()));\n",
		"policy case":     "CREATE POLICY p ON public.items USING (CASE WHEN true THEN true ELSE false END);\n",
		"publication":     "CREATE PUBLICATION pub FOR TABLE ONLY public.items;\n",
		"large object":    "SELECT pg_catalog.lo_create('16385');\nALTER LARGE OBJECT 16385 OWNER TO app;\n",
		"grant":           "GRANT SELECT ON TABLE public.items TO ro;\nALTER DEFAULT PRIVILEGES FOR ROLE app IN SCHEMA public GRANT SELECT ON TABLES TO ro;\n",
		"owner w space":   "ALTER TABLE public.items OWNER TO \"my app\";\n",
		"atomic":          "CREATE FUNCTION public.a() RETURNS integer\n    LANGUAGE sql\n    BEGIN ATOMIC\n SELECT CASE WHEN true THEN 1 ELSE 2 END AS x;\nEND;\n",
	} {
		d := strings.Replace(pgDump, "COPY public", s+"COPY public", 1)
		_, err := Inspect(Postgres, strings.NewReader(d))
		b, ferr := io.ReadAll(pgLoadFilter(strings.NewReader(d)))
		t.Logf("%-16s accepted=%v %v | filter %v, OWNER TO left: %v", name, err == nil, err, ferr, strings.Contains(string(b), "OWNER TO"))
		if err != nil {
			t.Errorf("%s: an ordinary dump is refused", name)
		}
	}
}

// 3. Look counts ONLY the parent of a partitioned table: always 0.
func TestR3BPartitioned(t *testing.T) {
	if strings.Contains(pgLook, "FROM ONLY") && strings.Contains(pgLook, "'p'") {
		t.Error("a partitioned table (relkind p) holds no rows itself: SELECT count(*) FROM ONLY parent is 0, on both sides of the comparison")
	}
}

// 4. The redis settle: the link drops at `docker volume inspect` of the look.
type flakyHost struct {
	*stubHost
	flaky atomic.Bool
	hit   atomic.Int32
	what  string
}

func (f *flakyHost) Run(ctx context.Context, argv []string, in io.Reader, out io.Writer) error {
	if len(argv) > 2 && strings.HasPrefix(strings.Join(argv, " "), "docker "+f.what) && f.flaky.CompareAndSwap(true, false) {
		f.hit.Add(1)
		return apps.ErrNoAnswer
	}
	return f.stubHost.Run(ctx, argv, in, out)
}

func TestR3BRedisFlakyLook(t *testing.T) {
	h := &flakyHost{stubHost: newStubHost(t, 0), what: "volume inspect"}
	m := mgrFor(t, h)
	tg := Target{Kind: Redis, Container: "live", App: "shop", Environment: "production"}
	const dump = "REDIS0011\xfa\x09redis-ver\x058.0.0\xff12345678"
	_, err := m.Begin(context.Background(), "s", "r", "x", tg, opener(dump), "")
	var need *ConfirmNeeded
	if !errors.As(err, &need) {
		t.Fatal(err)
	}
	r, err := m.Begin(context.Background(), "s", "r", "x", tg, opener(dump), need.Token)
	if err != nil {
		t.Fatal(err)
	}
	r = waitState(t, m, r.ID)
	_, err = m.Swap(context.Background(), r.ID, "")
	if !errors.As(err, &need) {
		t.Fatal(err)
	}
	// The swap's command: answer lost at once, it ends by itself.
	h.lost = 3 * time.Second
	go func() {
		for !strings.Contains(h.log(), "rm "+r.Aside) {
			time.Sleep(10 * time.Millisecond)
		}
		h.flaky.Store(true)
	}()
	_, err = m.Swap(context.Background(), r.ID, need.Token)
	time.Sleep(time.Second)
	got, _ := m.Get(context.Background(), r.ID)
	s := h.state()
	t.Logf("hit=%d err=%v state=%s error=%q; live has %d keys (2 = restored)", h.hit.Load(), err, got.State, got.Error, s.C["live"].N)
	if h.hit.Load() > 0 && s.C["live"].N == 2 && got.State == StateReady {
		t.Error("one lost answer in the look: a swap that took place is recorded as not, with no way back")
	}
}

// 5. A host another ferrybox took over: the swap surely did not run.
type otherOwner struct{ *fakePG }

func (o otherOwner) Run(ctx context.Context, argv []string, in io.Reader, out io.Writer) error {
	if argv[0] == "sh" || argv[0] == "/bin/sh" {
		_, _ = io.WriteString(out, "ferrybox:owner\n")
		return nil
	}
	return o.fakePG.Run(ctx, argv, in, out)
}

func TestR3BOtherOwnerForever(t *testing.T) {
	f := otherOwner{&fakePG{dbs: map[string]int64{"shop": 1}, free: 10 << 30}}
	m := mgrFor(t, f)
	tg := Target{Kind: Postgres, Container: "c", Database: "shop", App: "shop", Environment: "production"}
	_, err := m.Begin(context.Background(), "s", "db", "x", tg, opener(pgDump), "")
	var need *ConfirmNeeded
	if !errors.As(err, &need) {
		t.Fatal(err)
	}
	r, err := m.Begin(context.Background(), "s", "db", "x", tg, opener(pgDump), need.Token)
	if err != nil {
		t.Fatal(err)
	}
	waitState(t, m, r.ID)
	_, err = yes(t, context.Background(), m.Swap, r.ID)
	time.Sleep(3 * time.Second)
	got, _ := m.Get(context.Background(), r.ID)
	t.Logf("%v\nstate=%s %q busy=%v", err, got.State, got.Error, m.Busy())
	if got.State == StateUnknown {
		t.Error("the swap was refused before it began, but it stays unknown for good, and self-update waits for it")
	}
}

// 6. handOver runs before the lock: a busy host leaves the hostile database
// the owner's (the superuser in the official image).
type busyPG struct {
	*fakePG
	sup []string
}

func (o *busyPG) Run(ctx context.Context, argv []string, in io.Reader, out io.Writer) error {
	if argv[0] == "sh" {
		_, _ = io.WriteString(out, "ferrybox:busy\n")
		return nil
	}
	if in != nil {
		b, _ := io.ReadAll(in)
		if strings.Contains(string(b), "REASSIGN") {
			o.sup = append(o.sup, strings.TrimSpace(string(b)))
		}
		in = strings.NewReader(string(b))
	}
	return o.fakePG.Run(ctx, argv, in, out)
}

func TestR3BHandOverBeforeLock(t *testing.T) {
	f := &busyPG{fakePG: &fakePG{dbs: map[string]int64{"shop": 1, "shop_restore_abcd1234": 2}, free: 10 << 30}}
	e := &Engine{Run: f}
	_, err := e.Swap(context.Background(), Target{Kind: Postgres, Container: "c", Database: "shop", App: "shop", Environment: "production"}, "shop_restore_abcd1234", "shop_before_abcd1234", "abcd1234")
	t.Logf("%v; %q", err, f.sup)
	if errors.Is(err, ErrBusy) && len(f.sup) > 0 {
		t.Error("the swap did not run (busy), yet the restored database is the owner's already")
	}
}

// 7. MySQL: the way back to a database that had no tables, cut before it ran.
type emptyMy struct{ tables map[string]int }

func (m *emptyMy) Run(_ context.Context, argv []string, in io.Reader, out io.Writer) error {
	if argv[1] == "inspect" {
		return nil
	}
	b, _ := io.ReadAll(in)
	s := string(b)
	if n := regexp.MustCompile(`TABLES WHERE TABLE_SCHEMA = '([^']+)'`).FindStringSubmatch(s); n != nil {
		_, _ = io.WriteString(out, map[bool]string{true: "0\n", false: "3\n"}[m.tables[n[1]] == 0])
	} else if strings.Contains(s, "SCHEMATA") {
		_, _ = io.WriteString(out, "1\n")
	}
	return nil
}

func TestR3BMySQLEmptyBefore(t *testing.T) {
	// The restore is in use (shop has tables); before (the old one) is empty.
	d := &myDriver{r: &emptyMy{tables: map[string]int{"shop": 3}}, t: Target{Kind: MySQL, Container: "c", Database: "shop"}}
	ok, err := d.swapped(context.Background(), "shop_before_abcd1234", "shop_restore_abcd1234", "")
	t.Logf("going back never ran; swapped says %v %v", ok, err)
	if ok {
		t.Error("going back that never ran is taken as done")
	}
}
