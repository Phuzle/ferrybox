package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestServiceBusy(t *testing.T) {
	s := &Service{}
	if got := s.Busy(); len(got) != 0 {
		t.Fatalf("idle: %q", got)
	}
	inside := make(chan []string, 1)
	h := s.countPushes(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { inside <- s.Busy() }))
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("PUT", "/v1/blobs/x", nil))
	if got := <-inside; len(got) != 1 {
		t.Errorf("during a push: %q", got)
	}
	if got := s.Busy(); len(got) != 1 {
		t.Errorf("right after a push: %q", got)
	}
	s.mu.Lock()
	s.lastPush = time.Now().Add(-pushQuiet - time.Second)
	s.mu.Unlock()
	if got := s.Busy(); len(got) != 0 {
		t.Errorf("long after: %q", got)
	}
	if got := s.Scrubbing(); len(got) != 0 {
		t.Errorf("no store: %q", got)
	}
}
