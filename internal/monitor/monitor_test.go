package monitor

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
)

func TestSwitchOnAndOff(t *testing.T) {
	g := newRig(t)
	v := g.server("tea")
	v.put("containers", strings.Repeat("a", 64)+" running web\n")
	v.measure(15, g.now().Add(-time.Minute), g.now(), func(_ int64, s *probe.Sample) {
		s.Containers = map[string]probe.Use{"aaaaaaaaaaaa": {CPU: 5, Memory: 100 << 20, Limit: 200 << 20}}
	})
	v.time()

	var c Check
	if code := ask(t, g.page, "GET", "/v1/monitor/tea/check", "", &c); code != 200 || !c.Can || c.Root != "free" || c.Arch != "arm64" || c.Systemd != 259 || !c.Docker || !c.Names || c.Size != 75000 || len(c.Files) != 3 || c.User != "ana" {
		t.Fatalf("check: %d %+v", code, c)
	}
	if v.read("probe") != "" || len(g.Hosts()) != 0 {
		t.Fatal("looking changed something")
	}
	var j Job
	if code := ask(t, g.page, "POST", "/v1/monitor/tea", `{"health":true}`, &j); code != 202 || j.Kind != JobOn || len(j.Steps) != 5 {
		t.Fatalf("on: %d %+v", code, j)
	}
	if j = g.jobDone("tea"); j.State != StepDone || j.Error != "" {
		t.Fatalf("on: %+v", j)
	}
	if got := v.read("installed"); got != "ana true\n" {
		t.Fatalf("installed %q", got)
	}
	if left := v.leftovers(); left != "" {
		t.Fatalf("left in the upload folder: %s", left)
	}
	var h Host
	if ask(t, g.page, "GET", "/v1/monitor/tea", "", &h); h.State != StateOK || h.Now == nil || h.Now.CPU != 10 || h.Now.MemoryTotal != 8<<30 || len(h.Now.Disks) != 2 || !h.Encrypted || h.Outdated {
		t.Fatalf("host: %+v", h)
	}
	if len(h.Containers) != 1 || h.Containers[0].Name != "web" || !h.Containers[0].Running || h.Containers[0].Limit != 200<<20 {
		t.Fatalf("containers: %+v", h.Containers)
	}
	if got := strings.Join(g.history.Take(), "|"); !strings.Contains(got, "tea: Switched monitoring on") {
		t.Fatalf("history: %s", got)
	}

	// Off needs a yes from the dashboard, and only that yes.
	var q Confirm
	if code := ask(t, g.page, "DELETE", "/v1/monitor/tea", "", &q); code != 409 || q.Code != "confirm_needed" || q.Host.Host != "tea" {
		t.Fatalf("off: %d %+v", code, q)
	}
	var no Refusal
	if code := ask(t, g.page, "DELETE", "/v1/monitor/tea?history=remove&confirm="+q.Confirm, "", &no); code != 409 || no.Code != "confirm_stale" {
		t.Fatalf("another change with that yes: %d %+v", code, no)
	}
	ask(t, g.page, "DELETE", "/v1/monitor/tea", "", &q)
	if code := ask(t, g.page, "DELETE", "/v1/monitor/tea?confirm="+q.Confirm, "", &j); code != 202 {
		t.Fatalf("off: %d", code)
	}
	if j = g.jobDone("tea"); j.State != StepDone {
		t.Fatalf("off: %+v", j)
	}
	if v.read("probe") != "" {
		t.Fatal("the probe is still there")
	}
	if h := g.host("tea"); h.State != StateOff || h.Off == nil || h.Now == nil {
		t.Fatalf("after off: %+v", h)
	}
	var past History
	if ask(t, g.page, "GET", "/v1/monitor/tea/history?range=1h", "", &past); measuredIn(past.CPU) == 0 {
		t.Fatal("the history is gone")
	}
	// On again: the same history goes on.
	if j := g.switchOn("tea"); j.State != StepDone || j.Kind != JobOn {
		t.Fatalf("on again: %+v", j)
	}
	if h := g.host("tea"); h.State != StateOK || h.Off != nil {
		t.Fatalf("on again: %+v", h)
	}
	// Off with the history.
	if code := ask(t, g.cli, "DELETE", "/v1/monitor/tea?history=remove", "", &j); code != 202 {
		t.Fatalf("remove: %d", code)
	}
	if j = g.jobDone("tea"); j.State != StepDone || len(g.Hosts()) != 0 || g.files() != 0 {
		t.Fatalf("remove: %+v, %d hosts, %d files", j, len(g.Hosts()), g.files())
	}
}

