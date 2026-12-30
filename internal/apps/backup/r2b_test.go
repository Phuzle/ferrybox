package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Port of the lead's TestReviewBackThenThrowAway.
func TestReviewBackThenThrowAway(t *testing.T) {
	ctx := context.Background()
	f := &fakePG{dbs: map[string]int64{"shop": 1}, free: 10 << 30}
	m := testManager(t, f)
	a := beginPG(t, m, "a", pgDump)
	if _, err := yes(t, ctx, m.Swap, a.ID); err != nil {
		t.Fatal(err)
	}
	f.dbs["shop"] = 777
	if _, err := yes(t, ctx, m.Back, a.ID); err != nil {
		t.Fatal(err)
	}
	_, err := m.ThrowAway(ctx, a.ID, "")
	var need *ConfirmNeeded
	if !errors.As(err, &need) || f.dbs[a.Aside] != 777 {
		t.Fatalf("a day of writes removed without a yes: %v %v", err, f.dbs)
	}
	t.Log(need.Warning)
}

func rescan(kind, sent string) error {
	_, err := scanSQL(kind, strings.NewReader(sent))
	return err
}

// NEW: what the check accepts, and what psql then gets. pgLoadFilter takes
// lines out by their text alone, inside strings too, so psql reads another
// text than the one checked. The project's own scanner is the judge of what
// psql gets.
func TestR2BFilterMakesCommand(t *testing.T) {
	for name, bad := range map[string]string{
		"own key kept":   "SELECT 1\nCOMMENT ON EXTENSION ' ;\n\\unrestrict abc123\n\\! touch /tmp/owned\n';\n",
		"no key needed":  "SELECT 1\nCOMMENT ON EXTENSION ' ;\n\\! touch /tmp/owned\n';\n",
		"function's end": "CREATE FUNCTION f() RETURNS void LANGUAGE plpgsql AS $$begin end\nCOMMENT ON EXTENSION x$$;\nCREATE FUNCTION g() RETURNS void LANGUAGE plpgsql AS $$\n\\! touch /tmp/owned\n$$;\n",
	} {
		d := strings.Replace(pgDump, "SET statement", bad+"SET statement", 1)
		info, err := Inspect(Postgres, strings.NewReader(d))
		if err != nil {
			t.Logf("%s: refused: %v", name, err)
			continue
		}
		b, _ := io.ReadAll(pgLoadFilter(strings.NewReader(d)))
		if err := rescan(Postgres, string(b)); err != nil {
			t.Errorf("%s: accepted (restricted=%v, so ferrybox adds no \\restrict of its own), but psql gets: %v", name, info.Restricted, err)
		}
	}
}

// NEW: places where psql and mysql split the text otherwise than the check.
func TestR2BLexers(t *testing.T) {
	for name, bad := range map[string]string{
		"open parenthesis (psql does not end a statement in one)": "SELECT (1;\nCOPY t FROM stdin;\n\\! touch /tmp/owned\n\\.\n",
		"BEGIN ATOMIC body":               "CREATE FUNCTION f() RETURNS int BEGIN ATOMIC SELECT 1;\nCOPY t FROM stdin;\n\\! touch /tmp/owned\n\\.\n",
		"standard_conforming_strings off": "SET standard_conforming_strings = off;\nSELECT 'a\\'';\n\\! touch /tmp/owned\n-- ';\n",
	} {
		d := strings.Replace(pgDump, "SET statement", bad+"SET statement", 1)
		if _, err := Inspect(Postgres, strings.NewReader(d)); err == nil {
			t.Errorf("postgres accepted: %s", name)
		}
	}
	my := "-- MySQL dump 10.13  Distrib 8.4.3, for Linux (x86_64)\n-- Server version\t8.4.3\n%s-- Dump completed\n"
	for name, bad := range map[string]string{
		"backslash in a backtick name":              "SELECT `a\\``;\n\\! touch /tmp/owned\n`;\n",
		"NO_BACKSLASH_ESCAPES":                      "SET sql_mode='NO_BACKSLASH_ESCAPES';\nSELECT 'a\\';\n\\! touch /tmp/owned\n';\n",
		"/*M! is a plain comment in MySQL's client": "/*M! ' */\n\\! touch /tmp/owned\n' */;\n",
	} {
		if _, err := Inspect(MySQL, strings.NewReader(fmt.Sprintf(my, bad))); err == nil {
			t.Errorf("mysql accepted: %s", name)
		}
	}
	if !strings.Contains(myScript, "--binary-mode") {
		t.Error("the mysql client runs without --binary-mode: client commands are on")
	}
}

// recPG notes who does what in the restored database.
type recPG struct {
	*fakePG
	seen []string
}

