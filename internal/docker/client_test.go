package docker

import (
	"context"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeDocker serves h on a unix socket, and gives back a client for it.
func fakeDocker(t *testing.T, h http.Handler) *Client {
	t.Helper()
	// t.TempDir can be too long for a socket's path on macOS.
	dir, err := os.MkdirTemp("", "fbd")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "d.sock")
	serveSocket(t, path, h)
	c := NewClient(path)
	t.Cleanup(c.Close)
	return c
}

// serveSocket serves h on a unix socket at path.
func serveSocket(t testing.TB, path string, h http.Handler) *http.Server {
	t.Helper()
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false) // a dead one leaves its file
	srv := &http.Server{Handler: h}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return srv
}

func short(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	t.Cleanup(cancel)
	return ctx
}

func TestClient(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /_ping", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "OK") })
	mux.HandleFunc("GET /v1.44/containers/json", func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("all") != "1" {
			t.Errorf("query = %q", r.URL.RawQuery)
		}
		io.WriteString(w, `[{"Id":"abc"}]`)
	})
	mux.HandleFunc("POST /v1.44/containers/abc/start", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNotModified) })
	mux.HandleFunc("POST /v1.44/containers/create", func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusConflict)
		io.WriteString(w, `{"message":"the name is taken"}`)
	})
	c := fakeDocker(t, mux)
	if err := c.Ping(short(t)); err != nil {
		t.Fatal(err)
	}
	var got []struct{ Id string }
	if err := c.Get(short(t), "/containers/json", map[string][]string{"all": {"1"}}, &got); err != nil || len(got) != 1 || got[0].Id != "abc" {
		t.Fatalf("got %v, %v", got, err)
	}
	if err := c.Do(short(t), http.MethodPost, "/containers/abc/start", nil, nil, nil); err != nil {
		t.Errorf("started already: %v", err)
	}
	if err := c.Do(short(t), http.MethodPost, "/containers/create", nil, map[string]string{"Image": "x"}, nil); !IsConflict(err) || err.Error() != "the name is taken" {
		t.Errorf("err = %v", err)
	}
	if err := c.Get(short(t), "/containers/nope/json", nil, nil); !IsNotFound(err) {
		t.Errorf("err = %v", err)
	}
}

// A dead tunnel's socket takes the connection and says nothing.
func TestPingSilentSocket(t *testing.T) {
	block := make(chan struct{})
	t.Cleanup(func() { close(block) })
	c := fakeDocker(t, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}))
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := c.Ping(ctx); err == nil || strings.Contains(err.Error(), "http://") {
		t.Errorf("err = %v", err)
	}
}

func TestPingNoSocket(t *testing.T) {
	c := NewClient(filepath.Join(t.TempDir(), "none.sock"))
	if err := c.Ping(short(t)); err == nil {
		t.Error("no error")
	}
}
