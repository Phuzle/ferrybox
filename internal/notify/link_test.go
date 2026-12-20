package notify

import (
	"context"
	"log/slog"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
)

func TestPage(t *testing.T) {
	for _, c := range []struct {
		e    Event
		want string
	}{
		{Event{Kind: HostDown, Link: "/ssh/hosts"}, "/ssh/hosts"},
		{Event{Kind: HostUp}, "/ssh/hosts"},
		// Forwards link to /ssh/forwards, which the dashboard does not have.
		{Event{Kind: ForwardDropped, Link: "/ssh/forwards"}, "/aws/databases"},
		{Event{Kind: ForwardBack, Link: "/ssh/forwards"}, "/aws/databases"},
		{Event{Kind: AWSSessionExpiring, Link: "/aws/sessions"}, "/aws/sessions"},
		{Event{Kind: AWSSessionExpired}, "/aws/sessions"},
		{Event{Kind: KeyInstalled, Link: "/keys"}, "/keys"},
		{Event{Kind: KeyInstallFailed}, "/keys"},
		{Event{Kind: PromptWaiting}, "/"},
		{Event{Kind: "something.new"}, "/"},
		// A known page in Link wins over the kind's.
		{Event{Kind: HostDown, Link: "/settings"}, "/settings"},
		// An unknown one does not.
		{Event{Kind: "something.new", Link: "https://evil.example/"}, "/"},
		{Event{Kind: "something.new", Link: "//evil.example"}, "/"},
		// A host's own page (T-68), and nothing that only looks like one.
		{Event{Kind: HostDown, Link: "/ssh/hosts/web-prod"}, "/ssh/hosts/web-prod"},
		{Event{Kind: HostDown, Link: "/ssh/hosts/a%20b"}, "/ssh/hosts/a%20b"},
		{Event{Kind: HostDown, Link: "/ssh/hosts/"}, "/ssh/hosts"},
		{Event{Kind: HostDown, Link: "/ssh/hosts/.."}, "/ssh/hosts"},
		{Event{Kind: HostDown, Link: "/ssh/hosts/a/b"}, "/ssh/hosts"},
		{Event{Kind: HostDown, Link: "/ssh/hosts/x?y=1"}, "/ssh/hosts/x?y=1"},
		{Event{Kind: HostDown, Link: "/ssh/hosts/x#y"}, "/ssh/hosts"},
		// Detail pages, with a query; not deeper paths.
		{Event{Kind: KeyInstalled, Link: "/keys/k1"}, "/keys/k1"},
		{Event{Kind: ForwardDropped, Link: "/aws/databases/orders?profile=dev"}, "/aws/databases/orders?profile=dev"},
		{Event{Kind: KeyInstalled, Link: "/keys/"}, "/keys"},
		{Event{Kind: KeyInstalled, Link: "/keys/a/b"}, "/keys"},
		{Event{Kind: ForwardDropped, Link: "/aws/databases?profile=dev"}, "/aws/databases?profile=dev"},
	} {
		if got := Page(c.e); got != c.want {
			t.Errorf("Page(%s, %q) = %q, want %q", c.e.Kind, c.e.Link, got, c.want)
		}
	}
}

func TestPageURL(t *testing.T) {
	e := Event{Kind: HostDown}
	for base, want := range map[string]string{
		"http://127.0.0.1:7319":  "http://127.0.0.1:7319/ssh/hosts",
		"http://127.0.0.1:7419/": "http://127.0.0.1:7419/ssh/hosts",
		"http://[::1]:7319":      "http://[::1]:7319/ssh/hosts",
		"":                       "",
	} {
		if got := PageURL(base, e); got != want {
			t.Errorf("PageURL(%q) = %q, want %q", base, got, want)
		}
	}
}

func TestAppTitle(t *testing.T) {
	for in, want := range map[string]string{
		"ferrybox: web is down":    "web is down",
		"AWS sign-in expired: x":   "AWS sign-in expired: x",
		"ferrybox: ":               "ferrybox: ",
		"ferrybox: a\nb":           "a b",
		"ferrybox (dev): whatever": "ferrybox (dev): whatever",
	} {
		if got := AppTitle(in); got != want {
			t.Errorf("AppTitle(%q) = %q, want %q", in, got, want)
		}
	}
}

