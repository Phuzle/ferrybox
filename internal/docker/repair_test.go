package docker

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/history"
)

func repairRig(t *testing.T) (*Service, *fakeMac) {
	t.Helper()
	f := newFakeMac(t, "default")
	s := &Service{sys: f.sys}
	s.init(nil, slog.New(slog.DiscardHandler))
	s.status.Health, s.place = Unreachable, f.sys.places()[0]
	return s, f
}

func TestServiceReconnect(t *testing.T) {
	s, f := repairRig(t)
	var dir string
	s.reconnect = func(_ context.Context, lima string) (Reconnected, error) {
		dir = lima
		if _, err := s.Reconnect(short(t)); err != errRepairing {
			t.Errorf("a second one: %v", err)
		}
		f.docker("default", pong())
		return Reconnected{NewConnection: true, Ports: []string{"0.0.0.0:80"}}, nil
	}
	did, err := s.Reconnect(short(t))
	if err != nil || !did.NewConnection || len(did.Ports) != 1 || dir != s.place.lima {
		t.Fatalf("%+v, %v, in %q", did, err, dir)
	}
	select {
	case <-s.looks:
	default:
		t.Error("Docker is not looked at again")
	}

	// It is well again, though the last look says otherwise.
	s.reconnect = func(context.Context, string) (Reconnected, error) {
		t.Error("repaired what works")
		return Reconnected{}, nil
	}
	if _, err := s.Reconnect(short(t)); err != errNotNeeded {
		t.Errorf("err = %v", err)
	}
	for h, want := range map[Health]error{Healthy: errNotNeeded, Stopped: errNotPossible, Fault: errNotPossible, Checking: errNotPossible, Absent: errNotPossible} {
		s.status.Health = h
		if _, err := s.Reconnect(short(t)); err != want {
			t.Errorf("%s: %v", h, err)
		}
	}
	s.status.Health, s.place.lima = Unreachable, ""
	if _, err := s.Reconnect(short(t)); err != errNotPossible {
		t.Errorf("without a virtual machine: %v", err)
	}
}

func TestServiceReconnectWithoutAnAnswer(t *testing.T) {
	s, _ := repairRig(t)
	s.reconnect = func(context.Context, string) (Reconnected, error) { return Reconnected{}, errors.New("no way in") }
	if _, err := s.Reconnect(short(t)); err == nil || err.Error() != "no way in" {
		t.Errorf("err = %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
	defer cancel()
	s.reconnect = func(context.Context, string) (Reconnected, error) { return Reconnected{}, nil }
	if _, err := s.Reconnect(ctx); err == nil || !strings.Contains(err.Error(), "still does not answer") {
		t.Errorf("err = %v", err)
	}
}

func TestReconnectRoute(t *testing.T) {
	g := newCtlRig(t)
	const path = "/v1/docker/reconnect"
	g.refused(g.page, "POST", path, "", http.StatusConflict, "not_possible")
	fail := error(errNotNeeded)
	g.Reconnect = func(context.Context) (Reconnected, error) {
		return Reconnected{NewConnection: true, Sockets: []string{"/s"}, Ports: []string{}, Lost: []string{}}, fail
	}
	g.refused(g.cli, "POST", path, "", http.StatusConflict, "not_needed")
	if n := len(g.history.Events()); n != 0 {
		t.Errorf("%d lines in the timeline for nothing", n)
	}
	fail = errors.New("ssh said hunter2")
	if no := g.refused(g.page, "POST", path, "", http.StatusBadGateway, "failed"); strings.Contains(no.Error, "hunter2") {
		t.Errorf("not hidden: %s", no.Error)
	}
	fail = nil
	if got := g.ask(g.cli, "POST", path, "", http.StatusOK, nil); strings.Join(strings.Fields(got), "") != `{"new_connection":true,"sockets":["/s"],"ports":[],"lost":[]}` {
		t.Errorf("got %s", got)
	}
	e := g.history.Events()
	if len(e) != 2 || e[0].Result != history.Failed || e[1].Result != history.OK || e[1].Text != "Repaired the connection from the command line" {
		t.Errorf("timeline: %+v", e)
	}
}

// Docker cannot take a limit away: all of the machine is shown as none.
func TestLimitOfTheWholeMachine(t *testing.T) {
	s := &Service{about: Machine{CPUs: 4, Memory: 8 << 30}}
	see := func(memory int64, cpus float64) Container {
		return s.view(&box{c: Container{MemLimit: memory, CPULimit: cpus}})
	}
	if c := see(8<<30, 4); c.MemLimit != 0 || c.CPULimit != 0 {
		t.Errorf("all of it: %+v", c)
	}
	if c := see(8<<30-1, 3.5); c.MemLimit == 0 || c.CPULimit == 0 {
		t.Errorf("less: %+v", c)
	}
	s.about = Machine{}
	if c := see(1, 1); c.MemLimit != 1 || c.CPULimit != 1 {
		t.Errorf("machine not known: %+v", c)
	}
}
