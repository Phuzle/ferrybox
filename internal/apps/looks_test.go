package apps_test

import (
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
)

func shopOn(name, host string) apps.App {
	return apps.App{Name: name, Services: []apps.Service{{Name: "web", Kind: apps.KindWeb}},
		Environments: []apps.Environment{{App: name, Name: "production", Hosts: []apps.HostRef{{Host: host}}, Created: time.Unix(1000, 0)}}}
}

func webOf(app, host string, version int) apps.Found {
	return apps.Found{App: app, Service: "web", Container: apps.Container{Host: host, Environment: "production", Version: version, State: "running",
		Name: fmt.Sprintf(apps.ContainerName, app, "production", "web", version)}}
}

// A host that hangs holds up neither the list nor the other host.
func TestLooksOneSlowHost(t *testing.T) {
	free := make(chan struct{})
	changed := make(chan struct{}, 10)
	l := &apps.Looks{Changed: func() { changed <- struct{}{} }, Read: func(ctx context.Context, host string) ([]apps.Found, error) {
		if host == "a-slow" {
			<-free
			return nil, fmt.Errorf("%w: timed out", apps.ErrNoAnswer)
		}
		return []apps.Found{webOf("shop", host, 1), webOf("gone", host, 1)}, nil
	}}
	ctx, cancel := context.WithCancel(context.Background())
	l.Start(ctx)
	defer func() { cancel(); l.Stop() }()

	list := []apps.App{shopOn("blog", "a-slow"), shopOn("shop", "app-1")}
	began := time.Now()
	l.Fill(list)
	if d := time.Since(began); d > time.Second {
		t.Fatalf("the list waited %v", d)
	}
	if list[1].Environments[0].Seen != nil || list[1].Services[0].Containers != nil {
		t.Fatalf("known before any look: %+v", list[1])
	}
	<-changed // app-1 answered
	l.Fill(list)
	if !hasContainer(list[1], "web") || list[1].Environments[0].Seen == nil {
		t.Fatalf("app-1's containers: %+v", list[1])
	}
	if list[0].Environments[0].Seen != nil || l.Away("a-slow") != "" {
		t.Fatalf("the slow host is known before it answered: %+v", list[0])
	}
	close(free)
	<-changed
	if got := l.Away("a-slow"); got != "a-slow did not answer." {
		t.Fatalf("away: %q", got)
	}
}

// A look that finds the same tells nobody (else each list would ask for the
// next one), and one that is new enough is not repeated.
func TestLooksTellOnlyNews(t *testing.T) {
	var reads, told atomic.Int32
	now := time.Unix(100_000, 0)
	var fail error
	l := &apps.Looks{Now: func() time.Time { return now }, Changed: func() { told.Add(1) }, Read: func(context.Context, string) ([]apps.Found, error) {
		reads.Add(1)
		return []apps.Found{webOf("shop", "app-1", 1)}, fail
	}}
	ctx, cancel := context.WithCancel(context.Background())
	l.Start(ctx)
	defer func() { cancel(); l.Stop() }()
	expect := func(what string, r, c int32) {
		t.Helper()
		if reads.Load() != r || told.Load() != c {
			t.Fatalf("%s: %d looks, told %d times; want %d and %d", what, reads.Load(), told.Load(), r, c)
		}
	}
	l.Look(ctx, "app-1")
	expect("first", 1, 1)
	l.Ask("app-1")
	expect("new enough", 1, 1)
	l.Look(ctx, "app-1")
	expect("the same", 2, 1)

	// It stops answering: what was seen stays, with its time.
	seen := now
	fail = apps.ErrNoAnswer
	now = now.Add(time.Minute)
	l.Look(ctx, "app-1")
	expect("away", 3, 2)
	now = now.Add(6 * time.Minute)
	l.Look(ctx, "app-1")
	expect("still away", 4, 2)
	if got := l.Away("app-1"); got != "app-1 has not answered for 6 minutes." {
		t.Fatalf("away: %q", got)
	}
	list := []apps.App{shopOn("shop", "app-1")}
	l.Fill(list)
	if s := list[0].Environments[0].Seen; !hasContainer(list[0], "web") || s == nil || !s.Equal(seen) {
		t.Fatalf("away: %+v, seen %v", list[0], s)
	}
	fail = nil
	l.Look(ctx, "app-1")
	if l.Away("app-1") != "" {
		t.Fatal("still away")
	}

	// An app made after the look does not get what another of its name left.
	list = []apps.App{shopOn("shop", "app-1")}
	list[0].Environments[0].Created = now.Add(time.Second)
	l.Fill(list)
	if hasContainer(list[0], "web") || list[0].Environments[0].Seen != nil {
		t.Fatalf("containers from before the app: %+v", list[0])
	}
}

// Something changed while a look runs: it looks again.
func TestLooksAgainWhenStale(t *testing.T) {
	var version atomic.Int32
	version.Store(1)
	step, reads := make(chan struct{}), make(chan struct{}, 5)
	l := &apps.Looks{Read: func(context.Context, string) ([]apps.Found, error) {
		v := int(version.Load())
		reads <- struct{}{}
		<-step
		return []apps.Found{webOf("shop", "app-1", v)}, nil
	}}
	ctx, cancel := context.WithCancel(context.Background())
	l.Start(ctx)
	defer func() { cancel(); l.Stop() }()
	l.Ask("app-1")
	<-reads
	version.Store(2)
	l.Stale()
	l.Ask("app-1")
	close(step)
	<-reads
	list := []apps.App{shopOn("shop", "app-1")}
	waitFor(t, "version 2", func() bool {
		l.Fill(list)
		return hasContainer(list[0], "web") && list[0].Services[0].Containers[0].Version == 2
	})
}

// GET /v1/apps/hosts says that a host does not answer, and "Try again"
// looks at once. A host not in use is never looked at.
func TestHostUnreachable(t *testing.T) {
	w := newWalk(t)
	type row struct {
		Host        string `json:"host"`
		Unreachable string `json:"unreachable"`
	}
	var got struct {
		Hosts []row `json:"hosts"`
	}
	w.host.SetDown(true)
	waitFor(t, "app-1 not answering", func() bool {
		w.call("GET", "/v1/apps/hosts", nil, nil, 200, &got)
		return len(got.Hosts) > 0 && got.Hosts[0].Host == "app-1" && got.Hosts[0].Unreachable != ""
	})
	if why := got.Hosts[0].Unreachable; !isSentence("A"+why) || !strings.HasPrefix(why, "app-1 ") {
		t.Errorf("unreachable: %q", why)
	}
	var one row
	w.call("POST", "/v1/apps/hosts/app-1/look", nil, nil, 200, &one)
	if one.Unreachable == "" {
		t.Error("it answers while it is down")
	}
	w.host.SetDown(false)
	one = row{}
	w.call("POST", "/v1/apps/hosts/app-1/look", nil, nil, 200, &one)
	if one.Unreachable != "" {
		t.Errorf("up again: %q", one.Unreachable)
	}
	w.call("POST", "/v1/apps/hosts/other/look", nil, nil, 404, nil)
}
