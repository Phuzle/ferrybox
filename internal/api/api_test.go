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

func TestLocalOnly(t *testing.T) {
	h := LocalOnly(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNoContent) }))
	for host, ok := range map[string]bool{
		"127.0.0.1:7319":          true,
		"127.0.0.1":               true,
		"[::1]:7319":              true,
		"localhost:7319":          true,
		"LOCALHOST":               true,
		"ferrybox.localhost":      true,
		"ferrybox.localhost.:443": true,
		"evil.example:7319":       false,
		"localhost.evil.example":  false,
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
