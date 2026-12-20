package sshm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/web/webtest"
)

// forwardsHTTP is a daemon running the forwards service, with a client
// signed in to its dashboard and one over the socket.
type forwardsHTTP struct {
	t      *testing.T
	svc    *Forwards
	base   string
	web    *http.Client
	sock   *api.Client
	nowNS  atomic.Int64
	nextPt int
}

func newForwardsHTTP(t *testing.T, configure ...func(*Forwards)) *forwardsHTTP {
	t.Helper()
	// Nothing here switches a forward on, but if something did, the fake
	// ssh would only wait.
	t.Setenv("FB_FAKE_SSH", "1")
	t.Setenv("FB_FAKE_SSH_MODE", "silent")
	fh := &forwardsHTTP{t: t, nextPt: 40000}
	fh.nowNS.Store(time.Date(2026, 12, 19, 10, 0, 0, 0, time.UTC).UnixNano())
	fh.svc = &Forwards{SSH: os.Args[0], AWS: func() string { return "/nonexistent/aws" },
		Now: func() time.Time { return time.Unix(0, fh.nowNS.Load()) }}
	for _, c := range configure {
		c(fh.svc)
	}
	dir, err := os.MkdirTemp("", "fb")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	ws := daemon.Workspace{Dir: dir}
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: ws, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{fh.svc}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Shutdown(context.Background()) })
	fh.base = "http://" + d.HTTPAddr()
	fh.sock = api.NewSocketClient(ws.SocketPath())
	// Before signing in: every forwards route needs the session.
	anon := &http.Client{Transport: &http.Transport{}}
	t.Cleanup(anon.CloseIdleConnections)
	for _, rt := range []struct{ method, path string }{
		{"GET", "/v1/forwards"}, {"POST", "/v1/forwards"}, {"DELETE", "/v1/forwards/1"},
		{"POST", "/v1/forwards/1/on"}, {"POST", "/v1/forwards/1/off"}, {"POST", "/v1/forwards/1/profile"},
	} {
		if code, body := fh.do(anon, rt.method, rt.path, nil); code != http.StatusUnauthorized {
			t.Errorf("%s %s without a session: %d %s", rt.method, rt.path, code, body)
		}
	}
	fh.web = webtest.SignIn(t, d.DB().DB, d.HTTPAddr())
	return fh
}

func (fh *forwardsHTTP) do(c *http.Client, method, path string, body any) (int, []byte) {
	fh.t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, fh.base+path, rd)
	if err != nil {
		fh.t.Fatal(err)
	}
	resp, err := c.Do(req)
	if err != nil {
		fh.t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, b
}

// want sends a dashboard request and checks its status.
func (fh *forwardsHTTP) want(code int, method, path string, body any) []byte {
	fh.t.Helper()
	got, b := fh.do(fh.web, method, path, body)
	if got != code {
		fh.t.Errorf("%s %s: %d %s, want %d", method, path, got, b, code)
	}
	return b
}

func (fh *forwardsHTTP) port() int { fh.nextPt++; return fh.nextPt }

// add saves a switched-off forward from the dashboard and returns its id.
func (fh *forwardsHTTP) add(req AddForwardRequest) int64 {
	fh.t.Helper()
	req.Off = true
	var resp AddForwardResponse
	json.Unmarshal(fh.want(http.StatusCreated, "POST", "/v1/forwards", req), &resp)
	return resp.Forward.ID
}

func (fh *forwardsHTTP) has(id int64) bool {
	fh.t.Helper()
	var list ForwardsResponse
	json.Unmarshal(fh.want(http.StatusOK, "GET", "/v1/forwards", nil), &list)
	for _, f := range list.Forwards {
		if f.ID == id {
			return true
		}
	}
	return false
}

func (fh *forwardsHTTP) askRemove(id int64) RemoveForwardConfirm {
	fh.t.Helper()
	var c RemoveForwardConfirm
	json.Unmarshal(fh.want(http.StatusConflict, "DELETE", fmt.Sprintf("/v1/forwards/%d", id), nil), &c)
	if c.Confirm == "" || c.Forward.ID != id {
		fh.t.Fatalf("409 of DELETE %d: %+v", id, c)
	}
	return c
}

