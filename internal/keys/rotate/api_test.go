package rotate

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys"
)

// These need no server: the hosts' ports refuse connections.
func offlineEnv(t *testing.T) *env {
	t.Helper()
	e := newEnv(t)
	file, err := keys.IdentityFile(e.home, e.old)
	if err != nil {
		t.Fatal(err)
	}
	e.config("Host web\n  HostName 127.0.0.1\n  Port 1\n  User root\n  IdentityFile " + file + "\n" +
		"Host hub\n  HostName github.com\n  User git\n  IdentityFile " + file + "\n  ProxyCommand false\n" +
		"Host other\n  HostName 127.0.0.1\n  Port 2\n")
	return e
}

func previewOver(t *testing.T, call func(string, string, any, any) int, body any) Preview {
	t.Helper()
	var p Preview
	if code := call("POST", "/v1/keys/laptop/rotation/preview", body, &p); code != 202 {
		t.Fatalf("preview: %d", code)
	}
	for range 500 {
		if p.State != "running" {
			return p
		}
		time.Sleep(20 * time.Millisecond)
		call("GET", "/v1/key-rotation-previews/"+p.ID, nil, &p)
	}
	t.Fatal("the preview does not end")
	return p
}

func TestAPI(t *testing.T) {
	e := offlineEnv(t)
	call := e.httpAPI()
	p := previewOver(t, call, Request{})
	if len(p.Servers) != 2 || p.Confirm == "" {
		t.Fatalf("preview %+v", p)
	}
	groups := map[string]string{}
	for _, s := range p.Servers {
		groups[s.Dest] = s.Group
	}
	if groups["web"] != GroupOffline || groups["hub"] != GroupElsewhere {
		t.Errorf("groups %v", groups)
	}
	n, _ := e.m.List()
	start := func(preview, token string, out any) int {
		return call("POST", "/v1/keys/laptop/rotation", map[string]string{"preview": preview, "confirm": token}, out)
	}
	for what, code := range map[string]int{
		"no token": start(p.ID, "", nil), "made up": start(p.ID, "x", nil), "no preview": start("x", p.Confirm, nil),
	} {
		if code != 409 {
			t.Errorf("start with %s: %d", what, code)
		}
	}
	// A token is for its own preview only.
	q := previewOver(t, call, Request{})
	if code := start(p.ID, q.Confirm, nil); code != 409 {
		t.Errorf("another preview's token: %d", code)
	}
	// The configuration changed after the preview.
	q = previewOver(t, call, Request{})
	file, _ := keys.IdentityFile(e.home, e.old)
	e.config("Host web\n  HostName 127.0.0.1\n  Port 3\n  User root\n  IdentityFile " + file + "\n")
	if code := start(q.ID, q.Confirm, nil); code != 409 {
		t.Errorf("a changed plan: %d", code)
	}
	if after, _ := e.m.List(); len(after) != len(n) {
		t.Error("a refused start made a key")
	}

	q = previewOver(t, call, Request{})
	var rot Rotation
	if code := start(q.ID, q.Confirm, &rot); code != 202 {
		t.Fatalf("start: %d", code)
	}
	if code := start(q.ID, q.Confirm, nil); code != 409 {
		t.Errorf("the token worked twice: %d", code)
	}
	rot = e.wait(rot.ID)
	e.want(rot, Active, "web=offline")

	// While it is active neither key can go or be rotated again.
	for _, ref := range []string{rot.Old, rot.New} {
		if err := e.m.Remove(e.key(ref)); !errors.Is(err, keys.ErrRotating) {
			t.Errorf("remove %s: %v", ref, err)
		}
		if _, err := e.m.Signer(e.key(ref)); err != nil {
			t.Errorf("a refused removal lost the secret: %v", err)
		}
		if code := call("POST", "/v1/keys/"+ref+"/rotation/preview", Request{}, nil); code != 409 {
			t.Errorf("rotate %s again: %d", ref, code)
		}
	}
	// A daemon start does not go on by itself, and what waits is no activity.
	e.restart()
	call = e.httpAPI()
	time.Sleep(50 * time.Millisecond)
	if got, _ := e.s.Get(rot.ID); got.Running || got.Servers[0].Attempts != 1 || len(e.s.Activity()) != 0 {
		t.Errorf("after a restart: %+v, activity %v", got, e.s.Activity())
	}
	var list struct{ Rotations []Rotation }
	if code := call("GET", "/v1/key-rotations", nil, &list); code != 200 || len(list.Rotations) != 1 {
		t.Errorf("list: %d %+v", code, list)
	}
	if code := call("POST", "/v1/key-rotations/"+rot.ID+"/cancel", nil, &rot); code != 202 || rot.State != Cancelled {
		t.Errorf("cancel: %d %s", code, rot.State)
	}
	if code := call("POST", "/v1/key-rotations/"+rot.ID+"/resume", nil, nil); code != 409 {
		t.Errorf("resume a cancelled one: %d", code)
	}
	if err := e.m.Remove(e.key(rot.New)); err != nil {
		t.Errorf("remove after cancelling: %v", err)
	}
	for _, path := range []string{"/v1/key-rotations/x", "/v1/key-rotation-previews/x"} {
		if code := call("GET", path, nil, nil); code != 404 {
			t.Errorf("%s: %d", path, code)
		}
	}
}

func TestRefusedRequests(t *testing.T) {
	e := offlineEnv(t)
	g, _ := keys.Generate(nil, keys.Ed25519, 0, "", nil)
	if _, err := e.m.ImportData(t.Context(), keys.ImportDataRequest{Data: []byte(keys.AuthorizedLine(g.Pub, "")), Name: "pubonly"}); err != nil {
		t.Fatal(err)
	}
	call := e.httpAPI()
	for _, c := range []struct {
		body any
		code int
	}{
		{Request{New: "laptop"}, 400},
		{Request{New: "pubonly"}, 400},
		{Request{New: "nope"}, 404},
		{Request{Type: keys.Ed25519SK}, 400},
		{Request{Type: "dsa"}, 400},
		{Request{On: []string{"-oProxyCommand=x"}}, 400},
		{Request{On: []string{"a b"}}, 400},
		{map[string]string{"nope": "x"}, 400},
	} {
		if code := call("POST", "/v1/keys/laptop/rotation/preview", c.body, nil); code != c.code {
			t.Errorf("%+v: %d, want %d", c.body, code, c.code)
		}
	}
}

// Hosts that were only looked at and not reached are named, not hidden.
func TestScanSaysWhatItCouldNotSee(t *testing.T) {
	e := offlineEnv(t)
	p := e.preview(Request{Scan: true, On: []string{"root@127.0.0.1"}})
	if !strings.Contains(strings.Join(p.Warnings, "\n"), "could not look on other") {
		t.Errorf("warnings %q", p.Warnings)
	}
	var dests []string
	for _, s := range p.Servers {
		dests = append(dests, s.Dest)
	}
	if strings.Join(dests, " ") != "web hub root@127.0.0.1" {
		t.Errorf("servers %v", dests)
	}
}

func TestNextName(t *testing.T) {
	e := newEnv(t)
	for _, c := range [][2]string{{"laptop", "laptop-2"}, {"laptop-2", "laptop-3"}, {"web-01", "web-01-2"}, {"a-9999", "a-9999-2"}} {
		if got := e.s.nextName(c[0]); got != c[1] {
			t.Errorf("after %s: %s, want %s", c[0], got, c[1])
		}
	}
}
