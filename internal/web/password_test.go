package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const oldPassword, newPassword = "dashboard pw", "another password"

// browser is one signed-in browser: its cookie changes with each answer.
type browser struct {
	t      *testing.T
	srv    *httptest.Server
	cookie *http.Cookie
}

func signedInBrowser(t *testing.T, srv *httptest.Server, pw string) *browser {
	t.Helper()
	b := &browser{t: t, srv: srv}
	if code, body := b.do("POST", "/v1/auth/login", `{"password":"`+pw+`"}`); code != http.StatusNoContent {
		t.Fatalf("sign-in: %d %s", code, body)
	}
	return b
}

func (b *browser) do(method, path, body string, hdr ...string) (int, string) {
	b.t.Helper()
	if b.cookie != nil {
		hdr = append(hdr, "Cookie", b.cookie.Name+"="+b.cookie.Value)
	}
	resp, out := do(b.t, b.srv.Client(), method, b.srv.URL+path, body, hdr...)
	if cs := resp.Cookies(); len(cs) == 1 {
		b.cookie = cs[0]
	}
	return resp.StatusCode, out
}

func change(current, next string) string {
	b, _ := json.Marshal(PasswordRequest{Current: current, New: next})
	return string(b)
}

func TestChangePassword(t *testing.T) {
	srv, a := testServer(t, nil)
	var log bytes.Buffer
	a.Log = slog.New(slog.NewTextHandler(&log, &slog.HandlerOptions{Level: slog.LevelDebug}))
	a.SetPassword(context.Background(), oldPassword)
	mine, other := signedInBrowser(t, srv, oldPassword), signedInBrowser(t, srv, oldPassword)

	var said strings.Builder
	refused := func(what string, want int, word, body string) {
		t.Helper()
		code, out := mine.do("POST", "/v1/auth/password", body)
		said.WriteString(out)
		if code != want || !strings.Contains(out, word) {
			t.Errorf("%s: %d %s, want %d %q", what, code, out, want, word)
		}
	}
	// The body, and the rules for a new password (the CLI's), before the
	// current one is checked: none of these costs a try.
	refused("not JSON", 400, "the body must be", `{"current": "`+oldPassword)
	refused("another field", 400, "the body must be", `{"current":"`+oldPassword+`","new":"`+newPassword+`","force":true}`)
	refused("too short", 400, "at least 8 characters", change(oldPassword, "short"))
	refused("too long", 400, "at most 256 characters", change(oldPassword, strings.Repeat("x", 257)))
	if len(a.fails) != 0 {
		t.Errorf("%d tries used", len(a.fails))
	}
	refused("wrong", 403, "password_wrong", change("wrong-"+oldPassword, newPassword))
	refused("missing", 403, "password_wrong", change("", newPassword))
	if len(a.fails) != 2 {
		t.Errorf("%d tries used, want 2", len(a.fails))
	}
	if code, _ := other.do("GET", "/v1/status", ""); code != 200 {
		t.Errorf("a refused change signed a browser out: %d", code)
	}
	// Another page cannot do it, nor a browser that is not signed in.
	if code, _ := mine.do("POST", "/v1/auth/password", change(oldPassword, newPassword), "Sec-Fetch-Site", "cross-site"); code != http.StatusForbidden {
		t.Errorf("cross-site: %d", code)
	}
	nobody := &browser{t: t, srv: srv}
	for _, m := range []string{"POST /v1/auth/password", "GET /v1/auth/sessions", "DELETE /v1/auth/sessions"} {
		method, path, _ := strings.Cut(m, " ")
		if code, _ := nobody.do(method, path, change(oldPassword, newPassword)); code != http.StatusUnauthorized {
			t.Errorf("%s without a session: %d", m, code)
		}
	}

	before := mine.cookie.Value
	code, out := mine.do("POST", "/v1/auth/password", change(oldPassword, newPassword))
	said.WriteString(out)
	if code != 200 || !strings.Contains(out, `"signed_out": 1`) {
		t.Fatalf("change: %d %s", code, out)
	}
	if ck := mine.cookie; ck.Value == before || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode || ck.MaxAge != int(SessionMax/time.Second) {
		t.Errorf("cookie after the change: %+v", ck)
	}
	if code, _ := mine.do("GET", "/v1/status", ""); code != 200 {
		t.Errorf("this browser after the change: %d", code)
	}
	stolen := &browser{t: t, srv: srv, cookie: &http.Cookie{Name: CookieName, Value: before}}
	for what, b := range map[string]*browser{"another browser": other, "this browser's old cookie": stolen} {
		if code, _ := b.do("GET", "/v1/status", ""); code != http.StatusUnauthorized {
			t.Errorf("%s after the change: %d", what, code)
		}
	}
	if code, _ := nobody.do("POST", "/v1/auth/login", `{"password":"`+oldPassword+`"}`); code != http.StatusUnauthorized {
		t.Errorf("old password after the change: %d", code)
	}
	signedInBrowser(t, srv, newPassword)

	// The wrong tries count together with sign-in's: 3 so far.
	refused("wrong again", 403, "password_wrong", change(oldPassword, newPassword))
	nobody.do("POST", "/v1/auth/login", `{"password":"nope nope"}`)
	refused("locked, with the right one", 429, "password_wait", change(newPassword, oldPassword))

	for _, secret := range []string{oldPassword, newPassword, before, mine.cookie.Value} {
		if strings.Contains(log.String(), secret) || strings.Contains(said.String(), secret) {
			t.Errorf("a password or a token is in an answer or the log:\n%s\n%s", said.String(), log.String())
		}
	}
	if !strings.Contains(log.String(), "dashboard password changed") {
		t.Errorf("log:\n%s", log.String())
	}
}

