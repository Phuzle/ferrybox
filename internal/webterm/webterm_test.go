//go:build !windows

package webterm

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/history/historytest"
	"github.com/Phuzle/ferrybox/internal/web"
)

const (
	password = "test password"
	remote   = "fb.example.net" // an address that is not this computer's
)

func TestMain(m *testing.M) {
	checkEvery, tick, busyAfter = 20*time.Millisecond, 20*time.Millisecond, 500*time.Millisecond
	os.Exit(m.Run())
}

type host struct {
	log     *slog.Logger
	closing chan struct{}
}

func (h host) Workspace() daemon.Workspace { return daemon.Workspace{} }
func (h host) DB() *db.DB                  { return nil }
func (h host) Logger() *slog.Logger        { return h.log }
func (h host) Closing() <-chan struct{}    { return h.closing }

type backend struct{}

func (backend) Status(context.Context) (api.Status, error) { return api.Status{}, nil }

type buffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *buffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *buffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// rig is the service behind the dashboard's real rules: Host allowlist,
// sign-in, password.
type rig struct {
	*Service
	t       *testing.T
	auth    *web.Auth
	srv     *httptest.Server
	history *historytest.Log
	log     *buffer
	closing chan struct{}
	stop    func(context.Context) error

	mu     sync.Mutex
	now    time.Time
	script string // what "ssh" does, for sh
}

func newRig(t *testing.T, script string) *rig {
	t.Helper()
	reg := db.NewRegistry()
	web.RegisterMigrations(reg)
	d, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), "meta.db"), reg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	g := &rig{t: t, auth: web.NewAuth(d.DB), history: &historytest.Log{}, log: &buffer{},
		closing: make(chan struct{}), now: time.Now(), script: script}
	if err := g.auth.SetPassword(context.Background(), password); err != nil {
		t.Fatal(err)
	}
	g.Service = &Service{
		HasHost: func(h string) (bool, error) { return h == "web" || h == "db", nil },
		SSH: func(_ daemon.Workspace, host string) (Command, error) {
			g.mu.Lock()
			defer g.mu.Unlock()
			return Command{Argv: []string{"/bin/sh", "-c", g.script, "ssh", host}, Env: append(os.Environ(), "TERM=xterm-256color")}, nil
		},
		History: g.history,
		Now: func() time.Time {
			g.mu.Lock()
			defer g.mu.Unlock()
			return g.now
		},
	}
	g.stop, err = g.Service.Start(context.Background(), host{slog.New(slog.NewTextHandler(g.log, nil)), g.closing})
	if err != nil {
		t.Fatal(err)
	}
	h := web.Handler(api.NewHTTPHandler(backend{}, g.Routes()...), g.auth, nil)
	g.srv = httptest.NewServer(api.ForHTTP(h, []string{"ferrybox.localhost", remote}))
	t.Cleanup(func() {
		g.srv.CloseClientConnections()
		g.srv.Close()
		if err := g.stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	return g
}

func (g *rig) pass(d time.Duration) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.now = g.now.Add(d)
}

// browser is one signed-in browser.
type browser struct {
	g    *rig
	c    *http.Client
	host string // the page's address, if not the server's own
	xff  string
	key  string // the page's, once unlocked
}

func (g *rig) browser() *browser {
	g.t.Helper()
	jar, _ := cookiejar.New(nil)
	b := &browser{g: g, c: &http.Client{Jar: jar}}
	b.do("POST", "/v1/auth/login", `{"password":"`+password+`"}`, 204)
	return b
}

func (b *browser) request(method, path, body string) *http.Response {
	b.g.t.Helper()
	req, _ := http.NewRequest(method, b.g.srv.URL+path, strings.NewReader(body))
	if b.host != "" {
		req.Host = b.host
	}
	if b.key != "" {
		req.Header.Set(KeyHeader, b.key)
	}
	if b.xff != "" {
		req.Header.Set("X-Forwarded-For", b.xff)
	}
	resp, err := b.c.Do(req)
	if err != nil {
		b.g.t.Fatal(err)
	}
	return resp
}

// do sends a request, wants its status and returns the body.
func (b *browser) do(method, path, body string, want int) string {
	b.g.t.Helper()
	resp := b.request(method, path, body)
	defer resp.Body.Close()
	out, _ := io.ReadAll(resp.Body)
	if resp.StatusCode != want {
		b.g.t.Fatalf("%s %s: %s %s, want %d", method, path, resp.Status, out, want)
	}
	return string(out)
}

func (b *browser) unlock() {
	b.g.t.Helper()
	var u Unlocked
	if err := json.Unmarshal([]byte(b.do("POST", "/v1/terminals/unlock", `{"password":"`+password+`"}`, 200)), &u); err != nil || len(u.Key) != 64 {
		b.g.t.Fatal(u, err)
	}
	b.key = u.Key
}

