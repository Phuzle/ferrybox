package apps

import (
	"context"
	"strings"
	"testing"
	"time"
)

// Fourth check, group a. Each FAILS while the fault it names is there.

// Stop on a lost launch while ferrybox still tries it: "sends it no more".
// The host answers again after the Stop.
func TestR4aStoppedLostLaunchIsSentAgain(t *testing.T) {
	e, st, h, ctx := reviewEngine(t)
	withShop(st)
	e.GiveUp = 5 * time.Millisecond
	e.Start(ctx, nil)
	h.state = func(id int64, run string) (bool, *HostState) {
		return false, hostState(Deployment{ID: id, Run: run}, StateLive)
	}
	setDown := func(v bool) { h.mu.Lock(); h.down = v; h.mu.Unlock() }
	plan := func() Plan {
		p, err := e.PlanUpdate(ctx, "shop", "production")
		if err != nil || p.Confirm == "" {
			t.Fatal(err, p.Refused)
		}
		return p
	}
	p := plan()
	setDown(true)
	d, err := e.Deploy(ctx, p.Confirm)
	if err != nil {
		t.Fatal(err)
	}
	waitFor(t, "unknown", func() bool { x, _ := st.Deployment(ctx, d.ID); return x.State == StateUnknown })
	d, err = e.Stop(ctx, d.ID)
	if err != nil || !stoppedLost(d) {
		t.Fatalf("control: %v %+v", err, d)
	}
	time.Sleep(50 * time.Millisecond)
	setDown(false)
	time.Sleep(200 * time.Millisecond)
	h.mu.Lock()
	n := len(h.launches)
	h.mu.Unlock()
	if x, _ := st.Deployment(ctx, d.ID); n > 0 {
		t.Fatalf("Stop said %q; then %d launch(es) were sent, it is %s and the record's version is %d", d.Error, n, x.State, st.current)
	}
}

// A late launch of 5 (1 to 2) reaches the host after a newer one ended.
func TestR4aLateLaunchAfterNewer(t *testing.T) {
	for _, newer := range []string{"live", "went_back"} {
		s := newSim(t)
		s.version(1)
		s.version(2)
		s.version(3)
		s.current(1)
		s.container(1, "running")
		if newer == "went_back" {
			s.write(s.dk+"/sick_3", "")
		}
		s.helper("deploy", 6, 1, 3, "")
		if !strings.Contains(s.read(s.env()+"/state.json"), `"state":"`+newer+`"`) {
			t.Fatal(s.read(s.env() + "/state.json"))
		}
		s.helper("deploy", 5, 1, 2, "")
		if strings.Contains(s.read(s.env()+"/deployments/5/end.json"), `"state":"live"`) {
			t.Errorf("newer one %s: the late one went live over it: %s", newer, s.containers())
		} else {
			t.Logf("newer one %s: late one: %s", newer, s.read(s.env()+"/deployments/5/end.json"))
		}
	}
}

// Take with a site Caddy refuses: the refused file stays, and every later
// load on the host is refused.
func TestR4aTakeLeavesRefusedSite(t *testing.T) {
	s := newSim(t)
	s.version(1)
	s.version(2)
	s.current(1)
	s.container(2, "running")
	s.write(s.site(), siteOf(1, ""))
	loaded, err := (EnvOp{App: "shop", Environment: "production", Owner: Owner{ID: "0123456789abcdef"}, Units: []string{Unit(5, "run005", false)}}).Adopt(context.Background(), s, "a", 2, []byte("BROKEN\n"), true)
	if err != nil || loaded {
		t.Fatal(loaded, err)
	}
	if strings.Contains(s.sh("docker exec fbx-caddy caddy reload; echo rc=$?"), "rc=1") {
		t.Fatalf("Caddy refused it, and it stays: %q", s.read(s.site()))
	}
}

// compose 5.8.1 reads the include in each of these.
func TestR4aIncludeHiddenFromBare(t *testing.T) {
	for _, s := range []string{
		"services: {} # hi\u2028include: [/etc/x.yaml]\n",
		"x-a: say \"hi\u2028include: [/etc/x.yaml]\nservices: {}\n",
		"x-a: say \"hi\n? include # c\n: [/etc/x.yaml]\nservices: {}\n",
		"services: {} # hi\r? include # c\r: [/etc/x.yaml]\r",
	} {
		if CheckComposeText(s) == nil {
			t.Errorf("passes: %q", s)
		}
	}
}