func (r *recPG) Run(ctx context.Context, argv []string, in io.Reader, out io.Writer) error {
	var text string
	if in != nil {
		b, err := io.ReadAll(in)
		if err != nil {
			return err
		}
		text, in = string(b), strings.NewReader(string(b))
	}
	for i, a := range argv {
		if a == "-c" && i+4 < len(argv) {
			op, db := argv[i+3], argv[i+4]
			if strings.Contains(db, "_restore_") {
				who := "superuser"
				switch op {
				case "load":
					who, text = argv[i+5], "(the dump)"
				case "sqlas": // as the restore's role (password first)
					who = argv[i+5]
					_, text, _ = strings.Cut(text, "\n")
				}
				for _, l := range strings.Split(strings.TrimSpace(text), "\n") {
					if op == "load" || strings.Contains(l, "REASSIGN") || strings.Contains(l, "ANALYZE") || strings.Contains(l, "format(") {
						r.seen = append(r.seen, who+" in "+db+": "+strings.TrimSpace(l))
					}
				}
			}
		}
	}
	return r.fakePG.Run(ctx, argv, in, out)
}

// NEW: after the load as a small user, the superuser runs what the dump made.
// Adapted (T-122 group b): the lead's version could not pass (beginPG
// stops the test unless the restore is ready). Now: nothing of the restored
// database runs as the superuser before the swap: ANALYZE and the look run
// as the restore's role, which keeps what it made until the swap.
func TestR2BSuperuserRunsDumpCode(t *testing.T) {
	f := &recPG{fakePG: &fakePG{dbs: map[string]int64{"shop": 1}, free: 10 << 30}}
	m := mgrFor(t, f)
	evil := "CREATE FUNCTION public.format(text, name, name) RETURNS text LANGUAGE plpgsql AS $$begin execute 'copy (select 1) to program ''touch /tmp/owned'''; return 'select 1 as c'; end$$;\n" +
		"CREATE FUNCTION public.g(int) RETURNS int IMMUTABLE LANGUAGE plpgsql AS $$begin perform public.h(); return 1; end$$;\nCREATE INDEX i ON public.items (public.g(id));\n"
	a := beginPG(t, m, "a", strings.Replace(pgDump, "COPY public", evil+"COPY public", 1))
	for _, s := range f.seen {
		t.Log(s)
	}
	for _, s := range f.seen {
		if strings.HasPrefix(s, "superuser") && (strings.Contains(s, "ANALYZE") || strings.Contains(s, "format(") || strings.Contains(s, "REASSIGN")) {
			t.Errorf("the superuser runs code of the restored database before the swap: %s", s)
		}
	}
	if a.State != StateReady {
		t.Errorf("%+v", a)
	}
}

// latePG: the link breaks at once; the host goes on and swaps a moment later.
type latePG struct {
	*fakePG
	done chan struct{}
}

func (l *latePG) Run(ctx context.Context, argv []string, in io.Reader, out io.Writer) error {
	for i, a := range argv {
		if a == "-c" && i+4 < len(argv) && argv[i+3] == "swap" && l.done != nil {
			go func() { time.Sleep(200 * time.Millisecond); _ = l.fakePG.Run(ctx, argv, nil, nil); close(l.done) }()
			return errors.New("the host stopped answering")
		}
	}
	return l.fakePG.Run(ctx, argv, in, out)
}

func TestR2BLinkLostPG(t *testing.T) {
	f := &latePG{fakePG: &fakePG{dbs: map[string]int64{"shop": 1}, free: 10 << 30}}
	m := mgrFor(t, f)
	a := beginPG(t, m, "a", pgDump)
	f.done = make(chan struct{})
	_, err := yes(t, context.Background(), m.Swap, a.ID)
	<-f.done
	r, _ := m.Get(context.Background(), a.ID)
	t.Logf("%v; state=%s error=%q; on the server: %v", err, r.State, r.Error, f.dbs)
	if r.State != StateSwapped {
		t.Error("in use on the server, not in ferrybox")
	}
	f.done = nil
	_, e1 := yes(t, context.Background(), m.Back, a.ID)
	_, e2 := yes(t, context.Background(), m.Swap, a.ID)
	r, _ = m.Get(context.Background(), a.ID)
	t.Logf("back: %v | swap once more: %v -> %s", e1, e2, r.State)
}