func TestSudoPassword(t *testing.T) {
	g := newRig(t)
	v := g.server("tea")
	v.measure(15, g.now().Add(-time.Minute), g.now(), nil)
	v.time()
	v.sudo("sesame")
	if _, err := g.SwitchOn(context.Background(), "tea", nil); err != nil {
		t.Fatal(err)
	}
	answer := func(pw string) {
		t.Helper()
		select {
		case g.askpass.answers <- pw:
		case <-time.After(time.Minute):
			j, _ := g.job("tea")
			t.Fatalf("no question: %+v", j)
		}
	}
	answer("open")
	answer("sesame")
	if j := g.jobDone("tea"); j.State != StepDone || j.Prompt != nil {
		t.Fatalf("%+v", j)
	}
	if strings.Contains(v.read("ran"), "sesame") {
		t.Fatal("the password was on a command line")
	}
	for _, f := range g.everything() {
		if strings.Contains(f, "sesame") {
			t.Fatal("the password is kept")
		}
	}
	// Nobody answers for a server whose sudo says no.
	v.tool("sudo", `[ "$1" = -n ] && exit 1; read -r x; echo 'ana is not in the sudoers file.' >&2; exit 1`)
	if _, err := g.SwitchOff(context.Background(), "tea", true, false, false); err != nil {
		t.Fatal(err)
	}
	answer("sesame")
	if j := g.jobDone("tea"); j.State != StepFailed || j.Code != CodeNoRoot {
		t.Fatalf("%+v", j)
	}
	if h := g.host("tea"); h.State != StateOK {
		t.Fatalf("it is not monitored any more: %+v", h)
	}
}

func TestSudoPasswordDismissed(t *testing.T) {
	g := newRig(t)
	v := g.server("tea")
	v.sudo("sesame")
	if _, err := g.SwitchOn(context.Background(), "tea", nil); err != nil {
		t.Fatal(err)
	}
	g.askpass.answers <- ""
	if j := g.jobDone("tea"); j.State != StepFailed || j.Code != "no_password" || v.read("installed") != "" {
		t.Fatalf("%+v", j)
	}
}

func TestInstallFails(t *testing.T) {
	g := newRig(t)
	v := g.server("tea")
	v.put("nostart", "x")
	j := g.switchOn("tea")
	if j.State != StepFailed || j.Error != "On tea: it does not start." || j.Steps[3].State != StepFailed || j.Steps[4].State != StepWaiting {
		t.Fatalf("%+v", j)
	}
	if len(g.Hosts()) != 0 || v.leftovers() != "" {
		t.Fatalf("something is left: %v %s", g.Hosts(), v.leftovers())
	}
	if got := strings.Join(g.history.Take(), "|"); !strings.Contains(got, "failed tea: Switching monitoring on failed (On tea: it does not start.)") {
		t.Fatalf("history: %s", got)
	}
}

