package web

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/db"
)

func newAuthT(t *testing.T) (*Auth, *time.Time) {
	t.Helper()
	r := db.NewRegistry()
	RegisterMigrations(r)
	d, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), "meta.db"), r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	a := NewAuth(d.DB)
	now := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	a.Now = func() time.Time { return now }
	return a, &now
}

func TestHashAndVerify(t *testing.T) {
	h, err := hashPassword("correct horse")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(h, "$argon2id$v=19$m=65536,t=3,p=4$") {
		t.Errorf("hash = %q", h)
	}
	if h2, _ := hashPassword("correct horse"); h2 == h {
		t.Error("two hashes of one password are equal: no salt?")
	}
	if ok, err := verifyPassword(h, "correct horse"); !ok || err != nil {
		t.Errorf("right password: %v %v", ok, err)
	}
	if ok, err := verifyPassword(h, "correct horsf"); ok || err != nil {
		t.Errorf("wrong password: %v %v", ok, err)
	}
	for _, bad := range []string{"", "plain", "$argon2i$v=19$m=65536,t=3,p=4$c2FsdHNhbHQ$aGFzaA", "$argon2id$v=19$m=99999999,t=3,p=4$c2FsdHNhbHRzYWx0$aGFzaGhhc2hoYXNoaGFzaA",
		strings.Replace(h, "t=3", "t=0", 1), h + "$x"} {
		if _, err := verifyPassword(bad, "x"); err == nil {
			t.Errorf("damaged hash %q accepted", bad)
		}
	}
}

func TestCheckPassword(t *testing.T) {
	for pw, ok := range map[string]bool{"": false, "1234567": false, "12345678": true, "ünïcødé!": true, strings.Repeat("x", 256): true, strings.Repeat("x", 257): false, "abcdefg\xff": false} {
		if err := CheckPassword(pw); (err == nil) != ok {
			t.Errorf("CheckPassword(%q) = %v", pw, err)
		}
	}
}

func TestLoginAndSessions(t *testing.T) {
	a, now := newAuthT(t)
	ctx := context.Background()
	if set, err := a.PasswordSet(ctx); set || err != nil {
		t.Fatalf("PasswordSet before: %v %v", set, err)
	}
	if _, err := a.Login(ctx, "anything"); !errors.Is(err, ErrNoPassword) {
		t.Fatalf("login before a password: %v", err)
	}
	if err := a.SetPassword(ctx, "short"); err == nil {
		t.Fatal("short password accepted")
	}
	if err := a.SetPassword(ctx, "first password"); err != nil {
		t.Fatal(err)
	}
	if set, _ := a.PasswordSet(ctx); !set {
		t.Fatal("PasswordSet after = false")
	}
	if _, err := a.Login(ctx, "wrong password"); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("wrong password: %v", err)
	}
	tok, err := a.Login(ctx, "first password")
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{"", "x", tok + "x", strings.Repeat("A", 43)} {
		if ok, err := a.Session(ctx, bad); ok || err != nil {
			t.Errorf("Session(%q) = %v %v", bad, ok, err)
		}
	}
	if ok, err := a.Session(ctx, tok); !ok || err != nil {
		t.Fatalf("Session = %v %v", ok, err)
	}

	// The database keeps only the token's hash.
	var n int
	a.db.QueryRow(`SELECT count(*) FROM dashboard_sessions WHERE token_hash = ?`, tok).Scan(&n)
	if n != 0 {
		t.Error("the token is stored as is")
	}

	// Idle: used every 6 days it lives; 7 days unused ends it.
	for range 4 {
		*now = now.Add(6 * 24 * time.Hour)
		if ok, _ := a.Session(ctx, tok); !ok {
			t.Fatalf("session ended while in use at %v", *now)
		}
	}
	// 24 days in; 30 days is the most a session lives, used or not.
	*now = now.Add(6*24*time.Hour + time.Hour)
	if ok, _ := a.Session(ctx, tok); ok {
		t.Error("session outlived SessionMax")
	}

	tok2, _ := a.Login(ctx, "first password")
	*now = now.Add(SessionIdle + time.Second)
	if ok, _ := a.Session(ctx, tok2); ok {
		t.Error("session outlived SessionIdle")
	}

	// Logout ends one session; a new password ends them all.
	t3, _ := a.Login(ctx, "first password")
	t4, _ := a.Login(ctx, "first password")
	if err := a.Logout(ctx, t3); err != nil {
		t.Fatal(err)
	}
	if ok, _ := a.Session(ctx, t3); ok {
		t.Error("session alive after Logout")
	}
	if ok, _ := a.Session(ctx, t4); !ok {
		t.Error("Logout ended another session")
	}
	if err := a.SetPassword(ctx, "second password"); err != nil {
		t.Fatal(err)
	}
	if ok, _ := a.Session(ctx, t4); ok {
		t.Error("session alive after the password changed")
	}
	if _, err := a.Login(ctx, "first password"); !errors.Is(err, ErrWrongPassword) {
		t.Errorf("old password after change: %v", err)
	}
	if _, err := a.Login(ctx, "second password"); err != nil {
		t.Errorf("new password: %v", err)
	}
}

