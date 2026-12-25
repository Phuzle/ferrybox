package notify

import (
	"context"
	"encoding/json"
	"log/slog"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
)

// pagesTable is testdata/pages.json, which web/test/shell.test.ts runs
// against notificationPage too.
type pagesTable struct {
	Pages   []string `json:"pages"`
	Details []string `json:"details"`
	Cases   []struct {
		Kind Kind   `json:"kind"`
		Link string `json:"link"`
		Want string `json:"want"`
	} `json:"cases"`
}

func TestPage(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("testdata", "pages.json"))
	if err != nil {
		t.Fatal(err)
	}
	var tab pagesTable
	if err := json.Unmarshal(b, &tab); err != nil {
		t.Fatal(err)
	}
	if got := slices.Sorted(maps.Keys(pages)); !slices.Equal(got, tab.Pages) {
		t.Errorf("pages %v, the table has %v", got, tab.Pages)
	}
	if got := slices.Sorted(slices.Values(details)); !slices.Equal(got, tab.Details) {
		t.Errorf("details %v, the table has %v", got, tab.Details)
	}
	for _, c := range tab.Cases {
		if got := Page(Event{Kind: c.Kind, Link: c.Link}); got != c.Want {
			t.Errorf("Page(%s, %q) = %q, want %q", c.Kind, c.Link, got, c.Want)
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

func (h addrHost) DashboardURL() string                     { return "http://127.0.0.1:7419" }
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
	if err := s.Post(ctx, Event{Kind: ForwardDropped, Title: "ferrybox: forward to db dropped", Link: "/tunnels/3", Key: "forward:3"}); err != nil {
		t.Fatal(err)
	}
	if err := s.Post(ctx, Event{Kind: HostDown, Title: "ferrybox: web is down", Link: "/ssh/hosts", Key: "host:web", NoRow: true}); err != nil {
		t.Fatal(err)
	}
	s.wg.Wait()
	want := []string{
		"ferrybox: forward to db dropped | http://127.0.0.1:7419/tunnels/3 | forward:3",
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

// A host's setup has a page below the host's own. Not in pages.json until the
// dashboard's links.ts knows it too.
func TestSetupPage(t *testing.T) {
	for link, want := range map[string]string{
		"/ssh/hosts/vps/setup?run=0123456789abcdef": "/ssh/hosts/vps/setup?run=0123456789abcdef",
		"/ssh/hosts/a%20b/setup":                    "/ssh/hosts/a%20b/setup",
		"/ssh/hosts/../setup":                       "/ssh/hosts",
		"/ssh/hosts//setup":                         "/ssh/hosts",
		"/ssh/hosts/a/b/setup":                      "/ssh/hosts",
		"/ssh/hosts/vps/setup/x":                    "/ssh/hosts",
		"/keys/x/setup":                             "/ssh/hosts",
		"":                                          "/ssh/hosts",
	} {
		if got := Page(Event{Kind: SetupFailed, Link: link}); got != want {
			t.Errorf("Page(%q) = %q, want %q", link, got, want)
		}
	}
}