func TestCheckRefuses(t *testing.T) {
	g := newRig(t)
	for name, x := range map[string]struct {
		do   func(v *server)
		code string
	}{
		"mac": {func(v *server) {
			v.tool("uname", "case $1 in -s) echo Darwin ;; -m) echo arm64 ;; -r) echo 27.2.0 ;; esac")
		}, CodeOS},
		"arm32": {func(v *server) {
			v.tool("uname", "case $1 in -s) echo Linux ;; -m) echo armv7l ;; -r) echo 6.1.0 ;; esac")
		}, CodeArch},
		"alpine": {func(v *server) { v.drop("systemd") }, CodeNoSystemd},
		"old":    {func(v *server) { v.tool("systemctl", "echo 'systemd 219'") }, CodeOldKernel},
		"kernel": {func(v *server) {
			v.tool("uname", "case $1 in -s) echo Linux ;; -m) echo aarch64 ;; -r) echo 7.0.fedora ;; esac")
		}, CodeOS},
		"noroot": {func(v *server) {
			v.tool("id", "case $1 in -u) echo 7 ;; -un) echo ana ;; -Gn) echo ana ;; esac")
			v.sudo("x")
		}, CodeNoRoot},
		"build": {func(v *server) {
			v.tool("uname", "case $1 in -s) echo Linux ;; -m) echo x86_64 ;; -r) echo 6.1.0 ;; esac")
		}, CodeNoProbe},
		"away":     {func(v *server) { v.put("says", "ssh: connect to host away port 22: Operation timed out") }, CodeSSH},
		"password": {func(v *server) { v.put("says", "ana@x: Permission denied (publickey,password).") }, CodePassword},
		"key":      {func(v *server) { v.put("says", "Host key verification failed.") }, CodeHostKey},
	} {
		x.do(g.server(name))
		c, err := g.Check(context.Background(), name)
		if err != nil || c.Can || c.Code != x.code || c.Reason == "" {
			t.Errorf("%s: %v %+v", name, err, c)
		}
		if j := g.switchOn(name); j.State != StepFailed || j.Code != x.code {
			t.Errorf("%s: %+v", name, j)
		}
	}
	if _, err := g.Check(context.Background(), "nobody"); err == nil {
		t.Error("a host that is not in the ssh settings")
	}
	if len(g.Hosts()) != 0 {
		t.Error("one is monitored")
	}
}

func TestSameServerTwice(t *testing.T) {
	g := newRig(t)
	g.monitored("tea")
	v := g.server("tea2")
	v.state.Head.Key = "key-of-tea"
	v.save()
	v.put("probe", v.read("program"))
	v.mode("probe")
	if j := g.switchOn("tea2"); j.State != StepFailed || j.Code != CodeSame || !strings.Contains(j.Error, "tea,") {
		t.Fatalf("%+v", j)
	}
}

func TestVisits(t *testing.T) {
	g := newRig(t)
	v := g.monitored("tea")
	reads := func() int { return v.ran("exec \"$p\" read") }
	n := reads()

	// Nothing before it is time.
	g.add(5 * time.Minute)
	g.tick() // sees that much time passed: like a sleep
	g.settleTick()
	if reads() == n {
		t.Fatal("not visited after a sleep")
	}
	n = reads()
	for range 100 { // 8 minutes
		g.add(5 * time.Second)
		g.settleTick()
	}
	if reads() != n {
		t.Fatal("visited too early")
	}
	for range 40 {
		g.add(5 * time.Second)
		g.settleTick()
	}
	if reads() != n+1 {
		t.Fatalf("%d visits in 11 minutes", reads()-n)
	}
	// While a page shows it, every 15 seconds.
	n = reads()
	for range 24 { // 2 minutes
		v.time()
		ask(t, g.page, "GET", "/v1/monitor/tea?watch=1", "", nil)
		g.settleTick()
		g.add(5 * time.Second)
	}
	if k := reads() - n; k < 7 || k > 9 {
		t.Fatalf("%d visits in 2 minutes", k)
	}
	// And not much longer.
	n = reads()
	for range 60 {
		g.add(5 * time.Second)
		g.settleTick()
	}
	if k := reads() - n; k > 5 {
		t.Fatalf("%d visits after the page was closed", k)
	}
	// Another network: at once. None: not at all.
	n = reads()
	g.network("")
	for range 200 {
		g.add(5 * time.Second)
		g.settleTick()
	}
	if reads() != n {
		t.Fatal("visited without a network")
	}
	g.network("cafe")
	g.settleTick()
	if reads() != n+1 {
		t.Fatal("not visited on a new network")
	}
	// Soon, when a rule changed.
	g.Visit("tea")
	g.settleTick()
	if reads() != n+2 {
		t.Fatal("Visit did nothing")
	}
}