func (b *browser) open(host string) string {
	b.g.t.Helper()
	var t Terminal
	if err := json.Unmarshal([]byte(b.do("POST", "/v1/terminals", `{"host":"`+host+`","cols":80,"rows":24}`, 201)), &t); err != nil || t.ID == "" {
		b.g.t.Fatal(t, err)
	}
	return t.ID
}

func (b *browser) list() List {
	b.g.t.Helper()
	var l List
	if err := json.Unmarshal([]byte(b.do("GET", "/v1/terminals", "", 200)), &l); err != nil {
		b.g.t.Fatal(err)
	}
	return l
}

// stream is an open event stream.
type stream struct {
	t      *testing.T
	body   io.Closer
	events chan [2]string // name and data; closed at the end
	out    bytes.Buffer
	at     int64
}

func (b *browser) stream(id string, from int64) *stream {
	b.g.t.Helper()
	resp := b.request("GET", fmt.Sprintf("/v1/terminals/%s/stream?from=%d", id, from), "")
	if resp.StatusCode != 200 {
		b.g.t.Fatalf("stream: %s", resp.Status)
	}
	s := &stream{t: b.g.t, body: resp.Body, events: make(chan [2]string, 4096)}
	b.g.t.Cleanup(func() { resp.Body.Close() })
	go func() {
		defer close(s.events)
		sc := bufio.NewScanner(resp.Body)
		sc.Buffer(nil, 1<<20)
		var name, data string
		for sc.Scan() {
			switch k, v, _ := strings.Cut(sc.Text(), ": "); {
			case sc.Text() == "":
				if name != "" {
					s.events <- [2]string{name, data}
				}
				name, data = "", ""
			case k == "event":
				name = v
			case k == "data":
				data = v
			}
		}
	}()
	return s
}

// next is the next event's name, "" when the stream is over.
func (s *stream) next() (name, data string) {
	s.t.Helper()
	select {
	case e := <-s.events:
		switch e[0] {
		case "out":
			b, err := base64.StdEncoding.DecodeString(e[1])
			if err != nil {
				s.t.Fatal(err)
			}
			s.out.Write(b)
			s.at += int64(len(b))
		case "start":
			var m struct{ From int64 }
			json.Unmarshal([]byte(e[1]), &m)
			s.at = m.From
		}
		return e[0], e[1]
	case <-time.After(10 * time.Second):
		s.t.Fatalf("no event for 10 s; output so far %.300q", s.out.String())
		return "", ""
	}
}

// until reads until the output has want.
func (s *stream) until(want string) {
	s.t.Helper()
	for !strings.Contains(s.out.String(), want) {
		if name, data := s.next(); name != "out" && name != "start" {
			s.t.Fatalf("%q %s before %q; output %.300q", name, data, want, s.out.String())
		}
	}
}

// end reads up to the event want.
func (s *stream) end(want string) string {
	s.t.Helper()
	for {
		name, data := s.next()
		if name == want {
			return data
		}
		if name == "" {
			s.t.Fatalf("the stream ended without %q; output %.300q", want, s.out.String())
		}
	}
}

func eventually(t *testing.T, what string, ok func() bool) {
	t.Helper()
	for end := time.Now().Add(10 * time.Second); !ok(); time.Sleep(10 * time.Millisecond) {
		if time.Now().After(end) {
			t.Fatal("never: " + what)
		}
	}
}

// echo is an "ssh" that says its size and pid, then what it is told.
const echo = `stty -echo; echo "host $1 size $(stty size) pid $$."; while read -r l; do [ "$l" = bye ] && exit 3; [ "$l" = size ] && stty size; echo "got $l."; done`

func pidOf(t *testing.T, out string) int {
	t.Helper()
	_, rest, _ := strings.Cut(out, " pid ")
	pid, err := strconv.Atoi(rest[:strings.Index(rest, ".")])
	if err != nil {
		t.Fatal(err)
	}
	return pid
}

func alive(pid int) bool { return syscall.Kill(pid, 0) == nil }