func TestTooManyTries(t *testing.T) {
	a, now := newAuthT(t)
	ctx := context.Background()
	a.SetPassword(ctx, "the password")
	for i := range maxFails {
		if _, err := a.Login(ctx, "nope nope"); !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("try %d: %v", i, err)
		}
	}
	// Even the right password waits out the window.
	if _, err := a.Login(ctx, "the password"); !errors.Is(err, ErrTooManyTries) {
		t.Fatalf("after %d fails: %v", maxFails, err)
	}
	*now = now.Add(failWindow + time.Second)
	if _, err := a.Login(ctx, "the password"); err != nil {
		t.Errorf("after the window: %v", err)
	}
}

type fakeBackend struct{}

func (fakeBackend) Status(context.Context) (api.Status, error) { return api.Status{Version: "t"}, nil }

func testServer(t *testing.T, app fstest.MapFS) (*httptest.Server, *Auth) {
	t.Helper()
	a, _ := newAuthT(t)
	a.Now = time.Now
	var fsys = app
	h := Handler(api.NewHTTPHandler(fakeBackend{}), a, nil)
	if fsys != nil {
		h = Handler(api.NewHTTPHandler(fakeBackend{}), a, fsys)
	}
	srv := httptest.NewServer(api.ForHTTP(h, []string{"ferrybox.localhost"}))
	t.Cleanup(srv.Close)
	return srv, a
}

func do(t *testing.T, c *http.Client, method, url, body string, hdr ...string) (*http.Response, string) {
	t.Helper()
	req, _ := http.NewRequest(method, url, strings.NewReader(body))
	for i := 0; i+1 < len(hdr); i += 2 {
		if hdr[i] == "Host" {
			req.Host = hdr[i+1]
			continue
		}
		req.Header.Set(hdr[i], hdr[i+1])
	}
	resp, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	return resp, string(b)
}