func TestBackoff(t *testing.T) {
	g := newRig(t)
	v := g.monitored("tea")
	v.drop("ran")
	v.put("says", "ssh: connect to host tea port 22: No route to host")
	g.Visit("tea")
	g.settleTick()
	if h := g.host("tea"); h.State != StateOK {
		t.Fatalf("one failure is shown at once: %+v", h)
	}
	for range 720 { // an hour
		g.add(5 * time.Second)
		g.settleTick()
	}
	if n := v.ran("exec \"$p\" read"); n < 6 || n > 9 {
		t.Fatalf("%d tries in an hour", n)
	}
	h := g.host("tea")
	if h.State != StateQuiet || h.Code != CodeSSH || !strings.Contains(h.Reason, "No route to host") || h.Fix == "" || h.Next == nil {
		t.Fatalf("%+v", h)
	}
	if h.Now == nil {
		t.Fatal("the last figures are gone")
	}
	// Watching does not make it knock more than once a minute.
	v.drop("ran")
	for range 60 {
		ask(t, g.page, "GET", "/v1/monitor/tea?watch=1", "", nil)
		g.add(5 * time.Second)
		g.settleTick()
	}
	if n := v.ran("exec \"$p\" read"); n < 3 || n > 7 {
		t.Fatalf("%d tries in 5 minutes", n)
	}
	// It is told as an event, and what was measured meanwhile comes later.
	if e := g.eventsOf("tea"); len(e) != 1 || e[0].Kind != EventSilent || !e[0].Open || !e[0].At.Equal(noon) {
		t.Fatalf("%+v", e)
	}
	v.measure(60, noon, g.now(), nil)
	v.time()
	v.drop("says")
	g.collect("tea")
	if h := g.host("tea"); h.State != StateOK || h.Reason != "" || h.Fix != "" {
		t.Fatalf("%+v", h)
	}
	if e := g.eventsOf("tea"); len(e) != 1 || e[0].Kind != EventLater || e[0].Open || e[0].Ended == nil {
		t.Fatalf("%+v", e)
	}
	if r := g.lastReport("tea"); !r.Late {
		t.Fatal("the report does not say that it is late")
	}
	if n := measuredIn(g.past("tea", "1h", "").CPU); n < 235 {
		t.Fatalf("%d of 240 points after an hour away", n)
	}
}

func TestPasswordIsNotAskedFor(t *testing.T) {
	g := newRig(t)
	v := g.monitored("tea")
	v.put("says", "ana@tea: Permission denied (publickey).")
	v.drop("ran")
	for range 720 {
		ask(t, g.page, "GET", "/v1/monitor/tea?watch=1", "", nil)
		g.add(5 * time.Second)
		g.settleTick()
	}
	h := g.host("tea")
	if h.State != StatePassword || h.Code != CodePassword || h.Fix == "" {
		t.Fatalf("%+v", h)
	}
	if n := v.ran("exec \"$p\" read"); n > 4 {
		t.Fatalf("%d failed logins in an hour", n)
	}
	if len(g.eventsOf("tea")) != 0 {
		t.Fatal("a locked key is not the server's silence")
	}
}

func TestSleepCutsOffAVisit(t *testing.T) {
	g := newRig(t)
	v := g.monitored("tea")
	v.put("hangs", "x")
	g.Visit("tea")
	g.tick()
	b := g.box("tea")
	b.mu.Lock()
	f := b.flight
	b.mu.Unlock()
	g.add(3 * time.Hour) // the Mac slept, and the connection is dead
	v.drop("hangs")
	v.measure(60, noon, g.now(), nil)
	v.time()
	g.tick()
	<-f.done
	if !errors.Is(f.err, errAgain) {
		t.Fatalf("the old visit ended with %v", f.err)
	}
	for end := time.Now().Add(time.Minute); time.Now().Before(end); time.Sleep(10 * time.Millisecond) {
		g.settleTick()
		if h := g.host("tea"); h.Heard != nil && h.Heard.Equal(g.now()) {
			return
		}
	}
	t.Fatalf("not visited after waking up: %+v", g.host("tea"))
}