// The dashboard lists, adds and switches forwards behind its session, and
// only ones that listen on loopback.
func TestForwardsOverHTTP(t *testing.T) {
	fh := newForwardsHTTP(t)
	var list ForwardsResponse
	if err := json.Unmarshal(fh.want(http.StatusOK, "GET", "/v1/forwards", nil), &list); err != nil || len(list.Forwards) != 0 {
		t.Errorf("list: %+v %v", list, err)
	}

	// Loopback: no bind address, 127.0.0.1, localhost, ::1; an SSM tunnel.
	var ids []int64
	for _, spec := range []string{"%d:localhost:80", "127.0.0.1:%d:db:5432", "localhost:%d:db:5432", "[::1]:%d:db:5432"} {
		ids = append(ids, fh.add(AddForwardRequest{Host: "web", Kind: "L", Spec: fmt.Sprintf(spec, fh.port())}))
	}
	fh.add(AddForwardRequest{Host: "web", Kind: "D", Spec: fmt.Sprint(fh.port())})
	tunnel := fh.add(AddForwardRequest{Via: ViaSSM, Host: "dev", Instance: "i-0123456789abcdef0", Spec: fmt.Sprintf("%d:orders.abc.eu-west-1.rds.amazonaws.com:5432", fh.port()), Region: "eu-west-1"})
	// The dashboard can run a tunnel as another profile.
	var moved ForwardStatus
	json.Unmarshal(fh.want(http.StatusOK, "POST", fmt.Sprintf("/v1/forwards/%d/profile", tunnel), SetProfileRequest{Profile: "dev-admin"}), &moved)
	if moved.Host != "dev-admin" || moved.Enabled {
		t.Errorf("after the profile change: %+v", moved)
	}
	fh.want(http.StatusBadRequest, "POST", fmt.Sprintf("/v1/forwards/%d/profile", ids[0]), SetProfileRequest{Profile: "dev"})

	// Anything else is refused, public or not, and nothing is saved.
	for _, req := range []AddForwardRequest{
		{Host: "web", Kind: "L", Spec: fmt.Sprintf("0.0.0.0:%d:localhost:80", fh.port())},
		{Host: "web", Kind: "L", Spec: fmt.Sprintf("0.0.0.0:%d:localhost:80", fh.port()), Public: true},
		{Host: "web", Kind: "L", Spec: fmt.Sprintf("*:%d:localhost:80", fh.port()), Public: true},
		{Host: "web", Kind: "L", Spec: fmt.Sprintf("192.168.1.5:%d:localhost:80", fh.port()), Public: true},
		{Host: "web", Kind: "L", Spec: fmt.Sprintf("127.0.0.2:%d:localhost:80", fh.port())},
		{Host: "web", Kind: "D", Spec: fmt.Sprintf("[::]:%d", fh.port()), Public: true},
		{Host: "web", Kind: "R", Spec: fmt.Sprintf("%d:localhost:80", fh.port())},
		{Host: "web", Kind: "R", Spec: fmt.Sprintf("127.0.0.1:%d:localhost:80", fh.port())},
		// Ports and the instance id are checked as ever.
		{Host: "web", Kind: "L", Spec: "70000:localhost:80"},
		{Host: "web", Kind: "L", Spec: "0:localhost:80"},
		{Via: ViaSSM, Host: "dev", Instance: "i-nothex", Spec: fmt.Sprintf("%d:db:5432", fh.port())},
		{Via: ViaSSM, Host: "dev", Instance: "i-0123456789abcdef0; rm", Spec: fmt.Sprintf("%d:db:5432", fh.port())},
		{Via: ViaSSM, Host: "-dev", Instance: "i-0123456789abcdef0", Spec: fmt.Sprintf("%d:db:5432", fh.port())},
	} {
		req.Off = true
		if code, body := fh.do(fh.web, "POST", "/v1/forwards", req); code != http.StatusBadRequest {
			t.Errorf("POST %+v: %d %s, want 400", req, code, body)
		}
	}
	json.Unmarshal(fh.want(http.StatusOK, "GET", "/v1/forwards", nil), &list)
	if len(list.Forwards) != 6 {
		t.Errorf("%d forwards saved, want 6", len(list.Forwards))
	}

	// The CLI still adds a public one; the dashboard may switch it off but
	// not on.
	var pub AddForwardResponse
	if err := fh.sock.Do(context.Background(), "POST", "/v1/forwards", AddForwardRequest{Host: "web", Kind: "D", Spec: fmt.Sprintf("0.0.0.0:%d", fh.port()), Public: true, Off: true}, &pub); err != nil {
		t.Fatal(err)
	}
	if code, body := fh.do(fh.web, "POST", fmt.Sprintf("/v1/forwards/%d/on", pub.Forward.ID), nil); code != http.StatusForbidden || !strings.Contains(string(body), "loopback") {
		t.Errorf("dashboard switching a public forward on: %d %s", code, body)
	}
	fh.want(http.StatusOK, "POST", fmt.Sprintf("/v1/forwards/%d/off", pub.Forward.ID), nil)
	fh.want(http.StatusNotFound, "POST", "/v1/forwards/999/on", nil)

	// On and off for a loopback one (the fake ssh only waits).
	var st ForwardStatus
	json.Unmarshal(fh.want(http.StatusOK, "POST", fmt.Sprintf("/v1/forwards/%d/on", ids[1]), nil), &st)
	if !st.Enabled {
		t.Errorf("after on: %+v", st)
	}
	json.Unmarshal(fh.want(http.StatusOK, "POST", fmt.Sprintf("/v1/forwards/%d/off", ids[1]), nil), &st)
	if st.Enabled || st.State != StateOff {
		t.Errorf("after off: %+v", st)
	}

	// Its log and history are on HTTP too: it started and was switched
	// off from the dashboard.
	var hr HistoryResponse
	eventually(t, "the stopped entry", func() bool {
		json.Unmarshal(fh.want(http.StatusOK, "GET", fmt.Sprintf("/v1/forwards/%d/history", ids[1]), nil), &hr)
		return len(hr.Entries) > 0 && hr.Entries[0].Event == HistStopped
	})
	if hr.Entries[0].Reason != "switched off from the dashboard" {
		t.Errorf("history over HTTP: %+v", hr.Entries)
	}
	var lr LogResponse
	eventually(t, "the stopped line", func() bool {
		json.Unmarshal(fh.want(http.StatusOK, "GET", fmt.Sprintf("/v1/forwards/%d/log", ids[1]), nil), &lr)
		return len(lr.Lines) > 0 && strings.HasPrefix(lr.Lines[len(lr.Lines)-1].Text, "Stopped: switched off from the dashboard")
	})
	var moved2 HistoryResponse
	json.Unmarshal(fh.want(http.StatusOK, "GET", fmt.Sprintf("/v1/forwards/%d/history", tunnel), nil), &moved2)
	if len(moved2.Entries) != 1 || moved2.Entries[0].Event != HistProfileChanged || moved2.Entries[0].Reason != "from dev to dev-admin, from the dashboard" {
		t.Errorf("a switched-off tunnel's profile change: %+v", moved2.Entries)
	}
	fh.want(http.StatusNotFound, "GET", "/v1/forwards/999/log", nil)
}