func TestHandlerAuth(t *testing.T) {
	srv, a := testServer(t, nil)
	c := srv.Client()

	session := func() SessionInfo {
		_, body := do(t, c, "GET", srv.URL+"/v1/auth/session", "")
		var s SessionInfo
		json.Unmarshal([]byte(body), &s)
		return s
	}
	if s := session(); s.Authenticated || s.PasswordSet {
		t.Errorf("session before a password: %+v", s)
	}
	if resp, _ := do(t, c, "POST", srv.URL+"/v1/auth/login", `{"password":"whatever1"}`); resp.StatusCode != http.StatusConflict {
		t.Errorf("login before a password: %d", resp.StatusCode)
	}
	if err := a.SetPassword(context.Background(), "dashboard pw"); err != nil {
		t.Fatal(err)
	}

	// The API needs a session; so do unknown /v1 paths.
	for _, p := range []string{"/v1/status", "/v1/nothing", "/v1", "/v1/auth/other"} {
		if resp, body := do(t, c, "GET", srv.URL+p, ""); resp.StatusCode != http.StatusUnauthorized || !strings.Contains(body, "sign in") {
			t.Errorf("GET %s without a session: %d %s", p, resp.StatusCode, body)
		}
	}
	if resp, _ := do(t, c, "POST", srv.URL+"/v1/auth/login", `{"password":"wrong one!"}`); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("wrong password: %d", resp.StatusCode)
	}
	if resp, _ := do(t, c, "POST", srv.URL+"/v1/auth/login", `not json`); resp.StatusCode != http.StatusBadRequest {
		t.Errorf("bad body: %d", resp.StatusCode)
	}
	// A login from another origin is refused before the password is checked.
	if resp, _ := do(t, c, "POST", srv.URL+"/v1/auth/login", `{"password":"dashboard pw"}`, "Sec-Fetch-Site", "cross-site"); resp.StatusCode != http.StatusForbidden {
		t.Errorf("cross-site login: %d", resp.StatusCode)
	}

	resp, _ := do(t, c, "POST", srv.URL+"/v1/auth/login", `{"password":"dashboard pw"}`)
	if resp.StatusCode != http.StatusNoContent {
		t.Fatalf("login: %d", resp.StatusCode)
	}
	cookies := resp.Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies: %v", cookies)
	}
	ck := cookies[0]
	if ck.Name != CookieName || !ck.HttpOnly || ck.SameSite != http.SameSiteStrictMode || ck.Secure || ck.Path != "/" || ck.MaxAge != int(SessionMax/time.Second) {
		t.Errorf("cookie = %+v", ck)
	}
	if v := resp.Header.Get("Set-Cookie"); !strings.Contains(v, "HttpOnly") || !strings.Contains(v, "SameSite=Strict") {
		t.Errorf("Set-Cookie = %s", v)
	}
	cookie := CookieName + "=" + ck.Value

	if resp, body := do(t, c, "GET", srv.URL+"/v1/status", "", "Cookie", cookie); resp.StatusCode != 200 || !strings.Contains(body, `"version": "t"`) {
		t.Errorf("status with a session: %d %s", resp.StatusCode, body)
	}
	if resp, _ := do(t, c, "GET", srv.URL+"/v1/nothing", "", "Cookie", cookie); resp.StatusCode != http.StatusNotFound {
		t.Errorf("unknown path with a session: %d", resp.StatusCode)
	}
	_, body := do(t, c, "GET", srv.URL+"/v1/auth/session", "", "Cookie", cookie)
	if !strings.Contains(body, `"authenticated": true`) {
		t.Errorf("session = %s", body)
	}

	// Behind an HTTPS proxy the cookie is Secure; the direct address does
	// not take a client's word for it.
	resp, _ = do(t, c, "POST", srv.URL+"/v1/auth/login", `{"password":"dashboard pw"}`, "X-Forwarded-Proto", "https")
	if cs := resp.Cookies(); len(cs) != 1 || cs[0].Secure || cs[0].Name != CookieName {
		t.Errorf("cookie at the direct address: %v", cs)
	}
	resp, _ = do(t, c, "POST", srv.URL+"/v1/auth/login", `{"password":"dashboard pw"}`, "X-Forwarded-Proto", "https", "Host", "ferrybox.localhost")
	if cs := resp.Cookies(); len(cs) != 1 || !cs[0].Secure || cs[0].Name != SecureCookieName {
		t.Errorf("cookie behind https: %v", cs)
	}

	resp, _ = do(t, c, "POST", srv.URL+"/v1/auth/logout", "", "Cookie", cookie)
	if cs := resp.Cookies(); resp.StatusCode != http.StatusNoContent || len(cs) != 1 || cs[0].MaxAge != -1 || cs[0].Value != "" {
		t.Errorf("logout: %d %v", resp.StatusCode, cs)
	}
	if resp, _ := do(t, c, "GET", srv.URL+"/v1/status", "", "Cookie", cookie); resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("status after logout: %d", resp.StatusCode)
	}
}