func TestTwoVisitsAtOnce(t *testing.T) {
	g := newRig(t)
	v := g.monitored("tea")
	v.drop("ran")
	v.put("hangs", "x")
	done := make(chan Host, 5)
	for range 5 {
		go func() {
			var h Host
			ask(t, g.cli, "POST", "/v1/monitor/tea/collect", "", &h)
			done <- h
		}()
	}
	time.Sleep(200 * time.Millisecond)
	v.drop("hangs")
	for range 5 {
		if h := <-done; h.State != StateOK {
			t.Fatalf("%+v", h)
		}
	}
	if n := v.ran("exec \"$p\" read"); n > 2 { // one that came after the first ended has its own
		t.Fatalf("%d visits", n)
	}
	// Not while it is being switched.
	v.put("hangs", "x")
	if _, err := g.SwitchOn(context.Background(), "tea", nil); err != nil {
		t.Fatal(err)
	}
	var no Refusal
	if code := ask(t, g.cli, "POST", "/v1/monitor/tea/collect", "", &no); code != 409 || no.Code != "busy" {
		t.Fatalf("%d %+v", code, no)
	}
	if code := ask(t, g.cli, "POST", "/v1/monitor/tea", "", &no); code != 409 || no.Code != "busy" {
		t.Fatalf("%d %+v", code, no)
	}
	v.drop("hangs")
	if j := g.jobDone("tea"); j.State != StepDone || j.Kind != JobUpdate {
		t.Fatalf("%+v", j)
	}
}

func TestCutAnswer(t *testing.T) {
	g := newRig(t)
	v := g.monitored("tea")
	v.measure(60, noon, noon.Add(30*time.Minute), nil)
	g.add(30 * time.Minute)
	v.time()
	before := g.past("tea", "24h", "")
	reports := len(g.reports["tea"])
	for _, n := range []string{"10", "60", "120", "400"} {
		v.put("cut", n)
		if h := g.collect("tea"); h.State == StateOK {
			t.Fatalf("cut at %s: %+v", n, h)
		}
	}
	if after := g.past("tea", "24h", ""); measuredIn(after.CPU) != measuredIn(before.CPU) || len(g.reports["tea"]) != reports {
		t.Fatal("a cut answer was taken")
	}
	v.drop("cut")
	if h := g.collect("tea"); h.State != StateOK {
		t.Fatalf("%+v", h)
	}
	if n := measuredIn(g.past("tea", "1h", "").CPU); n < 119 {
		t.Fatalf("%d points after the cut", n)
	}
}

func TestMoreThanFits(t *testing.T) {
	g := newRig(t)
	v := g.monitored("tea")
	v.measure(60, noon, noon.Add(3*time.Hour), nil)
	v.state.Events = []probe.Event{{ID: 1, Kind: probe.EventOOM, At: noon.Add(2 * time.Hour)}}
	v.state.Most = 50
	g.add(3 * time.Hour)
	v.time()
	g.collect("tea")
	if n := measuredIn(g.past("tea", "24h", "").CPU); n < 36 {
		t.Fatalf("%d points", n)
	}
	events := 0
	for _, r := range g.reports["tea"] {
		events += len(r.Events)
	}
	if events != 1 {
		t.Fatalf("the event came %d times", events)
	}
}