func TestTerminal(t *testing.T) {
	t.Parallel()
	g := newRig(t, echo)
	b := g.browser()
	b.unlock()
	id := b.open("web")
	s := b.stream(id, 0)
	s.until("host web size 24 80 pid ")
	b.do("POST", "/v1/terminals/"+id+"/input", "hellö\n", 204)
	s.until("got hellö.")
	b.do("POST", "/v1/terminals/"+id+"/resize", `{"cols":132,"rows":50}`, 204)
	b.do("POST", "/v1/terminals/"+id+"/input", "size\n", 204)
	s.until("50 132")

	// A page that comes back gets what it missed, and only that.
	at := s.at
	s.body.Close()
	b.do("POST", "/v1/terminals/"+id+"/input", "again\n", 204)
	s = b.stream(id, at)
	s.until("got again.")
	if strings.Contains(s.out.String(), "50 132") {
		t.Errorf("sent twice: %q", s.out.String())
	}

	b.do("POST", "/v1/terminals/"+id+"/input", "bye\n", 204)
	if data := s.end("end"); data != `{"exit_code": 3}` {
		t.Errorf("end = %s", data)
	}
	if l := b.list().Terminals; len(l) != 1 || l[0].State != "ended" || l[0].ExitCode == nil || *l[0].ExitCode != 3 {
		t.Errorf("list = %+v", l)
	}
	if e := b.do("POST", "/v1/terminals/"+id+"/input", "x", 409); !strings.Contains(e, `"ended"`) {
		t.Error(e)
	}
	// It can be read until it is closed.
	b.stream(id, 0).until("got again.")
	b.do("DELETE", "/v1/terminals/"+id, "", 204)
	b.do("DELETE", "/v1/terminals/"+id, "", 404)
	b.do("GET", "/v1/terminals/"+id+"/stream", "", 404)

	var got []string
	eventually(t, "both timeline lines", func() bool { got = append(got, g.history.Take()...); return len(got) == 2 })
	if got[0] != "host info web: Opened a terminal" || !strings.HasPrefix(got[1], "host info web: Closed a terminal (after ") {
		t.Errorf("timeline = %q", got)
	}
	// Nothing that was typed or shown, and no password.
	for _, secret := range []string{"hell", "again", "got", password} {
		if strings.Contains(g.log.String()+fmt.Sprint(got), secret) {
			t.Errorf("%q is in the log or the timeline", secret)
		}
	}
}

func TestLocked(t *testing.T) {
	t.Parallel()
	g := newRig(t, echo)
	b := g.browser()
	open := `{"host":"web","cols":80,"rows":24}`

	// A session alone opens nothing.
	if e := b.do("POST", "/v1/terminals", open, 423); !strings.Contains(e, `"locked"`) {
		t.Error(e)
	}
	if e := b.do("POST", "/v1/terminals/unlock", `{"password":"wrong password"}`, 403); !strings.Contains(e, "password_wrong") {
		t.Error(e)
	}
	for _, bad := range []string{``, `{}x`, `{"password":1}`, `{"password":"s3cret!!","x":1}`} {
		if e := b.request("POST", "/v1/terminals/unlock", bad); e.StatusCode == 200 {
			t.Errorf("%s unlocked", bad)
		} else if out, _ := io.ReadAll(e.Body); strings.Contains(string(out), "s3cret") {
			t.Errorf("the answer quotes the password: %s", out)
		}
	}
	b.do("POST", "/v1/terminals", open, 423)

	g.pass(2 * time.Minute) // the wrong tries are forgotten
	b.unlock()
	id := b.open("web")
	s := b.stream(id, 0)
	s.until("pid ")

	// Locked by hand: nothing in, nothing out, and it still runs.
	b.do("POST", "/v1/terminals/lock", "", 204)
	s.end("locked")
	if name, _ := s.next(); name != "" {
		t.Errorf("%s after locked", name)
	}
	for _, r := range [][2]string{{"GET", "stream"}, {"POST", "input"}} {
		b.do(r[0], "/v1/terminals/"+id+"/"+r[1], "secret\n", 423)
	}
	b.do("POST", "/v1/terminals/"+id+"/resize", `{"cols":10,"rows":10}`, 423)
	b.do("POST", "/v1/terminals", open, 423)
	if l := b.list(); l.UnlockedUntil != nil || len(l.Terminals) != 1 || l.Terminals[0].State != "running" {
		t.Errorf("list = %+v", l)
	}
	b.unlock()
	s = b.stream(id, 0)
	b.do("POST", "/v1/terminals/"+id+"/input", "after\n", 204)
	s.until("got after.")
	if strings.Contains(s.out.String(), "secret") {
		t.Error("typed while locked")
	}

	// Locked by time. A key counts, a look, a resize and a terminal's own
	// answers do not.
	g.pass(UnlockIdle - time.Minute)
	b.do("POST", "/v1/terminals/"+id+"/input", "key\n", 204)
	g.pass(UnlockIdle - time.Minute)
	b.list()
	b.do("POST", "/v1/terminals/"+id+"/resize", `{"cols":80,"rows":25}`, 204)
	b.do("POST", "/v1/terminals/"+id+"/input", "\x1b[12;5R\x1b[I\x1b]11;rgb:0000/0000/0000\x1b\\", 204)
	g.pass(2 * time.Minute)
	s.end("locked")
	b.do("POST", "/v1/terminals/"+id+"/input", "x", 423)

	// And after UnlockMax however busy it is.
	b.unlock()
	for range int(UnlockMax/(10*time.Minute)) - 1 {
		g.pass(10 * time.Minute)
		b.do("POST", "/v1/terminals/"+id+"/input", "k\n", 204)
	}
	g.pass(10 * time.Minute)
	b.do("POST", "/v1/terminals/"+id+"/input", "k\n", 423)
}