func TestHandlerApp(t *testing.T) {
	app := fstest.MapFS{
		"index.html":         {Data: []byte("<!doctype html><title>app</title>")},
		"favicon.svg":        {Data: []byte("<svg/>")},
		"assets/index-a1.js": {Data: []byte("console.log(1)")},
	}
	srv, _ := testServer(t, app)
	c := srv.Client()
	for _, tc := range []struct {
		path, want, cache string
		code              int
	}{
		{"/", "<title>app</title>", "no-cache", 200},
		{"/index.html", "<title>app</title>", "no-cache", 200},
		{"/ssh/hosts", "<title>app</title>", "no-cache", 200},
		{"/favicon.svg", "<svg/>", "no-cache", 200},
		{"/assets/index-a1.js", "console.log", "immutable", 200},
		{"/assets/gone.js", "", "", 404},
		{"/robots.txt", "", "", 404},
		{"/../../etc/passwd", "<title>app</title>", "no-cache", 200},
	} {
		resp, body := do(t, c, "GET", srv.URL+tc.path, "")
		if resp.StatusCode != tc.code || !strings.Contains(body, tc.want) || !strings.Contains(resp.Header.Get("Cache-Control"), tc.cache) {
			t.Errorf("GET %s: %d %q cache %q", tc.path, resp.StatusCode, body, resp.Header.Get("Cache-Control"))
		}
		if !strings.Contains(resp.Header.Get("Content-Security-Policy"), "frame-ancestors 'none'") || resp.Header.Get("X-Content-Type-Options") != "nosniff" {
			t.Errorf("GET %s: security headers missing: %v", tc.path, resp.Header)
		}
	}
	// A form goes nowhere but here and to where GitHub makes an App.
	resp, _ := do(t, c, "GET", srv.URL+"/", "")
	if csp := resp.Header.Get("Content-Security-Policy"); !strings.Contains(csp, "form-action 'self' https://github.com/settings/apps/new https://github.com/organizations/;") {
		t.Errorf("form-action: %s", csp)
	}
	if resp, _ := do(t, c, "POST", srv.URL+"/", ""); resp.StatusCode != http.StatusMethodNotAllowed {
		t.Errorf("POST /: %d", resp.StatusCode)
	}

	// Without a built app, a page says how to build it.
	srv2, _ := testServer(t, nil)
	if resp, body := do(t, srv2.Client(), "GET", srv2.URL+"/", ""); resp.StatusCode != 200 || !strings.Contains(body, "bun run build") {
		t.Errorf("no app: %d %s", resp.StatusCode, body)
	}
}

// parallelLogins runs n Logins at once and counts the errors they return.
func parallelLogins(a *Auth, n int, pw string) map[error]int {
	var (
		mu    sync.Mutex
		got   = map[error]int{}
		start = make(chan struct{})
		wg    sync.WaitGroup
	)
	for range n {
		wg.Go(func() {
			<-start
			_, err := a.Login(context.Background(), pw)
			mu.Lock()
			got[err]++
			mu.Unlock()
		})
	}
	close(start)
	wg.Wait()
	return got
}