// Over HTTPS the new session goes into the __Host- cookie, as sign-in's does.
func TestChangePasswordHTTPS(t *testing.T) {
	srv, a := testServer(t, nil)
	a.SetPassword(context.Background(), oldPassword)
	https := []string{"X-Forwarded-Proto", "https", "Host", "ferrybox.localhost"}
	b := &browser{t: t, srv: srv}
	b.do("POST", "/v1/auth/login", `{"password":"`+oldPassword+`"}`, https...)
	code, _ := b.do("POST", "/v1/auth/password", change(oldPassword, newPassword), https...)
	if code != 200 || b.cookie.Name != SecureCookieName || !b.cookie.Secure {
		t.Fatalf("%d %+v", code, b.cookie)
	}
	if code, _ := b.do("GET", "/v1/status", "", https...); code != 200 {
		t.Errorf("after the change: %d", code)
	}
}

// Without a password, nothing over HTTP sets the first one, whatever session
// there still is.
func TestChangePasswordIsNotTheFirst(t *testing.T) {
	srv, a := testServer(t, nil)
	ctx := context.Background()
	a.SetPassword(ctx, oldPassword)
	b := signedInBrowser(t, srv, oldPassword)
	if _, err := a.db.Exec(`DELETE FROM dashboard_password`); err != nil {
		t.Fatal(err)
	}
	if code, out := b.do("POST", "/v1/auth/password", change("", newPassword)); code != http.StatusForbidden || !strings.Contains(out, "password_not_set") {
		t.Errorf("%d %s", code, out)
	}
	if _, _, err := a.changePassword(ctx, "", newPassword, ""); !errors.Is(err, ErrPasswordMoved) {
		t.Errorf("changePassword: %v", err)
	}
	if set, _ := a.PasswordSet(ctx); set {
		t.Error("a first password was set over HTTP")
	}
}

// Of two changes at once that both know the password, one wins; the other
// changes nothing.
func TestChangePasswordRace(t *testing.T) {
	a, _ := newAuthT(t)
	ctx := context.Background()
	a.SetPassword(ctx, oldPassword)
	hash, ok, err := a.check(ctx, oldPassword)
	if !ok || err != nil {
		t.Fatal(ok, err)
	}
	var wg sync.WaitGroup
	errs := make([]error, 2)
	for i := range errs {
		wg.Go(func() { _, _, errs[i] = a.changePassword(ctx, hash, newPassword+string(rune('a'+i)), "") })
	}
	wg.Wait()
	if (errs[0] == nil) == (errs[1] == nil) {
		t.Fatalf("errors: %v", errs)
	}
	for i, err := range errs {
		if _, ok, _ := a.check(ctx, newPassword+string(rune('a'+i))); ok != (err == nil) {
			t.Errorf("change %d: error %v, password works %v", i, err, ok)
		}
	}
}

func TestSignOutOthers(t *testing.T) {
	srv, a := testServer(t, nil)
	a.SetPassword(context.Background(), oldPassword)
	mine := signedInBrowser(t, srv, oldPassword)
	others := func(want string) {
		t.Helper()
		if code, out := mine.do("GET", "/v1/auth/sessions", ""); code != 200 || !strings.Contains(out, `"others": `+want) {
			t.Errorf("sessions: %d %s, want %s others", code, out, want)
		}
	}
	others("0")
	one, two := signedInBrowser(t, srv, oldPassword), signedInBrowser(t, srv, oldPassword)
	// One that ran out does not count.
	a.db.Exec(`INSERT INTO dashboard_sessions (token_hash, created_at, seen_at) VALUES (x'00', 1, 1)`)
	others("2")
	if code, out := mine.do("DELETE", "/v1/auth/sessions", ""); code != 200 || !strings.Contains(out, `"signed_out": 2`) {
		t.Errorf("sign out: %d %s", code, out)
	}
	others("0")
	for _, b := range []*browser{one, two} {
		if code, _ := b.do("GET", "/v1/status", ""); code != http.StatusUnauthorized {
			t.Errorf("another browser: %d", code)
		}
	}
}