// Other parts of ferrybox ask it about their own requests.
func TestUnlocked(t *testing.T) {
	g := newRig(t, "")
	h := web.Handler(api.NewHTTPHandler(backend{}, api.Route{Pattern: "GET /v1/other", Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, g.Unlocked(r))
	})}), g.auth, nil)
	srv := httptest.NewServer(api.ForHTTP(h, []string{remote}))
	defer srv.Close()
	b := g.browser()
	b.unlock()
	own := g.srv
	ask := func(want string) {
		t.Helper()
		g.srv = srv // the same session, for the other route
		defer func() { g.srv = own }()
		if got := b.do("GET", "/v1/other", "", 200); got != want {
			t.Errorf("got %s, want %s", got, want)
		}
	}
	ask("true")
	key := b.key
	for _, k := range []string{"", key[1:] + "0"} {
		b.key = k
		ask("false")
	}
	b.key = key
	b.xff = "192.0.2.1" // not from this computer
	ask("false")
	b.xff = ""
	// Asking is not using: it locks when it would have.
	g.pass(UnlockIdle - time.Second)
	ask("true")
	g.pass(2 * time.Second)
	ask("false")
	b.unlock()
	ask("true")
	b.do("POST", "/v1/terminals/lock", "", 204)
	ask("false")
	if g.Unlocked(httptest.NewRequest("GET", "/v1/other", nil)) {
		t.Error("a request on the socket is a page")
	}
}

func TestReply(t *testing.T) {
	t.Parallel()
	for in, want := range map[string]bool{
		"\x1b[12;40R": true, "\x1b[?1;2c": true, "\x1b[>0;276;0c": true, "\x1b[0n": true, "\x1b[I": true, "\x1b[O": true,
		"\x1b[?2026;2$y": true, "\x1b]10;rgb:ffff/ffff/ffff\x07": true, "\x1bP1$r0m\x1b\\": true, "\x1b[8;24;80t": true,
		"\x1b[1;1R\x1b[1;1R": true, "\x1b[?0u": true, "\x1b[97;5u": false,
		"a": false, "\r": false, "\x1b": false, "\x1b[A": false, "\x1bOP": false, "\x03": false, "\x1b[3~": false,
		"\x1b[<0;10;5M": false, "\x1b[200~x\x1b[201~": false, "\x1b[1;1Rx": false, "x\x1b[1;1R": false, "": false,
	} {
		if got := reply.MatchString(in); got != want {
			t.Errorf("reply(%q) = %v", in, got)
		}
	}
}

// Another browser, even with the password, never sees a terminal.
func TestOwnSessionOnly(t *testing.T) {
	t.Parallel()
	g := newRig(t, echo)
	a, b := g.browser(), g.browser()
	a.unlock()
	id := a.open("web")
	// a's password is not b's.
	b.do("POST", "/v1/terminals", `{"host":"web","cols":80,"rows":24}`, 423)
	b.unlock()
	if l := b.list(); len(l.Terminals) != 0 {
		t.Errorf("b sees %+v", l)
	}
	for _, r := range [][3]string{{"GET", "/stream", ""}, {"POST", "/input", "x"}, {"POST", "/resize", `{"cols":9,"rows":9}`}, {"DELETE", "", ""}} {
		b.do(r[0], "/v1/terminals/"+id+r[1], r[2], 404)
	}
	// Nor does b's lock touch a's.
	b.do("POST", "/v1/terminals/lock", "", 204)
	a.do("POST", "/v1/terminals/"+id+"/input", "x\n", 204)
	// Without a session there is nothing at all.
	nobody := &browser{g: g, c: &http.Client{}}
	for _, r := range [][2]string{{"GET", "/v1/terminals"}, {"POST", "/v1/terminals"}, {"POST", "/v1/terminals/unlock"}, {"GET", "/v1/terminals/" + id + "/stream"}, {"POST", "/v1/terminals/" + id + "/input"}} {
		nobody.do(r[0], r[1], `{"password":"`+password+`"}`, 401)
	}
}

