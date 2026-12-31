// Package appstest has stand-ins for testing the parts of Apps without a
// host: a Store on a temporary database with an in-memory secret store, a
// Host that answers commands as a test tells it to, and a Proxy that keeps
// what it was given. Nothing here connects anywhere.
package appstest

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// Store gives an empty apps.Store on a new database in t's temporary folder,
// with an in-memory secret store (st.Secrets). It is closed when t ends.
func Store(t testing.TB) *apps.Store {
	t.Helper()
	r := db.NewRegistry()
	r.Register(apps.MigrationDomain, apps.Migrations()...)
	d, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), db.FileName), r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return &apps.Store{DB: d.DB, Secrets: store.NewMemory()}
}

// Handler answers a command on the stand-in Host.
type Handler func(argv []string, stdin []byte) (stdout []byte, err error)

// Host is a stand-in host (apps.HostLink). Files live in memory; a command
// is answered by the handler of the longest matching prefix that the test
// set with On, Answer or Fail, and any other command fails with code 127.
// Every command is recorded. Safe for concurrent use.
type Host struct {
	name string

	mu       sync.Mutex
	files    map[string]File
	handlers map[string]Handler // by prefix, joined with "\x00"
	calls    [][]string
	down     bool
}

// File is a file on the stand-in Host.
type File struct {
	Data []byte
	Mode fs.FileMode
}

var _ apps.HostLink = (*Host)(nil)

// NewHost gives a stand-in host named name ("app-1").
func NewHost(name string) *Host {
	return &Host{name: name, files: map[string]File{}, handlers: map[string]Handler{}}
}

// Host is its name.
func (h *Host) Host() string { return h.name }

func key(argv []string) string { return strings.Join(argv, "\x00") }

// On answers every command that starts with prefix with f.
func (h *Host) On(prefix []string, f Handler) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.handlers[key(prefix)] = f
}

// Answer answers every command that starts with prefix with stdout.
func (h *Host) Answer(prefix []string, stdout string) {
	h.On(prefix, func([]string, []byte) ([]byte, error) { return []byte(stdout), nil })
}

// Fail fails every command that starts with prefix with code and stderr.
func (h *Host) Fail(prefix []string, code int, stderr string) {
	h.On(prefix, func(argv []string, _ []byte) ([]byte, error) {
		return nil, &apps.RunError{Argv: argv, Code: code, Stderr: stderr}
	})
}

// SetDown makes the host stop answering (true) or answer again.
func (h *Host) SetDown(down bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.down = down
}

// Calls gives every command run so far, in order.
func (h *Host) Calls() [][]string {
	h.mu.Lock()
	defer h.mu.Unlock()
	out := make([][]string, len(h.calls))
	for i, c := range h.calls {
		out[i] = slices.Clone(c)
	}
	return out
}

// Ran says whether a command that starts with prefix was run.
func (h *Host) Ran(prefix ...string) bool {
	for _, c := range h.Calls() {
		if len(c) >= len(prefix) && slices.Equal(c[:len(prefix)], prefix) {
			return true
		}
	}
	return false
}

// Run answers argv (apps.HostLink).
func (h *Host) Run(ctx context.Context, argv []string, stdin []byte) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	h.mu.Lock()
	if h.down {
		h.mu.Unlock()
		return nil, fmt.Errorf("%s: %w", h.name, apps.ErrNoAnswer)
	}
	h.calls = append(h.calls, slices.Clone(argv))
	var f Handler
	for n := len(argv); n >= 0 && f == nil; n-- {
		f = h.handlers[key(argv[:n])]
	}
	h.mu.Unlock()
	if f == nil {
		return nil, &apps.RunError{Argv: argv, Code: 127, Stderr: "stand-in host: no answer set for " + strings.Join(argv, " ")}
	}
	return f(argv, stdin)
}

// Stream answers argv as Run does and writes the answer to w.
func (h *Host) Stream(ctx context.Context, argv []string, w io.Writer) error {
	out, err := h.Run(ctx, argv, nil)
	if len(out) > 0 {
		if _, werr := w.Write(out); werr != nil && err == nil {
			err = werr
		}
	}
	return err
}

// ReadFile reads a file of the stand-in host.
func (h *Host) ReadFile(ctx context.Context, path string) ([]byte, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.down {
		return nil, fmt.Errorf("%s: %w", h.name, apps.ErrNoAnswer)
	}
	f, ok := h.files[path]
	if !ok {
		return nil, &fs.PathError{Op: "open", Path: path, Err: fs.ErrNotExist}
	}
	return bytes.Clone(f.Data), nil
}