// linkAlerter records the page and id of each alert.
type linkAlerter struct {
	mu       sync.Mutex
	sent     []string
	prepared chan struct{}
}

func (l *linkAlerter) Alert(ctx context.Context, title, body string) error {
	return l.AlertLink(ctx, title, body, "", "")
}

func (l *linkAlerter) AlertLink(_ context.Context, title, _, url, id string) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.sent = append(l.sent, title+" | "+url+" | "+id)
	return nil
}

func (l *linkAlerter) Prepare(context.Context) { close(l.prepared) }

func (l *linkAlerter) all() []string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return slices.Clone(l.sent)
}

// addrHost is a daemon host with an HTTP address and a workspace.
type addrHost struct {
	testHost
	ws string
}

func (h addrHost) HTTPAddr() string                         { return "127.0.0.1:7419" }
func (h addrHost) Workspace() daemon.Workspace              { return daemon.Workspace{Dir: h.ws} }
func (addrHost) Status(context.Context) (api.Status, error) { return api.Status{}, nil }

func openTestDB(t *testing.T) *db.DB {
	t.Helper()
	r := db.NewRegistry()
	RegisterMigrations(r)
	d, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), "meta.db"), r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

func TestServiceLinksAlerts(t *testing.T) {
	la := &linkAlerter{prepared: make(chan struct{})}
	var got struct{ ws, version, home string }
	old := serviceAlerter
	serviceAlerter = func(ws, version, home string, _ *slog.Logger) Alerter {
		got.ws, got.version, got.home = ws, version, home
		return la
	}
	t.Cleanup(func() { serviceAlerter = old })

	s := &Service{Version: "0.1.1", Now: func() time.Time { return time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC) }}
	stop, err := s.Start(context.Background(), addrHost{testHost{openTestDB(t), make(chan struct{})}, "/w"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stop(context.Background()) })
	if got.ws != "/w" || got.version != "0.1.1" || got.home != "http://127.0.0.1:7419" {
		t.Errorf("serviceAlerter(%+v)", got)
	}
	select {
	case <-la.prepared:
	case <-time.After(5 * time.Second):
		t.Fatal("Prepare not called")
	}
	ctx := context.Background()
	if err := s.Post(ctx, Event{Kind: ForwardDropped, Title: "ferrybox: forward to db dropped", Link: "/ssh/forwards", Key: "forward:3"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Post(ctx, Event{Kind: HostDown, Title: "ferrybox: web is down", Link: "/ssh/hosts", Key: "host:web", NoRow: true}); err != nil {
		t.Fatal(err)
	}
	s.wg.Wait()
	want := []string{
		"ferrybox: forward to db dropped | http://127.0.0.1:7419/aws/databases | forward:3",
		"ferrybox: web is down | http://127.0.0.1:7419/ssh/hosts | host:web",
	}
	alerts := la.all()
	slices.Sort(alerts) // each alert runs in its own goroutine: any order
	if !slices.Equal(alerts, want) {
		t.Errorf("alerts:\n%q\nwant\n%q", alerts, want)
	}
}

func TestServiceBaseURLOverride(t *testing.T) {
	la := &linkAlerter{prepared: make(chan struct{})}
	s := &Service{Alerter: la, BaseURL: "http://ferrybox.localhost"}
	stop, err := s.Start(context.Background(), addrHost{testHost{openTestDB(t), make(chan struct{})}, "/w"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stop(context.Background()) })
	if err := s.Post(context.Background(), Event{Kind: KeyInstallFailed, Title: "x", Link: "/keys"}); err != nil {
		t.Fatal(err)
	}
	s.wg.Wait()
	if got := la.all(); len(got) != 1 || got[0] != "x | http://ferrybox.localhost/keys | " {
		t.Errorf("alerts = %q", got)
	}
}