// A dashboard DELETE needs a token bound to that forward: one use, wrong
// target or not, ConfirmFor long, at most maxConfirms kept. The socket
// deletes at once.
func TestForwardsRemoveConfirm(t *testing.T) {
	fh := newForwardsHTTP(t)
	a := fh.add(AddForwardRequest{Host: "web", Kind: "L", Spec: fmt.Sprintf("%d:localhost:80", fh.port())})
	b := fh.add(AddForwardRequest{Host: "web", Kind: "L", Spec: fmt.Sprintf("%d:localhost:81", fh.port())})

	askA := fh.askRemove(a)
	if !strings.Contains(askA.Error, "?confirm=") || askA.Forward.Host != "web" || !askA.Expires.Equal(fh.svc.now().Add(ConfirmFor)) {
		t.Errorf("409 body: %+v", askA)
	}
	if !fh.has(a) {
		t.Fatal("asking removed it")
	}
	// Spent on the wrong forward: b stays, and the token is gone.
	fh.want(http.StatusConflict, "DELETE", fmt.Sprintf("/v1/forwards/%d?confirm=%s", b, askA.Confirm), nil)
	fh.want(http.StatusConflict, "DELETE", fmt.Sprintf("/v1/forwards/%d?confirm=%s", a, askA.Confirm), nil)
	fh.want(http.StatusConflict, "DELETE", fmt.Sprintf("/v1/forwards/%d?confirm=made-up", a), nil)
	if !fh.has(a) || !fh.has(b) {
		t.Fatal("a wrong token removed a forward")
	}

	// Expired.
	askA = fh.askRemove(a)
	fh.nowNS.Add(int64(ConfirmFor))
	fh.want(http.StatusConflict, "DELETE", fmt.Sprintf("/v1/forwards/%d?confirm=%s", a, askA.Confirm), nil)

	// Capped: past maxConfirms the oldest goes, the newest still works.
	askA = fh.askRemove(a)
	var last RemoveForwardConfirm
	for range maxConfirms {
		fh.nowNS.Add(int64(time.Second))
		last = fh.askRemove(b)
	}
	if n := fh.svc.confirms.len(); n != maxConfirms {
		t.Errorf("%d tokens kept, want %d", n, maxConfirms)
	}
	fh.want(http.StatusConflict, "DELETE", fmt.Sprintf("/v1/forwards/%d?confirm=%s", a, askA.Confirm), nil)
	fh.want(http.StatusOK, "DELETE", fmt.Sprintf("/v1/forwards/%d?confirm=%s", b, last.Confirm), nil)
	if !fh.has(a) || fh.has(b) {
		t.Error("after the cap: want a kept and b removed")
	}

	// The token is for the forward as it was: one saved after it was
	// deleted (even with its id) needs its own.
	askA = fh.askRemove(a)
	if err := fh.sock.Do(context.Background(), "DELETE", fmt.Sprintf("/v1/forwards/%d", a), nil, nil); err != nil {
		t.Fatalf("socket DELETE: %v", err)
	}
	var again AddForwardResponse
	if err := fh.sock.Do(context.Background(), "POST", "/v1/forwards", AddForwardRequest{Host: "db", Kind: "L", Spec: fmt.Sprintf("%d:localhost:5432", fh.port()), Off: true}, &again); err != nil {
		t.Fatal(err)
	}
	c := again.Forward.ID
	fh.want(http.StatusConflict, "DELETE", fmt.Sprintf("/v1/forwards/%d?confirm=%s", c, askA.Confirm), nil)
	if !fh.has(c) {
		t.Error("a token for a deleted forward removed a new one")
	}
	fh.want(http.StatusNotFound, "DELETE", "/v1/forwards/999", nil)
	fh.want(http.StatusOK, "DELETE", fmt.Sprintf("/v1/forwards/%d?confirm=%s", c, fh.askRemove(c).Confirm), nil)
	if fh.has(c) {
		t.Error("confirmed DELETE left it")
	}
}