// A copy of the session's cookie is not enough, not even while the owner's
// terminals are unlocked.
func TestCopiedCookie(t *testing.T) {
	t.Parallel()
	g := newRig(t, echo)
	owner := g.browser()
	thief := &browser{g: g, c: &http.Client{Jar: owner.c.Jar}}
	owner.unlock()
	id := owner.open("web")
	for _, key := range []string{"", "x", strings.Repeat("0", 64), strings.ToUpper(owner.key)} {
		thief.key = key
		if l := thief.list(); l.UnlockedUntil != nil {
			t.Errorf("key %q: unlocked until %v", key, l.UnlockedUntil)
		}
		thief.do("POST", "/v1/terminals", `{"host":"web","cols":80,"rows":24}`, 423)
		thief.do("GET", "/v1/terminals/"+id+"/stream", "", 423)
		thief.do("POST", "/v1/terminals/"+id+"/input", "id\n", 423)
		thief.do("POST", "/v1/terminals/"+id+"/resize", `{"cols":9,"rows":9}`, 423)
	}
	// Nor do the attempts keep the owner's unlocked.
	g.pass(UnlockIdle - time.Second)
	thief.do("POST", "/v1/terminals/"+id+"/input", "id\n", 423)
	g.pass(2 * time.Second)
	owner.do("POST", "/v1/terminals/"+id+"/input", "x\n", 423)

	// A second page of the same browser has a key of its own, sees the same
	// terminal, and either page locks both.
	owner.unlock()
	second := &browser{g: g, c: owner.c}
	second.unlock()
	if second.key == owner.key {
		t.Fatal("one key for two pages")
	}
	owner.do("POST", "/v1/terminals/"+id+"/input", "one\n", 204)
	second.stream(id, 0).until("got one.")
	second.do("POST", "/v1/terminals/lock", "", 204)
	owner.do("POST", "/v1/terminals/"+id+"/input", "x\n", 423)
	// Many pages: the one that was used least recently locks.
	owner.unlock()
	for range maxUnlocks {
		g.pass(time.Second)
		second.unlock()
	}
	owner.do("POST", "/v1/terminals/"+id+"/input", "x\n", 423)
	second.do("POST", "/v1/terminals/"+id+"/input", "x\n", 204)
	if strings.Contains(g.log.String(), second.key) {
		t.Error("a key is in the log")
	}
}

func TestOnlyFromHere(t *testing.T) {
	t.Parallel()
	g := newRig(t, echo)
	b := g.browser()
	b.unlock()
	id := b.open("web")
	try := func(host, xff string, here bool) {
		t.Helper()
		// Signing in at another address gives that address its own cookie, so
		// send this one's along.
		u, _ := http.NewRequest("GET", g.srv.URL, nil)
		c := &browser{g: g, host: host, xff: xff, key: b.key, c: &http.Client{Transport: withCookies{b.c.Jar.Cookies(u.URL)}}}
		if l := c.list(); l.Available != here || (l.Reason == "") != here || (!here && len(l.Terminals) != 0) {
			t.Errorf("%s %s: %+v", host, xff, l)
		}
		want := 403
		if here {
			want = 204
		}
		if out := c.do("POST", "/v1/terminals/"+id+"/input", "x\n", want); !here && !strings.Contains(out, "not_here") {
			t.Error(out)
		}
		if !here {
			c.do("POST", "/v1/terminals/unlock", `{"password":"`+password+`"}`, 403)
			c.do("POST", "/v1/terminals", `{"host":"web","cols":80,"rows":24}`, 403)
			c.do("GET", "/v1/terminals/"+id+"/stream", "", 403)
			c.do("DELETE", "/v1/terminals/"+id, "", 403)
		}
	}
	try("", "", true)
	try("localhost:7319", "", true)
	try("ferrybox.localhost", "", true)
	try("ferrybox.localhost", "127.0.0.1", true)
	try("ferrybox.localhost", "127.0.0.1, ::1", true)
	try("ferrybox.localhost", "192.168.1.20", false)
	try("ferrybox.localhost", "192.168.1.20, 127.0.0.1", false)
	try("ferrybox.localhost", "junk", false)
	try(remote, "", false)
	// A tunnel that asks for localhost still says who it asks for.
	try("localhost:7319", "203.0.113.9", false)
	try("127.0.0.1:7319", "203.0.113.9, 127.0.0.1", false)
	try("localhost:7319", "127.0.0.1", true)
	for _, h := range []string{"X-Real-Ip", "Forwarded"} {
		req, _ := http.NewRequest("GET", g.srv.URL+"/v1/terminals", nil)
		req.Host = "localhost"
		req.Header.Set(h, "for=203.0.113.9")
		resp, err := withCookies{b.c.Jar.Cookies(req.URL)}.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		out, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		if !strings.Contains(string(out), `"available": false`) {
			t.Errorf("%s: %s", h, out)
		}
	}

	r := httptest.NewRequest("GET", "http://localhost/", nil)
	r.RemoteAddr = "192.168.1.20:4000"
	if fromHere(r) {
		t.Error("a request from another computer that says localhost")
	}

	// The unix socket has no session.
	w := httptest.NewRecorder()
	api.NewHandler(backend{}, g.Routes()...).ServeHTTP(w, httptest.NewRequest("POST", "http://localhost/v1/terminals", strings.NewReader(`{"host":"web","cols":80,"rows":24}`)))
	if w.Code != 403 {
		t.Errorf("socket: %d %s", w.Code, w.Body)
	}
}

type withCookies struct{ cookies []*http.Cookie }

