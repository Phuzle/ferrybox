package serversetup

import (
	"bytes"
	"context"
	"encoding/json"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/web"
)

const startPath = "/v1/hosts/vps/setup/runs"

// send is one request to h, with the answer as it went out.
func (e *env) send(h http.Handler, method, path string, body any) *httptest.ResponseRecorder {
	e.t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		e.t.Fatal(err)
	}
	w := httptest.NewRecorder()
	r := httptest.NewRequest(method, path, bytes.NewReader(b))
	if e.cookie != nil {
		r.AddCookie(e.cookie)
	}
	h.ServeHTTP(w, r)
	return w
}

// starts is how many setups there are.
func (e *env) starts() int {
	e.t.Helper()
	_, runs, err := e.s.Of(context.Background(), "vps")
	if err != nil {
		e.t.Fatal(err)
	}
	return len(runs)
}

// A start from the dashboard needs its password again. A wrong one costs a
// try, of the same count as sign-in's, and not the token.
func TestPasswordAgain(t *testing.T) {
	e, _ := realTime(t)
	now := time.Now()
	e.auth.Now = func() time.Time { return now }
	e.signIn()
	dash := web.Handler(api.NewHTTPHandler(backend{}, e.s.Routes()...), e.auth, nil)
	var said strings.Builder // every answer
	post := func(path string, body any) (int, string, http.Header) {
		t.Helper()
		w := e.send(dash, "POST", path, body)
		said.WriteString(w.Body.String())
		for k, v := range w.Header() {
			said.WriteString(k + strings.Join(v, " "))
		}
		var got struct{ Code string }
		json.Unmarshal(w.Body.Bytes(), &got)
		return w.Code, got.Code, w.Header()
	}
	ask := func() string {
		t.Helper()
		w := e.send(dash, "POST", startPath, req("updates")) // the question needs no password
		var a Ask
		if json.Unmarshal(w.Body.Bytes(), &a); w.Code != http.StatusConflict || a.Confirm == "" {
			t.Fatalf("%d %s", w.Code, w.Body)
		}
		said.WriteString(w.Body.String())
		return startPath + "?confirm=" + a.Confirm
	}
	wrongPassword := "wrong-" + dashboardPassword
	wrong := func(what string, code int, word string, path string, body any) {
		t.Helper()
		if c, got, h := post(path, body); c != code || got != word || (code == http.StatusTooManyRequests) != (h.Get("Retry-After") != "") {
			t.Errorf("%s: %d %q, want %d %q", what, c, got, code, word)
		}
		if n := e.starts(); n != 0 {
			t.Fatalf("%s: started", what)
		}
	}

	start := ask()
	wrong("no password", 403, "password_wrong", start, req("updates"))
	wrong("another password", 403, "password_wrong", start, confirmed(req("updates"), wrongPassword))
	wrong("a huge one", 403, "password_wrong", start, confirmed(req("updates"), strings.Repeat("x", 5000)))
	// Two more at sign-in, and both are locked: one count.
	for range 2 {
		if c, _, _ := post("/v1/auth/login", web.LoginRequest{Password: wrongPassword}); c != http.StatusUnauthorized {
			t.Errorf("sign-in: %d", c)
		}
	}
	wrong("too many", 429, "password_wait", start, confirmed(req("updates"), dashboardPassword))
	if c, _, _ := post("/v1/auth/login", web.LoginRequest{Password: dashboardPassword}); c != http.StatusTooManyRequests {
		t.Errorf("sign-in after the setup's wrong tries: %d", c)
	}

	// The other way round: wrong tries here lock sign-in too.
	now = now.Add(2 * time.Minute)
	for range 5 {
		wrong("again", 403, "password_wrong", start, confirmed(req("updates"), wrongPassword))
	}
	if c, _, _ := post("/v1/auth/login", web.LoginRequest{Password: dashboardPassword}); c != http.StatusTooManyRequests {
		t.Errorf("starts are a way around the limit: %d", c)
	}

	// The token is still good, once.
	now = now.Add(2 * time.Minute)
	if c, word, _ := post(start, confirmed(req("updates"), dashboardPassword)); c != http.StatusAccepted {
		t.Fatalf("%d %s", c, word)
	}
	_, runs, _ := e.s.Of(context.Background(), "vps")
	run := e.wait(runs[0].ID, 20*time.Second)
	if c, word, _ := post(start, confirmed(req("updates"), dashboardPassword)); c != http.StatusConflict || word != "confirm_stale" {
		t.Errorf("a used token: %d %s", c, word)
	}
	if run.State != RunDone {
		t.Fatalf("%s %s", states(run), run.Error)
	}

	// The passwords are nowhere. The one that is wrong holds the right one.
	for _, p := range []string{"/v1/setup-runs/" + run.ID, "/v1/hosts/vps/setup", "/v1/setup-runs/" + run.ID + "/log?step=updates"} {
		said.WriteString(e.send(dash, "GET", p, nil).Body.String())
	}
	b, _ := json.Marshal([]any{e.s.Activity(), e.rec.notes, e.rec.lines, e.rec.kinds})
	for where, text := range map[string]string{"an answer": said.String(), "the log": e.log.String(), "activity, alerts or the timeline": string(b)} {
		if text == "" || strings.Contains(text, dashboardPassword) {
			t.Errorf("the password is in %s, or that is empty", where)
		}
	}
	if !strings.Contains(e.log.String(), "wrong password") {
		t.Error("wrong tries are not logged")
	}
	files := 0
	err := filepath.WalkDir(e.dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return err
		}
		b, err := os.ReadFile(p)
		if files++; bytes.Contains(b, []byte(dashboardPassword)) {
			t.Errorf("the password is in %s", p)
		}
		return err
	})
	if err != nil || files < 2 {
		t.Errorf("%d files, %v", files, err)
	}
}

