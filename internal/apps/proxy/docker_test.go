package proxy

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/serversetup"
	"github.com/Phuzle/ferrybox/plugins"
)

// fakeSetup is server setup as ServerSetupDocker sees it: a look, a start
// that asks for a token first, and a run that moves when it is read.
type fakeSetup struct {
	lookErr  error
	problem  string // the plan cannot start
	ends     string // the run's last state
	runError string

	looked  int
	begins  []string // tokens sent
	reads   int
	steps   [][]string
	issued  string
	running int // reads before the run ends
}

func (f *fakeSetup) Look(context.Context, string) (serversetup.Look, error) {
	f.looked++
	return serversetup.Look{}, f.lookErr
}

func (f *fakeSetup) Begin(_ context.Context, host string, req serversetup.PlanRequest, token string) (serversetup.Run, *serversetup.Ask, error) {
	f.begins = append(f.begins, token)
	var ids []string
	for _, s := range req.Steps {
		ids = append(ids, s.ID)
	}
	f.steps = append(f.steps, ids)
	if f.problem != "" {
		return serversetup.Run{}, &serversetup.Ask{Error: "this setup cannot start: " + f.problem}, nil
	}
	if token == "" || token != f.issued {
		f.issued = "tok-" + host
		return serversetup.Run{}, &serversetup.Ask{Error: "read the plan and confirm it", Confirm: f.issued}, nil
	}
	return serversetup.Run{ID: "run1", Host: host, State: serversetup.RunRunning}, nil, nil
}

func (f *fakeSetup) Get(context.Context, string) (serversetup.Run, error) {
	f.reads++
	r := serversetup.Run{ID: "run1", State: serversetup.RunRunning,
		Steps: []serversetup.Step{{ID: "docker", State: serversetup.StepRunning, Detail: "apt-get install docker-ce"}}}
	if f.reads > f.running {
		r.State, r.Error = f.ends, f.runError
	}
	return r, nil
}

func TestServerSetupDocker(t *testing.T) {
	// The step it asks for is server setup's own.
	if p, ok := plugins.Get(pluginDocker); !ok || p.ID != "docker" {
		t.Fatalf("server setup has no %q step", pluginDocker)
	}
	ctx := context.Background()
	f := &fakeSetup{ends: serversetup.RunDone, running: 2}
	var said []string
	d := ServerSetupDocker{Setup: f, Poll: time.Millisecond}
	if err := d.InstallDocker(ctx, "app-1", func(s string) { said = append(said, s) }); err != nil {
		t.Fatal(err)
	}
	if f.looked != 1 || len(f.begins) != 2 || f.begins[0] != "" || f.begins[1] != "tok-app-1" {
		t.Fatalf("look %d begins %v", f.looked, f.begins)
	}
	for _, ids := range f.steps {
		if len(ids) != 1 || ids[0] != "docker" {
			t.Fatalf("steps %v: only docker", f.steps)
		}
	}
	if len(said) < 2 || !strings.Contains(said[0], "run1") || !strings.Contains(strings.Join(said, "\n"), "apt-get") {
		t.Fatalf("said %v", said)
	}

	f = &fakeSetup{ends: serversetup.RunFailed, runError: "apt failed\x1b[2J"}
	err := ServerSetupDocker{Setup: f, Poll: time.Millisecond}.InstallDocker(ctx, "app-1", func(string) {})
	if err == nil || !strings.Contains(err.Error(), "apt failed") || strings.ContainsRune(err.Error(), 0x1b) {
		t.Fatalf("failed run: %v", err)
	}
	f = &fakeSetup{ends: serversetup.RunInterrupted}
	if err := (ServerSetupDocker{Setup: f, Poll: time.Millisecond}).InstallDocker(ctx, "app-1", func(string) {}); err == nil || !strings.Contains(err.Error(), "interrupted") {
		t.Fatalf("interrupted: %v", err)
	}

	f = &fakeSetup{problem: "Debian 10 is not supported"}
	if err := (ServerSetupDocker{Setup: f}).InstallDocker(ctx, "app-1", func(string) {}); err == nil || !strings.Contains(err.Error(), "Debian 10") || len(f.begins) != 1 {
		t.Fatalf("problem: %v, begins %v", err, f.begins)
	}
	f = &fakeSetup{lookErr: errors.New("no host")}
	if err := (ServerSetupDocker{Setup: f}).InstallDocker(ctx, "app-1", func(string) {}); err == nil || len(f.begins) != 0 {
		t.Fatalf("look failed: %v", err)
	}

	cctx, cancel := context.WithCancel(ctx)
	f = &fakeSetup{ends: serversetup.RunDone, running: 1 << 30}
	go func() { time.Sleep(20 * time.Millisecond); cancel() }()
	if err := (ServerSetupDocker{Setup: f, Poll: time.Millisecond}).InstallDocker(cctx, "app-1", func(string) {}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
}