func (c withCookies) RoundTrip(r *http.Request) (*http.Response, error) {
	for _, k := range c.cookies {
		r.AddCookie(k)
	}
	return http.DefaultTransport.RoundTrip(r)
}

// A session that ends takes its terminals with it, whether or not a page
// shows them, and even while they never stop printing.
func TestEndsWithTheSession(t *testing.T) {
	t.Parallel()
	ends := map[string]func(g *rig, b *browser){
		"sign out":           func(_ *rig, b *browser) { b.do("POST", "/v1/auth/logout", "", 204) },
		"sign out others":    func(g *rig, _ *browser) { g.browser().do("DELETE", "/v1/auth/sessions", "", 200) },
		"password (command)": func(g *rig, _ *browser) { g.auth.SetPassword(context.Background(), "another password") },
		"password (dashboard)": func(_ *rig, b *browser) {
			b.do("POST", "/v1/auth/password", `{"current":"`+password+`","new":"another password"}`, 200)
		},
		"closed":     func(_ *rig, b *browser) { b.do("DELETE", "/v1/terminals/"+b.list().Terminals[0].ID, "", 204) },
		"the daemon": func(g *rig, _ *browser) { close(g.closing); g.stop(context.Background()) },
	}
	for name, end := range ends {
		for _, script := range []string{echo, `echo " pid $$."; trap '' HUP; while :; do echo xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx; done`} {
			t.Run(name, func(t *testing.T) {
				t.Parallel()
				g := newRig(t, script)
				b := g.browser()
				b.unlock()
				s := b.stream(b.open("web"), 0)
				s.until(" pid ")
				s.until(".")
				pid := pidOf(t, s.out.String())
				end(g, b)
				eventually(t, "ssh is gone", func() bool { return !alive(pid) })
				for {
					if name, _ := s.next(); name == "" {
						break
					}
				}
				eventually(t, "nothing is counted", func() bool { g.Service.mu.Lock(); defer g.Service.mu.Unlock(); return g.running == 0 })
			})
		}
	}
}

func TestAbandoned(t *testing.T) {
	t.Parallel()
	g := newRig(t, echo)
	b := g.browser()
	b.unlock()
	s := b.stream(b.open("web"), 0)
	s.until(".")
	pid := pidOf(t, s.out.String())
	g.pass(AbandonAfter - time.Minute)
	s.end("locked") // the stream itself counts as a page
	b.list()        // and so does this
	g.pass(AbandonAfter - time.Minute)
	time.Sleep(5 * checkEvery)
	if !alive(pid) {
		t.Fatal("ended too early")
	}
	g.pass(2 * time.Minute)
	eventually(t, "ssh is gone", func() bool { return !alive(pid) })
	if l := b.list(); len(l.Terminals) != 0 {
		t.Errorf("list = %+v", l)
	}
}

func TestLimits(t *testing.T) {
	t.Parallel()
	g := newRig(t, echo)
	a, b := g.browser(), g.browser()
	a.unlock()
	b.unlock()
	open := `{"host":"web","cols":80,"rows":24}`
	for i := range MaxRunning {
		[]*browser{a, b}[i%2].open("web")
	}
	// All sessions together, also when many ask at once.
	if e := a.do("POST", "/v1/terminals", open, 429); !strings.Contains(e, "too_many") {
		t.Error(e)
	}
	b.do("DELETE", "/v1/terminals/"+b.list().Terminals[0].ID, "", 204)
	eventually(t, "room for one", func() bool { return len(g.Busy()) == MaxRunning-1 })
	eventually(t, "room for one", func() bool { g.Service.mu.Lock(); defer g.Service.mu.Unlock(); return g.running == MaxRunning-1 })
	var wg sync.WaitGroup
	codes := make(chan int, 10)
	for range 10 {
		wg.Go(func() {
			resp := a.request("POST", "/v1/terminals", open)
			resp.Body.Close()
			codes <- resp.StatusCode
		})
	}
	wg.Wait()
	close(codes)
	n := map[int]int{}
	for c := range codes {
		n[c]++
	}
	if n[201] != 1 || n[429] != 9 {
		t.Errorf("10 at once: %v", n)
	}

	id := a.list().Terminals[0].ID
	a.do("POST", "/v1/terminals/"+id+"/input", strings.Repeat("x", maxInput+1), 400)
	for _, bad := range []string{`{"cols":0,"rows":1}`, `{"cols":1,"rows":1001}`, `{"cols":-1,"rows":5}`, `{}`, `x`} {
		a.do("POST", "/v1/terminals/"+id+"/resize", bad, 400)
	}
	for _, from := range []string{"-1", "x", "99999999999999999999"} {
		a.do("GET", "/v1/terminals/"+id+"/stream?from="+from, "", 400)
	}
	for _, h := range []string{"nope", "-oProxyCommand=id", "web id", ""} {
		q, _ := json.Marshal(map[string]any{"host": h, "cols": 80, "rows": 24})
		a.do("POST", "/v1/terminals", string(q), 404)
	}
	a.do("POST", "/v1/terminals", `{"host":"web","cols":80,"rows":24,"command":"id"}`, 400)
}