// Parallel wrong passwords get no more checks than one after another: the
// lockout is checked and recorded around the hash, under the verify slot
// (review T-27-T-33 item 1).
func TestTooManyTriesParallel(t *testing.T) {
	a, now := newAuthT(t)
	ctx := context.Background()
	a.SetPassword(ctx, "the password")
	const n = 20
	got := parallelLogins(a, n, "nope nope")
	if got[ErrWrongPassword] != maxFails || got[ErrTooManyTries] != n-maxFails || len(got) != 2 {
		t.Fatalf("%d parallel wrong passwords: %v; want %d checked, the rest refused", n, got, maxFails)
	}
	if _, err := a.Login(ctx, "the password"); !errors.Is(err, ErrTooManyTries) {
		t.Fatalf("right password during the lockout: %v", err)
	}
	// The next window allows maxFails again, and no more.
	*now = now.Add(failWindow + time.Second)
	got = parallelLogins(a, n, "nope nope")
	if got[ErrWrongPassword] != maxFails || got[ErrTooManyTries] != n-maxFails {
		t.Fatalf("second window: %v", got)
	}
	// Right passwords in parallel do not use up the window.
	*now = now.Add(failWindow + time.Second)
	if got := parallelLogins(a, 8, "the password"); got[nil] != 8 {
		t.Fatalf("parallel right passwords: %v", got)
	}
	if got := parallelLogins(a, n, "nope nope"); got[ErrWrongPassword] != maxFails {
		t.Fatalf("wrong passwords after right ones: %v", got)
	}
}

// Attempts that end without an answer do not count as wrong passwords.
func TestLoginReleasesWithoutAnswer(t *testing.T) {
	a, _ := newAuthT(t)
	ctx := context.Background()
	for range 2 * maxFails {
		if _, err := a.Login(ctx, "anything"); !errors.Is(err, ErrNoPassword) {
			t.Fatalf("before a password: %v", err)
		}
	}
	a.SetPassword(ctx, "the password")
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	for range 2 * maxFails {
		if _, err := a.Login(cancelled, "nope nope"); !errors.Is(err, context.Canceled) {
			t.Fatalf("cancelled: %v", err)
		}
	}
	for i := range maxFails {
		if _, err := a.Login(ctx, "nope nope"); !errors.Is(err, ErrWrongPassword) {
			t.Fatalf("wrong password %d: %v", i, err)
		}
	}
}

func TestLoginLog(t *testing.T) {
	a, _ := newAuthT(t)
	var buf bytes.Buffer
	a.Log = slog.New(slog.NewTextHandler(&buf, nil))
	ctx := WithClient(context.Background(), "127.0.0.1:50123")
	a.SetPassword(ctx, "the password")
	a.Login(ctx, "the password")
	if buf.Len() != 0 {
		t.Errorf("a right password logged: %s", buf.String())
	}
	for range 3 * maxFails {
		a.Login(ctx, "nope nope")
	}
	out := buf.String()
	if n := strings.Count(out, "wrong password\""); n != maxFails {
		t.Errorf("%d wrong-password lines, want %d (refusals are not logged):\n%s", n, maxFails, out)
	}
	if n := strings.Count(out, "sign-in locked"); n != 1 {
		t.Errorf("%d lockout lines, want 1:\n%s", n, out)
	}
	if !strings.Contains(out, "client=127.0.0.1:50123") || !strings.Contains(out, "fails=5") {
		t.Errorf("log lacks client or count:\n%s", out)
	}
}

func TestStoredHashMemoryCap(t *testing.T) {
	salt, sum := "c2FsdHNhbHRzYWx0", "aGFzaGhhc2hoYXNoaGFzaA"
	if _, err := verifyPassword("$argon2id$v=19$m=1048577,t=3,p=4$"+salt+"$"+sum, "x"); err == nil {
		t.Error("a hash asking for more than 1 GiB accepted")
	}
	if _, err := verifyPassword("$argon2id$v=19$m=64,t=1,p=1$"+salt+"$"+sum, "x"); err != nil {
		t.Errorf("small hash: %v", err)
	}
}

func TestHandlerParallelLogins(t *testing.T) {
	srv, a := testServer(t, nil)
	a.SetPassword(context.Background(), "dashboard pw")
	const n = 20
	codes := make(chan int, n)
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			resp, err := srv.Client().Post(srv.URL+"/v1/auth/login", "application/json", strings.NewReader(`{"password":"wrong one!"}`))
			if err != nil {
				codes <- 0
				return
			}
			resp.Body.Close()
			codes <- resp.StatusCode
		})
	}
	wg.Wait()
	close(codes)
	got := map[int]int{}
	for c := range codes {
		got[c]++
	}
	if got[http.StatusUnauthorized] != maxFails || got[http.StatusTooManyRequests] != n-maxFails {
		t.Errorf("%d parallel wrong logins: %v; want %d × 401, the rest 429", n, got, maxFails)
	}
}