// The probe gives what is newer than its last whole minute again.
func TestToldOnce(t *testing.T) {
	g := newRig(t)
	v := g.monitored("tea")
	v.put("containers", strings.Repeat("a", 64)+" exited web\n")
	g.add(10 * time.Minute)
	v.time()
	v.state.Events = []probe.Event{{ID: 1, Kind: probe.EventOOM, At: g.now().Add(-30 * time.Second), Container: "aaaaaaaaaaaa"}}
	v.state.Alerts = []probe.Alert{{ID: "oom:web:1", At: g.now(), Changed: g.now().Add(-20 * time.Second), Title: "x"}}
	v.save()
	count := func() (events, alerts int) {
		for _, r := range g.reports["tea"] {
			events, alerts = events+len(r.Events), alerts+len(r.Alerts)
		}
		return events, alerts
	}
	for range 3 {
		b := g.box("tea")
		g.collect("tea")
		b.mu.Lock()
		b.known.Since -= 3600 // as if it was given again
		b.mu.Unlock()
	}
	if e, a := count(); e != 1 || a != 1 {
		t.Fatalf("told %d events and %d alerts", e, a)
	}
	r := g.reports["tea"][1]
	if r.Events[0].Container != "aaaaaaaaaaaa" || r.Names["aaaaaaaaaaaa"] != "web" {
		t.Fatalf("%+v", r)
	}
	v.state.Alerts[0].Changed = g.now()
	v.save()
	g.collect("tea")
	if _, a := count(); a != 2 {
		t.Fatalf("a changed alert was told %d times", a)
	}
	if h := g.host("tea"); len(h.Containers) != 1 || h.Containers[0].Running || h.Containers[0].Kills != 1 {
		t.Fatalf("%+v", h.Containers)
	}
}

func TestWrongClock(t *testing.T) {
	for _, off := range []time.Duration{3 * time.Hour, -26 * time.Hour} {
		g := newRig(t)
		v := g.monitored("tea")
		g.add(time.Hour)
		v.measure(60, noon.Add(off), g.now().Add(off), nil)
		v.state.Events = []probe.Event{{ID: 1, Kind: probe.EventOOM, At: noon.Add(30*time.Minute + off)}}
		if off < 0 { // it was right before, and asked for what is after that
			v.state.Samples = v.state.Samples[4:]
		}
		v.time(off)
		h := g.collect("tea")
		if h.State != StateOK || !h.Heard.Equal(g.now()) || g.now().Sub(h.Now.At).Abs() > time.Minute {
			t.Fatalf("%v: heard %v, now %v: %+v", off, h.Heard, h.Now.At, h)
		}
		if n := measuredIn(g.past("tea", "1h", "").CPU); n < 235 {
			t.Fatalf("%v: %d points of 240", off, n)
		}
		r := g.lastReport("tea")
		if len(r.Events) != 1 || r.Events[0].At.Sub(noon.Add(30*time.Minute)).Abs() > 2*time.Second {
			t.Fatalf("%v: %+v", off, r.Events)
		}
		if r.Head.Now.Sub(g.now()).Abs() > 2*time.Second {
			t.Fatalf("%v: the head says %v", off, r.Head.Now)
		}
	}
}

func TestStoppedProbe(t *testing.T) {
	g := newRig(t)
	v := g.monitored("tea")
	g.add(time.Hour)
	v.state.Head.Now = g.now()
	v.save()
	v.put("show", "Result=oom-kill\nActiveState=failed\nExecMainStatus=9\n")
	h := g.collect("tea")
	if h.State != StateStopped || h.Code != CodeStopped || !strings.Contains(h.Reason, "memory ran out") || !h.Heard.Equal(noon) {
		t.Fatalf("%+v", h)
	}
	if e := g.eventsOf("tea"); len(e) != 1 || e[0].Kind != EventStopped || !e[0].Open || !e[0].At.Equal(noon) {
		t.Fatalf("%+v", e)
	}
	g.add(time.Minute)
	v.state.Head.Started = g.now()
	v.measure(15, g.now().Add(-time.Minute), g.now(), nil)
	v.time()
	if j := g.switchOn("tea"); j.State != StepDone {
		t.Fatalf("%+v", j)
	}
	if h := g.host("tea"); h.State != StateOK {
		t.Fatalf("%+v", h)
	}
	if e := g.eventsOf("tea"); len(e) != 1 || e[0].Open || e[0].Ended == nil {
		t.Fatalf("%+v", e)
	}
	// Taken away by hand.
	v.drop("probe")
	if h := g.collect("tea"); h.State != StateStopped || h.Code != CodeMissing {
		t.Fatalf("%+v", h)
	}
}