// Terminals that ended do not pile up.
func TestKeepsAFew(t *testing.T) {
	t.Parallel()
	g := newRig(t, `exit 0`)
	b := g.browser()
	b.unlock()
	for range maxKept + 5 {
		id := b.open("web")
		b.stream(id, 0).end("end")
	}
	if n := len(b.list().Terminals); n != maxKept {
		t.Errorf("%d kept", n)
	}
}

func TestMuchOutput(t *testing.T) {
	t.Parallel()
	g := newRig(t, `i=0; while [ $i -lt 30000 ]; do i=$((i+1)); echo "line $i ....................................................."; done; sleep 0.1; echo done.`)
	b := g.browser()
	b.unlock()
	id := b.open("web")
	s := b.stream(id, 0)
	s.end("end")
	all := s.out.String()
	for i, l := range strings.Split(strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(all), "done.")), "\r\n") {
		if !strings.HasPrefix(l, fmt.Sprintf("line %d ", i+1)) {
			t.Fatalf("line %d is %.60q", i+1, l)
		}
	}
	if int64(len(all)) != s.at || len(all) < bufferSize {
		t.Errorf("%d bytes, at %d", len(all), s.at)
	}
	// Only the end is kept, from the start of a line on.
	late := b.stream(id, 0)
	late.end("end")
	got := late.out.String()
	if late.at != s.at || len(got) > bufferSize || len(got) < bufferSize-8192 || !strings.HasSuffix(all, got) || !strings.HasPrefix(got, "line ") {
		t.Errorf("late: %d bytes at %d of %d, starts %.40q", len(got), late.at, s.at, got)
	}
}

// A connection that ssh leaves behind (ControlPersist) holds the terminal
// open: the end comes all the same.
func TestLeftBehind(t *testing.T) {
	t.Parallel()
	g := newRig(t, `(trap '' HUP; sleep 15) & echo hello; exit 0`)
	b := g.browser()
	b.unlock()
	s := b.stream(b.open("web"), 0)
	start := time.Now()
	s.end("end")
	if took := time.Since(start); took > 8*time.Second || !strings.Contains(s.out.String(), "hello") {
		t.Errorf("ended after %v with %q", took, s.out.String())
	}
}

func TestBusyInput(t *testing.T) {
	t.Parallel()
	g := newRig(t, `stty raw -echo; echo ready.; sleep 30`)
	b := g.browser()
	b.unlock()
	id := b.open("web")
	b.stream(id, 0).until("ready.")
	busy := false
	for range 20 {
		resp := b.request("POST", "/v1/terminals/"+id+"/input", strings.Repeat("x", maxInput))
		resp.Body.Close()
		if busy = resp.StatusCode == 503; busy {
			break
		}
	}
	if !busy {
		t.Error("a megabyte that nobody reads was taken")
	}
	// It can still be closed.
	b.do("DELETE", "/v1/terminals/"+id, "", 204)
	eventually(t, "it is over", func() bool { return len(g.Busy()) == 0 })
}

// What waits for a program that does not read is not typed after a lock.
func TestLockDropsWaitingInput(t *testing.T) {
	t.Parallel()
	g := newRig(t, `stty raw -echo; echo ready.; sleep 4; echo reads.; exec cat`)
	b := g.browser()
	b.unlock()
	id := b.open("web")
	s := b.stream(id, 0)
	s.until("ready.")
	waiting := make(chan int)
	var taken atomic.Int32
	go func() {
		// The first ones fill the terminal, the last one waits its turn.
		for {
			resp := b.request("POST", "/v1/terminals/"+id+"/input", strings.Repeat("x", 4096)+"LATE")
			resp.Body.Close()
			if resp.StatusCode == 503 {
				continue // waited for as long as it may: once more
			}
			if resp.StatusCode != 204 {
				waiting <- resp.StatusCode
				return
			}
			taken.Add(1)
		}
	}()
	// Until nothing more is taken: on a busy computer that can last.
	for n, since := int32(0), time.Now(); time.Since(since) < 300*time.Millisecond; time.Sleep(10 * time.Millisecond) {
		if now := taken.Load(); now != n || now == 0 {
			n, since = now, time.Now()
		}
	}
	b.do("POST", "/v1/terminals/lock", "", 204)
	if code := <-waiting; code != 423 {
		t.Errorf("the waiting one: %d", code)
	}
	owner := &browser{g: g, c: b.c}
	owner.unlock()
	s = owner.stream(id, 0)
	s.until("reads.")
	owner.do("POST", "/v1/terminals/"+id+"/input", "after.", 204)
	s.until("after.")
	// What the system had before the lock is typed; what waited here is not.
	if n := strings.Count(s.out.String(), "LATE"); n >= int(taken.Load()) {
		t.Errorf("all %d of %d pieces were typed, also the one that waited", n, taken.Load())
	}
}