func TestHandlerSessions(t *testing.T) {
	srv, a := testServer(t, nil)
	c := srv.Client()
	a.SetPassword(context.Background(), "dashboard pw")
	login := func(cookie string, hdr ...string) *http.Cookie {
		t.Helper()
		if cookie != "" {
			hdr = append(hdr, "Cookie", cookie)
		}
		resp, _ := do(t, c, "POST", srv.URL+"/v1/auth/login", `{"password":"dashboard pw"}`, hdr...)
		if cs := resp.Cookies(); resp.StatusCode != http.StatusNoContent || len(cs) != 1 {
			t.Fatalf("login: %d %v", resp.StatusCode, cs)
		}
		return resp.Cookies()[0]
	}
	status := func(cookie string, hdr ...string) int {
		t.Helper()
		resp, _ := do(t, c, "GET", srv.URL+"/v1/status", "", append(hdr, "Cookie", cookie)...)
		return resp.StatusCode
	}

	// Signing in again ends the old session.
	old := login("")
	oldCookie := CookieName + "=" + old.Value
	again := login(oldCookie)
	if status(oldCookie) != http.StatusUnauthorized {
		t.Error("old session alive after signing in again")
	}
	if status(CookieName+"="+again.Value) != 200 {
		t.Error("new session refused")
	}

	// Over HTTPS the cookie is __Host- and Secure, and only that one counts.
	https := []string{"X-Forwarded-Proto", "https", "Host", "ferrybox.localhost"}
	sec := login("", https...)
	if sec.Name != SecureCookieName || !sec.Secure || sec.Path != "/" || sec.Domain != "" || !sec.HttpOnly {
		t.Errorf("https cookie = %+v", sec)
	}
	if code := status(SecureCookieName+"="+sec.Value, https...); code != 200 {
		t.Errorf("__Host- cookie over https: %d", code)
	}
	if code := status(CookieName+"="+again.Value, https...); code != http.StatusUnauthorized {
		t.Errorf("plain cookie over https: %d", code)
	}
	if code := status(SecureCookieName + "=" + sec.Value); code != http.StatusUnauthorized {
		t.Errorf("__Host- cookie over plain http: %d", code)
	}
	resp, _ := do(t, c, "POST", srv.URL+"/v1/auth/logout", "", "Cookie", SecureCookieName+"="+sec.Value, https[0], https[1], https[2], https[3])
	if cs := resp.Cookies(); len(cs) != 1 || cs[0].Name != SecureCookieName || cs[0].MaxAge != -1 {
		t.Errorf("https logout cookie: %v", cs)
	}
	if code := status(SecureCookieName+"="+sec.Value, https...); code != http.StatusUnauthorized {
		t.Errorf("after https logout: %d", code)
	}
}

// A long-lived request can ask whether its session still holds: after a
// sign-out it does not (api.StillAuthorized, used by event streams).
func TestStillAuthorizedFollowsTheSession(t *testing.T) {
	a, _ := newAuthT(t)
	a.Now = time.Now
	a.SetPassword(context.Background(), "dashboard pw")
	tok, err := a.Login(context.Background(), "dashboard pw")
	if err != nil {
		t.Fatal(err)
	}
	var before, after bool
	check := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		before = api.StillAuthorized(r.Context())
		a.Logout(r.Context(), tok)
		after = api.StillAuthorized(r.Context())
	})
	srv := httptest.NewServer(Handler(check, a, nil))
	defer srv.Close()
	do(t, srv.Client(), "GET", srv.URL+"/v1/anything", "", "Cookie", CookieName+"="+tok)
	if !before || after {
		t.Errorf("before sign-out %v, after %v", before, after)
	}
}
