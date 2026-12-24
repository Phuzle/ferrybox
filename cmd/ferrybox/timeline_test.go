package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/selfupdate"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

func TestTimelineCLI(t *testing.T) {
	h := &history.Service{}
	ws := shortTempDir(t)
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{h}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	cli := func(args ...string) (int, string, string) {
		return runCLI(append([]string{"timeline", "-workspace", ws}, args...)...)
	}
	if code, out, errOut := cli(); code != exitOK || out != "Nothing yet.\n" {
		t.Fatalf("empty: %d %q %q", code, out, errOut)
	}
	for _, path := range []string{"/v1/timeline", "/v1/history/hosts", "/v1/history/tunnels", "/v1/history/storage"} {
		resp, err := http.Get("http://" + d.HTTPAddr() + path)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnauthorized {
			t.Errorf("%s without a session: %d", path, resp.StatusCode)
		}
	}
	for range 2 {
		h.Record(history.Event{Kind: history.Host, Object: "web", Result: history.Failed, Text: "Host went down", Detail: "timed out"})
	}
	h.Record(history.Event{Kind: history.Key, Object: "deploy", Result: history.OK, Text: "Key installed on web"})
	deadline := time.Now().Add(10 * time.Second)
	var out string
	for !strings.Contains(out, "Key installed") {
		if time.Now().After(deadline) {
			t.Fatalf("no lines: %q", out)
		}
		time.Sleep(20 * time.Millisecond)
		_, out, _ = cli()
	}
	if !strings.Contains(out, "web: Host went down (timed out), 2 times since ") {
		t.Errorf("%s", out)
	}
	if _, out, _ := cli("-problems", "-kind", "host,key"); strings.Contains(out, "deploy") || !strings.Contains(out, "web") {
		t.Errorf("problems: %s", out)
	}
	if _, out, _ := cli("-object", "deploy", "-json"); !strings.Contains(out, `"object": "deploy"`) || strings.Contains(out, "went down") {
		t.Errorf("json: %s", out)
	}
	if code, _, errOut := cli("-kind", "nope"); code != exitError || !strings.Contains(errOut, "backup, restore") {
		t.Errorf("bad kind: %d %q", code, errOut)
	}
}

// The history starts after the notifications it uses and before the parts
// that hand it something.
func TestHistoryIsWired(t *testing.T) {
	hosts, tunnels, updates := &sshm.HealthChecker{}, &sshm.Forwards{}, &selfupdate.Updater{}
	got := withNotifications(withHistory([]daemon.Service{hosts, tunnels, updates}))
	h, ok := got[1].(*history.Service)
	if _, first := got[0].(*notify.Service); !first || !ok || len(got) != 5 {
		t.Fatalf("order: %T %T of %d", got[0], got[1], len(got))
	}
	if hosts.History != h || tunnels.History != h || updates.History != h || h.Changes == nil || h.Floor == 0 {
		t.Error("the history is not handed to every part")
	}
}