func TestPasswordNotSet(t *testing.T) {
	e, _ := setup(t)
	e.signIn()
	dash := web.Handler(api.NewHTTPHandler(backend{}, e.s.Routes()...), e.auth, nil)
	if _, err := e.h.d.Exec(`DELETE FROM dashboard_password`); err != nil {
		t.Fatal(err)
	}
	for _, pw := range []string{"", dashboardPassword} {
		if w := e.send(dash, "POST", startPath+"?confirm=x", confirmed(req("updates"), pw)); w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "password_not_set") {
			t.Errorf("%d %s", w.Code, w.Body)
		}
	}
	// Without a session the route is not reached at all, and HTTP without
	// the dashboard's handler refuses.
	e.cookie = nil
	if w := e.send(dash, "POST", startPath+"?confirm=x", confirmed(req("updates"), dashboardPassword)); w.Code != http.StatusUnauthorized {
		t.Errorf("no session: %d", w.Code)
	}
	if w := e.send(api.NewHTTPHandler(backend{}, e.s.Routes()...), "POST", startPath+"?confirm=x", req("updates")); w.Code != http.StatusInternalServerError {
		t.Errorf("no handler: %d", w.Code)
	}
	if e.starts() != 0 {
		t.Error("started")
	}
}

// The unix socket (the CLI) asks for no password. Resume and cancel ask for
// none on the dashboard either: that is TestRoutes.
func TestSocketNeedsNoPassword(t *testing.T) {
	e, _ := setup(t)
	sock := api.NewHandler(backend{}, e.s.Routes()...)
	var a Ask
	w := e.send(sock, "POST", startPath, req("updates"))
	if json.Unmarshal(w.Body.Bytes(), &a); w.Code != http.StatusConflict || a.Confirm == "" {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var run Run
	w = e.send(sock, "POST", startPath+"?confirm="+a.Confirm, req("updates"))
	if json.Unmarshal(w.Body.Bytes(), &run); w.Code != http.StatusAccepted {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	e.wait(run.ID, 20*time.Second)
}
