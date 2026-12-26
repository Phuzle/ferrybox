package main

import (
	"bytes"
	"context"
	"io"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/alerts"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/docker"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/send"
	"github.com/Phuzle/ferrybox/internal/send/sendtest"
	"github.com/Phuzle/ferrybox/internal/sshm"
	"github.com/Phuzle/ferrybox/internal/sync/pull"
)

// TestAlertsCLI runs the command against a daemon with the real alerts, a
// secret store in memory, and a Relay on this computer.
func TestAlertsCLI(t *testing.T) {
	relay := sendtest.NewRelay("acme")
	defer relay.Close()
	relay.AddTopic("ferrybox", sendtest.NewPhone("Pixel"))
	secrets := store.NewMemory()
	al := &alerts.Service{Relay: relay.URL, OpenSecrets: func(string) (store.Store, error) { return secrets, nil }}
	n := &notify.Service{Alerter: notify.AlertFunc(func(context.Context, string, string) error { return nil })}
	al.Notify, n.Hook = n, al.Hook
	al.Send = func(ctx context.Context, c send.Channel, m send.Message) error {
		if c.Kind != send.Relay || c.URL != relay.URL {
			t.Errorf("this would leave this computer: %s", c.Kind)
			return send.ErrNever
		}
		return send.Send(ctx, c, m)
	}
	ws := shortTempDir(t)
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{n, al}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	oldIn, oldTTY, oldPause := keysStdin, stdinIsTTY, connectPause
	t.Cleanup(func() { keysStdin, stdinIsTTY, connectPause = oldIn, oldTTY, oldPause })
	stdinIsTTY, connectPause = func() bool { return false }, 20*time.Millisecond
	t.Setenv(daemon.WorkspaceEnv, ws)

	run := func(stdin, args string, code int, want ...string) string {
		t.Helper()
		keysStdin = strings.NewReader(stdin)
		var out, errOut bytes.Buffer
		if got := runAlerts(strings.Fields(args), &out, &errOut); got != code {
			t.Fatalf("alerts %s: %d\n%s%s", args, got, out.String(), errOut.String())
		}
		all := out.String() + errOut.String()
		for _, w := range want {
			if !strings.Contains(all, w) {
				t.Errorf("alerts %s: no %q in\n%s", args, w, all)
			}
		}
		return all
	}
	run("", "", exitOK, "Nothing is wrong, as far as ferrybox knows.")
	run("", "rules", exitOK, "disk       yes  a disk is 85% full for 10m", "a host does not answer for 5m", "(also in quiet hours)")
	run("", "rules off cpu", exitOK, "Rule cpu is off")
	run("", "rules set disk -value 95 -hosts web,db", exitOK, "95% full for 10m, for web,db")
	run("", "rules set disk", exitUsage, "What is left out stays.")
	run("", "rules set disk -urgent maybe", exitUsage, "yes or no")
	run("", "rules set disk -channels slack-nope", exitError, `There is no channel "slack-nope".`)
	run("", "rules on nope", exitError, `no rule "nope"`)
	added := run("", "rules add down -minutes 30 -hosts web", exitOK, "tells when a host does not answer for 30m")
	id := regexp.MustCompile(`Rule (\S+):`).FindStringSubmatch(added)[1]
	run("", "rules rm "+id, exitOK, "is removed")

	// A secret is read, and never shown.
	const secret = "https://hooks.slack.com/services/T0/B0/very-secret"
	out := run(secret+"\n", "channels add slack -name Ops", exitOK, "Ops is added as slack-", "All rules use it.")
	slack := regexp.MustCompile(`slack-\w+`).FindString(out)
	out += run("https://example.com/hook\nsigned-with-this-one\n", "channels add webhook", exitOK, "is added as webhook-", "No rule uses it yet.")
	run("", "channels add ntfy", exitError, "nothing on standard input")
	run("x\n", "channels add email -to a@example.com", exitUsage, "-server, -from and -to")
	run("x\n", "channels add pigeon", exitUsage, "no kind of channel")
	run("http://hooks.slack.com/x\n", "channels add slack", exitError)
	out += run("", "channels", exitOK, slack, "Ops", "A webhook at hooks.slack.com", "never", "desktop")
	out += run("", "channels -json", exitUsage)
	out += run("", "channels ls -json", exitOK, `"channels"`)
	out += run("", "rules ls -json", exitOK, `"rules"`)
	for _, s := range []string{"very-secret", "signed-with-this"} {
		if strings.Contains(out, s) {
			t.Errorf("%s is shown", s)
		}
	}
	// Whoever puts it on the command line hears that this is not the way.
	run("", "channels add slack "+secret, exitUsage, "standard input")
	run("", "channels rm "+slack, exitOK, "is removed")

	// Relay: approved in the browser, meanwhile the command waits.
	go func() {
		for relay.Suggested() == nil {
			time.Sleep(5 * time.Millisecond)
		}
		relay.Approve(sendtest.Key{Name: "ferrybox", Topics: []string{"*"}, CreateTopics: true, CreateKeys: true})
	}()
	out = run("", "channels add relay", exitOK, "BCDF-GHJK", "Relay is connected.")
	for _, k := range relay.Keys() {
		if strings.Contains(out, k.Token) {
			t.Error("Relay's key is shown")
		}
	}
	id = regexp.MustCompile(`relay-\w+`).FindString(run("", "channels", exitOK, "Pixel"))
	run("", "test "+id, exitOK, "this computer  sent")
	if got, bad := relay.Got(); len(got) != 1 || len(bad) != 0 || got[0].Title != "This is a test" {
		t.Errorf("%+v %q", got, bad)
	}
	run("", "test nope", exitError, "alerts test: ")

	run("", "settings", exitOK, "Quiet hours: off", "goes silent: yes", "check each other: no")
	run("", "settings -quiet 23:00-06:00 -peers yes", exitOK, "23:00 to 06:00", "check each other: yes")
	run("", "settings -quiet off", exitOK, "Quiet hours: off", "check each other: yes")
	run("", "settings -quiet night", exitUsage, "-quiet takes hours")
	run("", "settings -silent x", exitUsage, "-silent takes yes or no")

	// An alert, from what the rest of ferrybox tells.
	if err := n.Post(t.Context(), notify.Event{Kind: notify.SyncBackupFailed, Severity: notify.Error, Title: "Backup of shop/db failed", Body: "No route.", Key: "sync:shop/db"}); err != nil {
		t.Fatal(err)
	}
	id = regexp.MustCompile(`backup:\S+`).FindString(run("", "list", exitOK, "Backup of shop/db failed", "What to do: ferrybox alerts show backup:"))
	run("", "show "+id, exitOK, "No route.", "Since ", "Told", "What to do")
	run("", "snooze "+id+" 2h", exitOK, "snoozed until")
	run("", "snooze "+id+" soon", exitUsage, "is not a time like")
	run("", "snooze "+id+" always", exitOK, "never told")
	run("", "", exitOK, "never told")
	run("", "wake "+id, exitOK, "no longer snoozed")
	run("", "show probe:x:1", exitError, "not here any more")
	if err := n.Post(t.Context(), notify.Event{Kind: notify.SyncBackupRecovered, Title: "Backup of shop/db works again", Key: "sync:shop/db"}); err != nil {
		t.Fatal(err)
	}
	run("", "", exitOK, "Nothing is wrong", "Over:")
	run("", "-n 0", exitUsage)
	run("", "nope", exitUsage, `unknown command "nope"`)

	// The names for completion come from the database.
	for kind, want := range map[string]string{"rules": "disk\tdisk", "channels": "desktop\t"} {
		var b bytes.Buffer
		if runComplete([]string{kind}, &b, io.Discard) != exitOK || !strings.Contains(b.String(), want) {
			t.Errorf("%s: %q", kind, b.String())
		}
	}
}

// TestAlertsAreWired has the daemon's parts tell the alerts what they hear.
func TestAlertsAreWired(t *testing.T) {
	health, places, pulls := testParts()
	a := newAlerts(health, places, pulls)
	if health.Heard == nil || places.OnQuiet == nil || a.HasJob == nil || a.Docker == nil {
		t.Error("a part does not tell the alerts")
	}
	health.Heard(time.Now(), []history.HostCheck{{Host: "x"}}) // before the start: nothing
	got := withNotifications([]daemon.Service{a})
	if n := got[0].(*notify.Service); a.Notify != n || n.Hook == nil {
		t.Error("the notifications are not passed on")
	}
}

func testParts() (*sshm.HealthChecker, *docker.Places, *pull.Puller) {
	return &sshm.HealthChecker{Watcher: &sshm.Watcher{}}, &docker.Places{}, &pull.Puller{}
}
