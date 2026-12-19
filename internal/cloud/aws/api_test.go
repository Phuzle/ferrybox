package aws

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

// apiServer serves w's routes (socket-only ones too) and returns a call
// helper.
func apiServer(t *testing.T, w *Watcher) func(method, path string, body any) (int, map[string]any) {
	t.Helper()
	mux := http.NewServeMux()
	for _, r := range w.Routes() {
		mux.Handle(r.Pattern, r.Handler)
	}
	srv := httptest.NewServer(mux)
	t.Cleanup(srv.Close)
	return func(method, path string, body any) (int, map[string]any) {
		var rd io.Reader
		if body != nil {
			b, _ := json.Marshal(body)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, srv.URL+path, rd)
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		raw, _ := io.ReadAll(resp.Body)
		if strings.Contains(string(raw), fakeToken()) {
			t.Errorf("%s %s returned the token", method, path)
		}
		var out map[string]any
		json.Unmarshal(raw, &out)
		return resp.StatusCode, out
	}
}

func TestRoutesSocketOnly(t *testing.T) {
	for _, r := range (&Watcher{}).Routes() {
		changes := !strings.HasPrefix(r.Pattern, "GET ") || strings.Contains(r.Pattern, "/accounts") || strings.Contains(r.Pattern, "/login")
		if changes != r.SocketOnly {
			t.Errorf("%s: SocketOnly %v", r.Pattern, r.SocketOnly)
		}
	}
}

func TestAPI(t *testing.T) {
	p := fakeHome(t)
	a, _ := fakeAWS(t, p)
	w := &Watcher{Paths: p, AWSPath: a.Path}
	call := apiServer(t, w)

	if code, _ := call("GET", "/v1/aws/profiles", nil); code != http.StatusServiceUnavailable {
		t.Errorf("before the first read: %d", code)
	}
	w.load(fakeHost{}.Logger())

	code, out := call("GET", "/v1/aws/profiles", nil)
	if profiles, _ := out["profiles"].([]any); code != 200 || len(profiles) != 5 {
		t.Errorf("profiles: %d %v", code, out)
	}
	code, out = call("GET", "/v1/aws/sso", nil)
	if s, _ := out["sessions"].([]any); code != 200 || len(s) != 1 || s[0].(map[string]any)["token"].(map[string]any)["signed_in"] != false {
		t.Errorf("sessions: %d %v", code, out)
	}

	// Add a session: preview, a stale diff is refused, then apply.
	before, _ := os.ReadFile(p.ConfigPath())
	sess := map[string]any{"name": "ferry", "start_url": "https://fake.awsapps.com/start", "region": "eu-west-1"}
	code, out = call("POST", "/v1/aws/sso", map[string]any{"session": sess})
	diff, _ := out["diff"].(string)
	if code != 200 || out["applied"] != false || !strings.Contains(diff, "+ [sso-session ferry]") {
		t.Fatalf("preview: %d %v", code, out)
	}
	if after, _ := os.ReadFile(p.ConfigPath()); string(after) != string(before) {
		t.Error("preview wrote the file")
	}
	if code, _ = call("POST", "/v1/aws/sso", map[string]any{"session": sess, "apply": true, "diff": "something else"}); code != http.StatusConflict {
		t.Errorf("stale diff: %d", code)
	}
	code, out = call("POST", "/v1/aws/sso", map[string]any{"session": sess, "apply": true, "diff": diff})
	if code != 200 || out["applied"] != true || out["backup"] == "" {
		t.Fatalf("apply: %d %v", code, out)
	}
	if b, _ := os.ReadFile(out["backup"].(string)); string(b) != string(before) {
		t.Error("backup")
	}
	if code, out = call("POST", "/v1/aws/sso", map[string]any{"session": map[string]any{"name": "x y"}}); code != 400 {
		t.Errorf("bad session: %d %v", code, out)
	}
	if code, _ = call("POST", "/v1/aws/sso", map[string]any{"session": sess, "extra": 1}); code != 400 {
		t.Errorf("unknown field: %d", code)
	}

	// Accounts need a sign-in.
	// 409 aws_signed_out, never 401 (the dashboard reads 401 as its own
	// session ending).
	if code, body := call("GET", "/v1/aws/sso/corp/accounts", nil); code != http.StatusConflict || body["code"] != "aws_signed_out" {
		t.Errorf("accounts signed out: %d %s", code, body)
	}
	if code, _ = call("GET", "/v1/aws/sso/corp/login", nil); code != http.StatusNotFound {
		t.Errorf("no login yet: %d", code)
	}
	if code, _ = call("POST", "/v1/aws/sso/nope/login", nil); code != http.StatusNotFound {
		t.Errorf("login unknown: %d", code)
	}
	if code, _ = call("POST", "/v1/aws/sso/corp/login", nil); code != http.StatusAccepted {
		t.Fatalf("login: %d", code)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		code, out = call("GET", "/v1/aws/sso/corp/login", nil)
		if out["running"] == false {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("login never finished: %v", out)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if out["error"] != nil || !strings.Contains(out["output"].(string), "ABCD-EFGH") || out["token"].(map[string]any)["signed_in"] != true {
		t.Errorf("login state: %v", out)
	}

	code, out = call("GET", "/v1/aws/sso/corp/accounts", nil)
	accts, _ := out["accounts"].([]any)
	if code != 200 || len(accts) != 2 || out["profiles"].(map[string]any)["111111111111/Developer"] != "dev" {
		t.Errorf("accounts: %d %v", code, out)
	}
	if stale, _ := out["stale"].([]any); len(stale) != 0 {
		t.Errorf("stale: %v", stale)
	}

	// Profiles from roles; one of yours is refused with 409.
	prof := []map[string]any{{"name": "acme-prod-AdministratorAccess", "session": "corp", "account_id": "222222222222", "role_name": "AdministratorAccess", "region": "eu-west-1"}}
	code, out = call("POST", "/v1/aws/profiles", map[string]any{"profiles": prof})
	if code != 200 {
		t.Fatalf("profiles preview: %d %v", code, out)
	}
	code, out = call("POST", "/v1/aws/profiles", map[string]any{"profiles": prof, "apply": true, "diff": out["diff"]})
	if code != 200 || out["applied"] != true {
		t.Errorf("profiles apply: %d %v", code, out)
	}
	c, _ := Load(p)
	if pr, ok := c.Profile("acme-prod-AdministratorAccess"); !ok || pr.Owner != OwnerFerrybox || pr.Kind != KindSSO {
		t.Errorf("profile written: %+v", pr)
	}
	yours := []map[string]any{{"name": "dev", "session": "corp", "account_id": "111111111111", "role_name": "ReadOnly"}}
	if code, _ = call("POST", "/v1/aws/profiles", map[string]any{"profiles": yours}); code != http.StatusConflict {
		t.Errorf("overwrite yours: %d", code)
	}
	old := []map[string]any{{"name": "old", "session": "corp", "account_id": "111111111111", "role_name": "ReadOnly"}}
	if code, _ = call("POST", "/v1/aws/profiles", map[string]any{"profiles": old}); code != http.StatusConflict {
		t.Errorf("repoint without repoint: %d", code)
	}
	if code, out = call("POST", "/v1/aws/profiles", map[string]any{"profiles": old, "repoint": true}); code != 200 || !strings.Contains(out["diff"].(string), "+ sso_role_name = ReadOnly") {
		t.Errorf("repoint: %d %v", code, out)
	}
	if code, _ = call("POST", "/v1/aws/profiles", map[string]any{"profiles": []any{}}); code != 400 {
		t.Errorf("no profiles: %d", code)
	}
}
