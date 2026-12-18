package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/sync/store"
)

func TestAcquire(t *testing.T) {
	sem := make(chan struct{}, 2)
	q := &request{w: httptest.NewRecorder(), r: httptest.NewRequest("PUT", "/", nil)}
	r1, err := acquire(q, sem, "uploads")
	if err != nil {
		t.Fatal(err)
	}
	r2, err := acquire(q, sem, "uploads")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := acquire(q, sem, "uploads"); err == nil {
		t.Fatal("a third upload got a slot of two")
	} else if e := err.(*store.Error); e.Status != http.StatusServiceUnavailable || q.w.Header().Get("Retry-After") == "" {
		t.Errorf("full: %+v, Retry-After %q", e, q.w.Header().Get("Retry-After"))
	}
	r1()
	r3, err := acquire(q, sem, "uploads")
	if err != nil {
		t.Errorf("a freed slot was not reused: %v", err)
	}
	r2()
	r3()
}

func TestTransferDeadline(t *testing.T) {
	if d := transferDeadline(0); d != RequestTimeout {
		t.Errorf("empty body: %v", d)
	}
	// 64 MiB at 32 KiB/s is 2048 s on top of the base minute.
	if d := transferDeadline(64 << 20); d != RequestTimeout+2048*time.Second {
		t.Errorf("64 MiB: %v", d)
	}
}
