package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
)

// fakeHost stands in for a host (as appstest.Host will): the longest argv
// prefix that has an answer gives it; anything else fails.
type fakeHost struct {
	name    string
	mu      sync.Mutex
	answers map[string]func(argv []string) ([]byte, error)
	stream  string
	calls   [][]string
}

func newFakeHost(name string) *fakeHost {
	return &fakeHost{name: name, answers: map[string]func([]string) ([]byte, error){}}
}

func (h *fakeHost) on(prefix string, f func([]string) ([]byte, error)) { h.answers[prefix] = f }
func (h *fakeHost) answer(prefix, out string) {
	h.on(prefix, func([]string) ([]byte, error) { return []byte(out), nil })
}

func (h *fakeHost) Host() string { return h.name }

func (h *fakeHost) Run(_ context.Context, argv []string, _ []byte) ([]byte, error) {
	h.mu.Lock()
	h.calls = append(h.calls, slices.Clone(argv))
	h.mu.Unlock()
	line := strings.Join(argv, " ")
	best := ""
	for p := range h.answers {
		if strings.HasPrefix(line, p) && len(p) > len(best) {
			best = p
		}
	}
	if best == "" {
		return nil, fmt.Errorf("no answer for %q", line)
	}
	return h.answers[best](argv)
}

func (h *fakeHost) Stream(_ context.Context, argv []string, w io.Writer) error {
	h.mu.Lock()
	h.calls = append(h.calls, slices.Clone(argv))
	h.mu.Unlock()
	_, err := io.Copy(w, strings.NewReader(h.stream))
	return err
}

func (h *fakeHost) ran(prefix string) [][]string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out [][]string
	for _, c := range h.calls {
		if strings.HasPrefix(strings.Join(c, " "), prefix) {
			out = append(out, c)
		}
	}
	return out
}

// container is one container for docker ps and inspect.
type container struct {
	id, name, state string
	labels          map[string]string
}

// docker makes h answer docker ps and inspect with cs.
func (h *fakeHost) docker(cs ...container) {
	var ps bytes.Buffer
	for _, c := range cs {
		json.NewEncoder(&ps).Encode(listed{ID: c.id, Names: c.name, State: c.state, Status: "Up 1 hour",
			App: c.labels[apps.LabelApp], Environment: c.labels[apps.LabelEnvironment], Service: c.labels[apps.LabelService], Version: c.labels[apps.LabelVersion]})
	}
	h.answer("docker ps", ps.String())
	h.on("docker inspect", func(argv []string) ([]byte, error) {
		var out bytes.Buffer
		for _, id := range argv[6:] {
			fmt.Fprintf(&out, "%s 2026-12-29T09:00:00Z\n", id)
		}
		return out.Bytes(), nil
	})
}

func labels(app, env, service, version string) map[string]string {
	l := map[string]string{apps.LabelApp: app, apps.LabelEnvironment: env, apps.LabelService: service}
	if version != "" {
		l[apps.LabelVersion] = version
	}
	return l
}

func cid(n int) string { return fmt.Sprintf("%064x", n) }

// fakeDaemonHost is a daemon.Host for Start.
type fakeDaemonHost struct{}

func (fakeDaemonHost) Workspace() daemon.Workspace { return daemon.Workspace{} }
func (fakeDaemonHost) DB() *db.DB                  { return &db.DB{} }
func (fakeDaemonHost) Logger() *slog.Logger        { return slog.New(slog.DiscardHandler) }