// WriteFile writes a file of the stand-in host.
func (h *Host) WriteFile(ctx context.Context, path string, data []byte, mode fs.FileMode) error {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.down {
		return fmt.Errorf("%s: %w", h.name, apps.ErrNoAnswer)
	}
	h.files[path] = File{Data: bytes.Clone(data), Mode: mode}
	return nil
}

// File gives a file as written, for a test to look at.
func (h *Host) File(path string) (File, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	f, ok := h.files[path]
	return File{Data: bytes.Clone(f.Data), Mode: f.Mode}, ok
}

// Files gives the paths of every file, sorted.
func (h *Host) Files() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return slices.Sorted(maps.Keys(h.files))
}

// Proxy is a stand-in apps.Proxy. SiteFile makes a short, stable text (not
// a real Caddyfile); Load keeps the files per host, with nil content as a
// removed file; Check answers from Checks (default: ok, ports open);
// Certificates from Certs. Set the fields before use, or under Lock.
type Proxy struct {
	sync.Mutex
	// Refuse, when set, makes the next Load fail with it and change nothing,
	// as Caddy does with a config it refuses.
	Refuse error
	// Checks are the answers of Check, by domain.
	Checks map[string]apps.DomainCheck
	// Certs are the answers of Certificates, by host.
	Certs map[string][]apps.Certificate
	// Now is the time in a check; nil is time.Now.
	Now func() time.Time

	sites map[string]map[string][]byte // by host, then file name
	loads int
}

var _ apps.Proxy = (*Proxy)(nil)

// SiteFile gives <app>_<env>.caddy with one line per domain.
func (p *Proxy) SiteFile(ctx context.Context, s apps.Site) (string, []byte, error) {
	var b strings.Builder
	fmt.Fprintf(&b, "# %s %s\n", s.App, s.Environment)
	for _, d := range s.Domains {
		switch {
		case d.RedirectTo != "":
			fmt.Fprintf(&b, "%s redirect %s", d.Name, d.RedirectTo)
		case slices.Contains(s.Updating, d.Service):
			fmt.Fprintf(&b, "%s updating %s", d.Name, d.Service)
		default:
			ups := slices.Clone(s.Upstreams[d.Service])
			sort.Strings(ups)
			fmt.Fprintf(&b, "%s proxy %s", d.Name, strings.Join(ups, " "))
		}
		if d.HTTP {
			b.WriteString(" http")
		}
		if d.Password {
			b.WriteString(" password")
		}
		b.WriteString("\n")
	}
	return fmt.Sprintf("%s_%s.caddy", s.App, s.Environment), []byte(b.String()), nil
}

// Load keeps files for host, unless Refuse is set.
func (p *Proxy) Load(ctx context.Context, host apps.HostRef, files map[string][]byte) error {
	p.Lock()
	defer p.Unlock()
	if err := p.Refuse; err != nil {
		p.Refuse = nil
		return err
	}
	if p.sites == nil {
		p.sites = map[string]map[string][]byte{}
	}
	if p.sites[host.Host] == nil {
		p.sites[host.Host] = map[string][]byte{}
	}
	for name, content := range files {
		if content == nil {
			delete(p.sites[host.Host], name)
		} else {
			p.sites[host.Host][name] = bytes.Clone(content)
		}
	}
	p.loads++
	return nil
}

// Check answers from Checks.
func (p *Proxy) Check(ctx context.Context, host apps.HostRef, domain string) (apps.DomainCheck, error) {
	p.Lock()
	defer p.Unlock()
	if c, ok := p.Checks[domain]; ok {
		return c, nil
	}
	now := time.Now
	if p.Now != nil {
		now = p.Now
	}
	return apps.DomainCheck{State: "ok", Ports: true, Checked: now()}, nil
}

// Certificates answers from Certs.
func (p *Proxy) Certificates(ctx context.Context, host apps.HostRef) ([]apps.Certificate, error) {
	p.Lock()
	defer p.Unlock()
	return slices.Clone(p.Certs[host.Host]), nil
}

// Sites gives the site files Caddy has on host now.
func (p *Proxy) Sites(host string) map[string][]byte {
	p.Lock()
	defer p.Unlock()
	return maps.Clone(p.sites[host])
}

// Loads is how many loads worked.
func (p *Proxy) Loads() int {
	p.Lock()
	defer p.Unlock()
	return p.loads
}
