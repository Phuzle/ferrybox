package ops

import (
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

func (r *rig) save(rev int, cs ...apps.VariableChange) int {
	r.t.Helper()
	n, err := r.st.SaveVariables(context.Background(), r.envID, rev, cs)
	if err != nil {
		r.t.Fatal(err)
	}
	return n
}

// 1. A second workspace (empty database, same Keychain service) starts.
func TestRev118SweepOtherWorkspace(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	r.save(0, apps.VariableChange{Name: "TOKEN", Value: secretValue, Secret: true})
	reg := db.NewRegistry()
	reg.Register(apps.MigrationDomain, apps.Migrations()...)
	conn, err := db.OpenFile(ctx, filepath.Join(t.TempDir(), db.FileName), reg)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	// Adapted after the base's change: Sweep gives only an error and works
	// through the second workspace's own store.
	second := &Service{DB: conn.DB, Secrets: r.st.Secrets, Record: &apps.Store{DB: conn.DB, Secrets: r.st.Secrets}}
	err = second.Sweep(ctx)
	if _, e := r.st.Secrets.Get(apps.EnvSecretID(r.inst(), r.envID, 1)); errors.Is(e, store.ErrNotFound) {
		t.Errorf("LOST: second workspace swept (err %v); first: Values -> %v", err, func() error { _, e := r.st.Values(ctx, r.envID, 1); return e }())
	}
}

// 2. On a locked page, undo to a revision where the name was still plain.
func TestRev118UndoShowsSecretLocked(t *testing.T) {
	r := newRig(t)
	r.save(0, apps.VariableChange{Name: "TOKEN", Value: secretValue})
	r.save(1, apps.VariableChange{Name: "TOKEN", Value: secretValue, Secret: true})
	r.unlocked = false
	if w := r.do(r.web, "GET", env+"/variables", nil); strings.Contains(w.Body.String(), secretValue) {
		t.Fatal("shown before")
	}
	if w := r.do(r.web, "GET", env+"/variables/history", nil); strings.Contains(w.Body.String(), secretValue) {
		t.Fatal("history shows it before")
	}
	w := r.do(r.web, "POST", env+"/variables/undo", map[string]any{"revision": 2, "to": 1})
	if w.Code == 200 && strings.Contains(w.Body.String(), secretValue) {
		t.Errorf("LEAK on a locked page: %s", w.Body)
	}
}

func (r *rig) logOf(stream string) string {
	r.host.stream = stream
	return r.do(r.web, "GET", env+"/logs?service=web", nil).Body.String()
}

// 3. What the hiding misses.
func TestRev118Hiding(t *testing.T) {
	const at = "2026-12-29T10:00:00Z "
	t.Run("multi-line", func(t *testing.T) {
		r := newRig(t)
		r.save(0, apps.VariableChange{Name: "K", Value: "BEGIN\nabcdefgh-one\nabcdefgh-two\nEND", Secret: true})
		if b := r.logOf(at + "BEGIN\n" + at + "abcdefgh-one\n" + at + "abcdefgh-two\n"); strings.Contains(b, "abcdefgh-one") {
			t.Error("LEAK multi-line value")
		}
	})
	t.Run("trailing newline", func(t *testing.T) {
		r := newRig(t)
		r.save(0, apps.VariableChange{Name: "K", Value: secretValue + "\n", Secret: true})
		if b := r.logOf(at + "token " + secretValue + "\n"); strings.Contains(b, secretValue) {
			t.Error("LEAK value saved with a newline at its end")
		}
	})
	t.Run("json", func(t *testing.T) {
		r := newRig(t)
		r.save(0, apps.VariableChange{Name: "K", Value: `pa"ss-word-xyz`, Secret: true})
		if b := r.logOf(at + `{"k":"pa\"ss-word-xyz"}` + "\n"); strings.Contains(b, "ss-word-xyz") {
			t.Error("LEAK json-escaped value")
		}
	})
	t.Run("base64", func(t *testing.T) {
		t.Skip("accepted limit (review 118, point 5): encodings are not found; the guide says so")
		r := newRig(t)
		r.save(0, apps.VariableChange{Name: "K", Value: secretValue, Secret: true})
		enc := base64.StdEncoding.EncodeToString([]byte(secretValue))
		if b := r.logOf(at + enc + "\n"); strings.Contains(b, enc) {
			t.Error("LEAK base64 value (accepted limit?)")
		}
	})
	t.Run("version being deployed", func(t *testing.T) {
		// v1 live with rev 0; v2 made with rev 1 starts and keeps failing;
		// the user changes the secret again (rev 2) and looks at the log.
		r := newRig(t)
		r.save(0, apps.VariableChange{Name: "K", Value: secretValue, Secret: true})
		r.addVersion(1, false)
		r.save(1, apps.VariableChange{Name: "K", Value: "another-value-now", Secret: true})
		r.host.docker(container{cid(1), "shop_production_web_v1", "exited", labels("shop", "production", "web", "1")},
			container{cid(3), "shop_production_web_v2", "running", labels("shop", "production", "web", "2")})
		if b := r.logOf(at + "cannot log in with " + secretValue + "\n"); strings.Contains(b, secretValue) {
			t.Error("LEAK value of the version whose log is read")
		}
	})
}

// 4. Restart while the helper switches (or after a lost connection).
func TestRev118RestartDuringSwitch(t *testing.T) {
	r := newRig(t)
	r.addVersion(0, false)
	if _, err := r.st.AddDeployment(context.Background(), r.envID, apps.Deployment{Host: "app-1", From: 1, To: 2, State: apps.StateSwitching}); err != nil {
		t.Fatal(err)
	}
	r.host.docker(container{cid(1), "shop_production_web_v1", "exited", labels("shop", "production", "web", "1")},
		container{cid(3), "shop_production_web_v2", "running", labels("shop", "production", "web", "2")})
	w := r.do(r.web, "POST", env+"/services/web/restart", nil)
	if w.Code == 200 {
		t.Errorf("STARTED the stopped old version beside the new one: %v", r.host.ran("docker restart"))
	}
}

// floodHost writes without end until its context is done, as ssh does.
type floodHost struct {
	*fakeHost
	ended chan struct{}
}

func (h floodHost) Stream(ctx context.Context, _ []string, w io.Writer) error {
	defer close(h.ended)
	for ctx.Err() == nil {
		if _, err := io.WriteString(w, "2026-12-29T10:00:00Z "+strings.Repeat("x", 4000)+"\n"); err != nil {
			return err
		}
	}
	return ctx.Err()
}

// 5. The page goes while a container writes much.
func TestRev118StreamLeak(t *testing.T) {
	r := newRig(t)
	leaked := 0
	for range 10 {
		fh := floodHost{r.host, make(chan struct{})}
		r.s.Link = func(context.Context, string) (Host, error) { return fh, nil }
		srv := httptest.NewServer(r.web)
		ctx, cancel := context.WithCancel(context.Background())
		req, _ := http.NewRequestWithContext(ctx, "GET", srv.URL+env+"/logs?service=web", nil)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		io.CopyN(io.Discard, resp.Body, 100_000)
		cancel()
		resp.Body.Close()
		srv.Close()
		select {
		case <-fh.ended:
		case <-time.After(2 * time.Second):
			leaked++
		}
	}
	if leaked > 0 {
		buf := make([]byte, 1<<20)
		s := string(buf[:runtime.Stack(buf, true)])
		t.Errorf("LEAK: %d of 10 host streams never ended (%d goroutines in floodHost.Stream)", leaked, strings.Count(s, "floodHost.Stream("))
	}
}

// 6. One labelled container goes between `docker ps` and `docker inspect`.
func TestRev118InspectRace(t *testing.T) {
	r := newRig(t)
	r.host.on("docker inspect", func([]string) ([]byte, error) {
		return nil, &apps.RunError{Argv: []string{"docker"}, Code: 1, Stderr: "Error: No such container"}
	})
	if w := r.do(r.web, "GET", env+"/logs?service=web", nil); w.Code != 200 {
		t.Errorf("one vanished container: %d %s", w.Code, w.Body)
	}
}

// 7. More than the daemon needs: a restart of a job runs it again.
func TestRev118RestartJob(t *testing.T) {
	r := newRig(t)
	v, err := r.st.AddVersion(context.Background(), r.envID, apps.Version{Compose: "with job", Services: []apps.Service{webSvc, {Name: "migrate", Kind: apps.KindJob}}})
	if err != nil {
		t.Fatal(err)
	}
	r.setCurrent(v.Number)
	r.host.docker(container{cid(4), "shop_production_migrate_v2", "exited", labels("shop", "production", "migrate", "2")})
	if w := r.do(r.web, "POST", env+"/services/migrate/restart", nil); w.Code == 200 {
		t.Errorf("ran a finished job again: %v", r.host.ran("docker restart"))
	}
}