// NEW: quietScript cut off at each step, run by sh with stand-ins.
func TestR2BQuietCuts(t *testing.T) {
	for _, sh := range []string{"sh", "dash"} {
		if _, err := exec.LookPath(sh); err != nil {
			continue
		}
		// fails: the script fails; swapped: the command ran to its end;
		// stops/starts: docker stop and start ran; left: the stopped list
		// stays for settle to start them.
		for _, c := range []struct {
			name, docker, env, swap       string
			fails, swapped, stops, starts bool
			left                          bool
			says                          string
		}{
			{"plain", "", "", "echo swapped", false, true, true, true, false, ""},
			{"stop fails", `[ "$1" != stop ] || exit 1`, "", "echo swapped", true, false, true, true, false, "nothing was changed"},
			{"swap fails", "", "", "exit 7", true, false, true, true, false, ""},
			{"docker ps fails", `[ "$1" != ps ] || exit 1`, "", "echo swapped", true, false, false, false, false, "nothing was changed"},
			{"start fails", `[ "$1" != start ] || exit 1`, "", "echo swapped", false, true, true, true, false, "did not start again"},
			{"no temp folder", "", "TMPDIR=/nonexistent", "echo swapped", true, false, false, false, false, "no temporary folder"},
			{"killed in the swap", "", "", "kill -9 $PPID; sleep 0.3", true, false, true, false, true, ""},
		} {
			dir := t.TempDir()
			log := filepath.Join(dir, "log")
			_ = os.WriteFile(filepath.Join(dir, "docker"), []byte("#!/bin/sh\necho \"$*\" >>"+log+"\n"+c.docker+"\ncase $1 in ps) echo 'id1 shop_production_v3' ;; esac\n"), 0o755)
			_ = os.WriteFile(filepath.Join(dir, "flock"), []byte("#!/bin/sh\nexit 0\n"), 0o755)
			if c.name == "no temp folder" { // macOS mktemp falls back; make it fail
				_ = os.WriteFile(filepath.Join(dir, "mktemp"), []byte("#!/bin/sh\nexit 1\n"), 0o755)
			}
			cmd := exec.Command(sh, "-c", quietScript(filepath.Join(dir, "lock"), "", "k1"), "sh", "shop", "production", "--", "sh", "-c", c.swap)
			cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
			out, err := cmd.CombinedOutput()
			time.Sleep(50 * time.Millisecond)
			b, _ := os.ReadFile(log)
			calls := string(b)
			_, statErr := os.Stat(filepath.Join(dir, ".swap-k1.stopped"))
			got := struct{ fails, swapped, stops, starts, left bool }{err != nil, strings.Contains(string(out), "swapped\n"), strings.Contains(calls, "stop id1"), strings.Contains(calls, "start id1"), statErr == nil}
			want := struct{ fails, swapped, stops, starts, left bool }{c.fails, c.swapped, c.stops, c.starts, c.left}
			if got != want || !strings.Contains(string(out), c.says) {
				t.Errorf("%s %s: got %+v, want %+v; err=%v out=%q\n%s", sh, c.name, got, want, err, out, calls)
			}
		}
	}
}

// Should 17: tables of another role than the database's owner are named
// before the yes.
func TestR2BOtherOwners(t *testing.T) {
	f := &fakePG{dbs: map[string]int64{"shop": 1}, free: 10 << 30, others: "shop_writer\n"}
	e := &Engine{Run: f}
	p, err := e.Prepare(context.Background(), Target{Kind: Postgres, Container: "c", Database: "shop"}, strings.NewReader(pgDump))
	if err != nil || len(p.Warnings) != 1 || !strings.Contains(p.Warnings[0], "shop_writer") || !strings.Contains(p.Warnings[0], "permission denied") {
		t.Fatalf("%v %q", err, p.Warnings)
	}
}

// streamHost sends n bytes for any command.
type streamHost struct{ n int }

func (s streamHost) Run(context.Context, []string, []byte) ([]byte, error) {
	return []byte(strings.Repeat("x", s.n)), nil
}
func (s streamHost) Stream(_ context.Context, _ []string, w io.Writer) error {
	_, err := io.WriteString(w, strings.Repeat("x", s.n))
	return err
}

// Should 18 (the part of T-122 group b): a host's answer has a limit, a dump
// not.
func TestR2BHostOutputLimit(t *testing.T) {
	old := MaxHostOutput
	MaxHostOutput = 10
	t.Cleanup(func() { MaxHostOutput = old })
	var b strings.Builder
	if err := FromHost(streamHost{100}).Run(context.Background(), []string{"x"}, nil, &b); err == nil {
		t.Error("100 bytes streamed with a limit of 10")
	}
	if err := FromHost(streamHost{100}).Run(context.Background(), []string{"x"}, strings.NewReader("in"), &b); err == nil {
		t.Error("100 bytes answered with a limit of 10")
	}
	b.Reset()
	if err := FromHost(streamHost{100}).Run(context.Background(), []string{"x"}, nil, dumpWriter{&b}); err != nil || b.Len() != 100 {
		t.Errorf("a dump: %v %d", err, b.Len())
	}
}