func TestProbeOfAnotherVersion(t *testing.T) {
	g := newRig(t)
	v := g.monitored("tea")
	v.state.Head.Version = "v0.8.0"
	v.save()
	b := g.box("tea")
	b.mu.Lock()
	b.known.Sum = "another"
	b.mu.Unlock()
	if h := g.collect("tea"); h.State != StateOK || !h.Outdated || h.Latest != "v0.9.0" {
		t.Fatalf("%+v", h)
	}
	// A newer one, of another computer's ferrybox, stays, with what this one
	// does not know.
	v.state.Head.Version, v.state.Head.Protocol = "v1.2.0", 7
	v.save()
	if h := g.collect("tea"); h.State != StateOK || h.Outdated {
		t.Fatalf("%+v", h)
	}
	v.state.Raw = `{"head":{"protocol":7,"version":"v1.2.0","now":"2026-12-26T12:00:00Z","alive":"2026-12-26T12:00:00Z","novel":[1]}}` + "\n" + `{"novel":{"a":1}}` + "\n" + `{"end":{"next":1}}` + "\n"
	v.save()
	if h := g.collect("tea"); h.State != StateOK {
		t.Fatalf("%+v", h)
	}
	v.state.Old = true
	v.save()
	if h := g.collect("tea"); h.State != StateOutdated || h.Code != CodeOldProbe {
		t.Fatalf("%+v", h)
	}
	v.state.Old = false
	for _, raw := range []string{"no JSON\n", `{"sample":{"t":1}}` + "\n", `{"head":{"protocol":1}}` + "\n", strings.Repeat("x", 2<<20)} {
		v.state.Raw = raw
		v.save()
		if h := g.collect("tea"); h.State != StateQuiet || h.Code != CodeGarbage {
			t.Fatalf("%.30q: %+v", raw, h)
		}
	}
}

func TestConfigIsLeftThere(t *testing.T) {
	g := newRig(t)
	v := g.monitored("tea") // by a probe without seats
	os.Mkdir(filepath.Join(v.dir, "inbox"), 0o700)
	g.setConfig(&probe.Config{ID: "c1", Host: "tea"})
	g.collect("tea")
	if got := v.read("inbox/config"); !strings.HasPrefix(got, "sealed for key-of-tea\n") || !strings.Contains(got, `"id":"c1"`) {
		t.Fatalf("inbox: %q", got)
	}
	if strings.Contains(v.read("ran"), "sealed for") {
		t.Fatal("it was on a command line")
	}
	// Not again while the probe has not looked, and not when it has it.
	v.drop("inbox/config")
	g.collect("tea")
	v.state.Head.Config = "c1"
	v.save()
	g.collect("tea")
	if v.read("inbox/config") != "" {
		t.Fatal("it was sent again")
	}
	g.setConfig(&probe.Config{ID: "c2", Host: "tea"})
	g.collect("tea")
	if got := v.read("inbox/config"); !strings.Contains(got, `"id":"c2"`) {
		t.Fatalf("inbox: %q", got)
	}
}

func TestRenamedAndRemovedHost(t *testing.T) {
	g := newRig(t)
	g.monitored("tea")
	var from, to string
	g.OnRename(func(a, b string) { from, to = a, b })
	// Renamed in the settings: the same user, address and port.
	if err := g.move("tea", "kettle"); err != nil {
		t.Fatal(err)
	}
	g.settleTick()
	if h := g.host("kettle"); h.State != StateOK || len(g.Hosts()) != 1 || from != "tea" || to != "kettle" {
		t.Fatalf("%+v, %s to %s", h, from, to)
	}
	if h := g.collect("kettle"); h.State != StateOK {
		t.Fatalf("%+v", h)
	}
	g.restart()
	g.host("kettle")
	// Removed.
	g.hmu.Lock()
	address := g.hosts["kettle"]
	delete(g.hosts, "kettle")
	g.hmu.Unlock()
	g.settleTick()
	h := g.host("kettle")
	if h.State != StateQuiet || h.Code != CodeUnknown || !strings.Contains(h.Fix, "off -forget") {
		t.Fatalf("%+v", h)
	}
	var no Refusal
	if code := ask(t, g.cli, "POST", "/v1/monitor/kettle/collect", "", &no); code != 409 || no.Code != CodeUnknown {
		t.Fatalf("%d %+v", code, no)
	}
	// Two that it could be: ferrybox does not guess.
	g.hmu.Lock()
	g.hosts["a"], g.hosts["b"] = address, address
	g.hmu.Unlock()
	g.settleTick()
	g.host("kettle")
	// There again.
	g.hmu.Lock()
	g.hosts["kettle"] = address
	g.hmu.Unlock()
	g.settleTick()
	if h := g.host("kettle"); h.State != StateOK {
		t.Fatalf("%+v", h)
	}
	// Gone for good: nothing is asked.
	if j, err := g.SwitchOff(context.Background(), "kettle", false, true, false); err != nil || j.Kind != JobOff {
		t.Fatal(err)
	}
	if j := g.jobDone("kettle"); j.State != StepDone || len(g.Hosts()) != 0 || g.files() != 0 {
		t.Fatalf("%+v", j)
	}
}