// slowPage takes its time for every write.
type slowPage struct{ *httptest.ResponseRecorder }

func (p slowPage) Write(b []byte) (int, error) {
	time.Sleep(100 * time.Millisecond)
	return len(b), nil
}

// A page that reads slowly while the server never stops does not hold up the
// daemon's end.
func TestStopWithEndlessOutput(t *testing.T) {
	t.Parallel()
	g := newRig(t, `exec yes xxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxxx`)
	b := g.browser()
	b.unlock()
	req := httptest.NewRequest("GET", g.srv.URL+"/v1/terminals/"+b.open("web")+"/stream", nil)
	req.RemoteAddr = "127.0.0.1:4000"
	req.Header.Set(KeyHeader, b.key)
	for _, c := range b.c.Jar.Cookies(req.URL) {
		req.AddCookie(c)
	}
	over := make(chan struct{})
	w := slowPage{httptest.NewRecorder()}
	go func() { defer close(over); g.srv.Config.Handler.ServeHTTP(w, req) }()
	time.Sleep(time.Second)
	select {
	case <-over:
		t.Fatalf("no stream: %d", w.Code)
	default:
	}
	close(g.closing)
	select {
	case <-over:
	case <-time.After(3 * time.Second):
		t.Error("the stream goes on")
	}
}

func TestResizeWhileClosing(t *testing.T) {
	t.Parallel()
	for range 40 {
		c := Command{Argv: []string{"/bin/sh", "-c", "sleep 5"}, Env: os.Environ()}
		term, err := startTerminal("x", "web", c, winsize{80, 24}, time.Now)
		if err != nil {
			t.Fatal(err)
		}
		done := make(chan error)
		go func() {
			var err error
			for i := range 200 {
				if e := term.resize(winsize{uint16(20 + i), 24}); e != nil {
					err = e
				}
			}
			done <- err
		}()
		term.forget()
		if err := <-done; err != nil {
			t.Error(err)
		}
		<-term.over
	}
}

func TestLength(t *testing.T) {
	t.Parallel()
	for d, want := range map[time.Duration]string{40 * time.Second: "40 s", 59*time.Second + 900*time.Millisecond: "59 s", 12*time.Minute + 20*time.Second: "12 min",
		59*time.Minute + 50*time.Second: "1 h", 125 * time.Minute: "2 h 5 min"} {
		if got := length(d); got != want {
			t.Errorf("%v = %q, want %q", d, got, want)
		}
	}
}

// OpenRemote (apps part 8): the same unlock, host check and session as POST
// /v1/terminals, with the command the caller gives.
func TestOpenRemote(t *testing.T) {
	t.Parallel()
	g := newRig(t, echo)
	remoteCmd := `docker exec --interactive --tty 'shop-production-web-3' 'sh'`
	var got []string
	g.SSHRemote = func(_ daemon.Workspace, host, remote string) (Command, error) {
		g.mu.Lock()
		defer g.mu.Unlock()
		got = append(got, host+" | "+remote)
		return Command{Argv: []string{"/bin/sh", "-c", g.script, "ssh", host}, Env: append(os.Environ(), "TERM=xterm-256color")}, nil
	}
	routes := append(g.Routes(), api.Route{Pattern: "POST /v1/remote-test/{host}", Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.OpenRemote(w, r, r.PathValue("host"), remoteCmd, 0, 0)
	})})
	old := g.srv
	t.Cleanup(old.Close)
	g.srv = httptest.NewServer(api.ForHTTP(web.Handler(api.NewHTTPHandler(backend{}, routes...), g.auth, nil), []string{"ferrybox.localhost", remote}))

	b := g.browser()
	if e := b.do("POST", "/v1/remote-test/web", "", 423); !strings.Contains(e, `"locked"`) {
		t.Error(e)
	}
	b.unlock()
	b.do("POST", "/v1/remote-test/nope", "", 404)
	var term Terminal
	if err := json.Unmarshal([]byte(b.do("POST", "/v1/remote-test/web", "", 201)), &term); err != nil || term.ID == "" {
		t.Fatal(term, err)
	}
	b.stream(term.ID, 0).until("host web size 24 80 pid ")
	g.mu.Lock()
	if len(got) != 1 || got[0] != "web | "+remoteCmd {
		t.Errorf("ssh got %q", got)
	}
	g.mu.Unlock()
	if l := b.list().Terminals; len(l) != 1 || l[0].ID != term.ID {
		t.Errorf("list = %+v", l)
	}

	// Not offered without SSHRemote.
	g.mu.Lock()
	g.SSHRemote = nil
	g.mu.Unlock()
	b.do("POST", "/v1/remote-test/web", "", 501)
}
