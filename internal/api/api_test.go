package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeBackend struct {
	st  Status
	err error
}

func (f fakeBackend) Status(context.Context) (Status, error) { return f.st, f.err }

func TestStatusEndpoint(t *testing.T) {
	h := NewHandler(fakeBackend{st: Status{Version: "1.2.3", PID: 42, Schema: map[string]int{"core": 1}}})
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest("GET", "/v1/status", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("code = %d", rec.Code)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q", ct)
	}
	var st Status
	if err := json.Unmarshal(rec.Body.Bytes(), &st); err != nil {
		t.Fatal(err)
	}
	if st.Version != "1.2.3" || st.PID != 42 || st.Schema["core"] != 1 {
		t.Errorf("status = %+v", st)
	}
}

func TestStatusEndpointErrors(t *testing.T) {
	h := NewHandler(fakeBackend{err: errors.New("db gone")})
	for _, tc := range []struct {
		method, path string
		code         int
		body         string
	}{
		{"GET", "/v1/status", 500, "db gone"},
		{"POST", "/v1/status", 405, "Method Not Allowed: POST /v1/status"},
		{"GET", "/v1/nope", 404, "Not Found: GET /v1/nope"},
	} {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(tc.method, tc.path, nil))
		if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
			t.Errorf("%s %s: Content-Type %q", tc.method, tc.path, ct)
		}
		if tc.code == 405 && rec.Header().Get("Allow") == "" {
			t.Errorf("405 without Allow header")
		}
		if rec.Code != tc.code || !strings.Contains(rec.Body.String(), tc.body) {
			t.Errorf("%s %s: %d %q, want %d containing %q", tc.method, tc.path, rec.Code, rec.Body.String(), tc.code, tc.body)
		}
	}
}

func TestForHTTPHosts(t *testing.T) {
	h := ForHTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }), []string{"ferrybox.localhost", "My-Mac.local"})
	for host, ok := range map[string]bool{
		"127.0.0.1:7319":          true,
		"127.0.0.1":               true,
		"[::1]:7319":              true,
		"localhost:7319":          true,
		"LOCALHOST":               true,
		"localhost.":              true,
		"ferrybox.localhost":      true, // configured
		"ferrybox.localhost.:443": true,
		"my-mac.local:7319":       true, // configured, any case
		"other.localhost":         false,
		"evil.example:7319":       false,
		"localhost.evil.example":  false,
		"127.0.0.2:7319":          false,
		"192.168.1.5:7319":        false,
		"":                        false,
	} {
		req := httptest.NewRequest("GET", "/v1/status", nil)
		req.Host = host
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if got := rec.Code == http.StatusNoContent; got != ok {
			t.Errorf("Host %q: code %d, allowed = %v, want %v", host, rec.Code, got, ok)
		}
	}
}

// X-Forwarded-* counts only on a name a local proxy may serve.
func TestForHTTPForwardedHeaders(t *testing.T) {
	var got http.Header
	h := ForHTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r.Header }), []string{"ferrybox.localhost", "localhost", "127.0.0.2"})
	for host, kept := range map[string]bool{
		"ferrybox.localhost": true, "ferrybox.localhost:7319": true,
		"127.0.0.1:7319": false, "localhost:7319": false, "[::1]:7319": false, "127.0.0.2:7319": false,
	} {
		req := httptest.NewRequest("GET", "/v1/status", nil)
		req.Host = host
		for _, k := range []string{"X-Forwarded-Proto", "X-Forwarded-For", "Forwarded", "X-Other"} {
			req.Header.Set(k, "https")
		}
		h.ServeHTTP(httptest.NewRecorder(), req)
		if (got.Get("X-Forwarded-Proto") != "") != kept || (got.Get("X-Forwarded-For") != "") != kept || (got.Get("Forwarded") != "") != kept || got.Get("X-Other") == "" {
			t.Errorf("Host %s: headers %v, want forwarded kept = %v", host, got, kept)
		}
		if req.Header.Get("X-Forwarded-Proto") == "" {
			t.Errorf("Host %s: the caller's request was changed", host)
		}
	}
}

func TestForHTTPCrossOrigin(t *testing.T) {
	h := ForHTTP(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }), nil)
	for _, tc := range []struct {
		name, method string
		headers      map[string]string
		ok           bool
	}{
		{"cli POST, no browser headers", "POST", nil, true},
		{"same-origin POST", "POST", map[string]string{"Sec-Fetch-Site": "same-origin", "Origin": "http://127.0.0.1:7319"}, true},
		{"cross-site POST", "POST", map[string]string{"Sec-Fetch-Site": "cross-site"}, false},
		{"same-site POST from another port", "DELETE", map[string]string{"Sec-Fetch-Site": "same-site"}, false},
		{"foreign Origin, old browser", "POST", map[string]string{"Origin": "https://evil.example"}, false},
		{"cross-site GET is safe", "GET", map[string]string{"Sec-Fetch-Site": "cross-site"}, true},
	} {
		req := httptest.NewRequest(tc.method, "/v1/x", nil)
		req.Host = "127.0.0.1:7319"
		for k, v := range tc.headers {
			req.Header.Set(k, v)
		}
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if got := rec.Code == http.StatusNoContent; got != tc.ok {
			t.Errorf("%s: code %d %s, allowed = %v, want %v", tc.name, rec.Code, rec.Body.String(), got, tc.ok)
		}
		if !tc.ok && (rec.Header().Get("Content-Type") != "application/json" || !strings.Contains(rec.Body.String(), "cross-origin")) {
			t.Errorf("%s: refusal is not a JSON error: %q", tc.name, rec.Body.String())
		}
	}
}

func TestViaHTTP(t *testing.T) {
	var got []bool
	route := Route{Pattern: "GET /v1/where", Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, ViaHTTP(r.Context()))
	})}
	for _, h := range []http.Handler{NewHandler(fakeBackend{}, route), NewHTTPHandler(fakeBackend{}, route)} {
		h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("GET", "/v1/where", nil))
	}
	if len(got) != 2 || got[0] || !got[1] {
		t.Errorf("ViaHTTP on socket, HTTP = %v, want [false true]", got)
	}
}