func TestAnotherServerBehindTheName(t *testing.T) {
	g := newRig(t)
	v := g.monitored("tea")
	g.hmu.Lock()
	g.hosts["tea"] = "ana@other.example:22"
	g.hmu.Unlock()
	v.state.Head.Key = "another"
	v.save()
	g.settleTick()
	if h := g.collect("tea"); h.State != StateQuiet || h.Code != CodeOther {
		t.Fatalf("%+v", h)
	}
	// The user says that it is right.
	if j := g.switchOn("tea"); j.State != StepDone {
		t.Fatalf("%+v", j)
	}
	if h := g.collect("tea"); h.State != StateOK {
		t.Fatalf("%+v", h)
	}
}

func TestRestartKeepsAll(t *testing.T) {
	g := newRig(t)
	v := g.monitored("tea")
	v.measure(60, noon.Add(-2*time.Hour), noon, nil)
	v.time()
	before := g.host("tea")
	g.restart()
	after := g.host("tea")
	if after.State != StateOK || after.Now == nil || *after.Heard != *before.Heard || after.Now.CPU != before.Now.CPU || after.Version != before.Version {
		t.Fatalf("%+v\n%+v", before, after)
	}
	v.drop("ran")
	g.settleTick() // at once after a start
	if v.ran("exec \"$p\" read") != 1 || !strings.Contains(v.read("ran"), "-since ") || strings.Contains(v.read("ran"), "-since 1 ") {
		t.Fatalf("%q", v.read("ran"))
	}
}

func TestDamagedHistory(t *testing.T) {
	g := newRig(t)
	g.monitored("tea")
	path := g.box("tea").path
	g.halt()
	dropFile(path)
	if err := writeFile(path, strings.Repeat("no database ", 1000)); err != nil {
		t.Fatal(err)
	}
	g.restart()
	if h := g.host("tea"); h.State != StateStarting {
		t.Fatalf("%+v", h)
	}
	if h := g.collect("tea"); h.State != StateOK || h.Now == nil {
		t.Fatalf("%+v", h)
	}
}

func TestCancelAJob(t *testing.T) {
	g := newRig(t)
	v := g.server("tea")
	v.sudo("sesame")
	if _, err := g.SwitchOn(context.Background(), "tea", nil); err != nil {
		t.Fatal(err)
	}
	for end := time.Now().Add(time.Minute); ; time.Sleep(5 * time.Millisecond) {
		if j, _ := g.job("tea"); j.Prompt != nil {
			break
		} else if time.Now().After(end) {
			t.Fatal("no question")
		}
	}
	if a := g.Activity(); len(a) != 1 || a[0].State != "waiting" || len(a[0].Actions) != 1 {
		t.Fatalf("%+v", a)
	}
	if err := g.Act(context.Background(), "monitor:tea", "cancel"); err != nil {
		t.Fatal(err)
	}
	if j := g.jobDone("tea"); j.State != StepFailed || j.Code != "stopped_by_you" || j.Prompt != nil {
		t.Fatalf("%+v", j)
	}
	if v.read("installed") != "" || v.leftovers() != "" {
		t.Fatal("something is left")
	}
}
