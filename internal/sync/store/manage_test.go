package store

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

func TestRemoveSnapshot(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.tenant(t, "acme")
	m1, n1 := f.push(t, "acme", map[string][]byte{"a": []byte("one")})
	m2, n2 := f.push(t, "acme", map[string][]byte{"a": []byte("two")})
	if _, _, err := f.s.Commit(ctx, "acme", "app", "t1", m1, n1); err != nil {
		t.Fatal(err)
	}
	if _, _, err := f.s.Commit(ctx, "acme", "app", "t2", m2, n2); err != nil {
		t.Fatal(err)
	}
	latest := func() string {
		b, _ := os.ReadFile(filepath.Join(f.s.jobDir("acme", "app"), "latest"))
		return string(b)
	}
	wantCode(t, f.s.RemoveSnapshot(ctx, "acme", "app", "t2", m1), 404, "SNAPSHOT_UNKNOWN") // other content
	wantCode(t, f.s.RemoveSnapshot(ctx, "acme", "app", "latest", m2), 400, "TAG_RESERVED")
	if err := f.s.RemoveSnapshot(ctx, "acme", "app", "t2", m2); err != nil {
		t.Fatal(err)
	}
	if latest() != "t1\n" {
		t.Errorf("latest is %q", latest())
	}
	if _, err := os.Stat(filepath.Join(f.s.jobDir("acme", "app"), "snapshots", "t2.json")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("its file is still there: %v", err)
	}
	if r, err := f.s.FindSnapshot(ctx, "acme", "app", "latest"); err != nil || r.Tag != "t1" {
		t.Errorf("latest: %+v %v", r, err)
	}
	if err := f.s.RemoveSnapshot(ctx, "acme", "app", "t1", m1); err != nil {
		t.Fatal(err)
	}
	if latest() != "" {
		t.Errorf("latest is %q with no snapshots", latest())
	}
	// The blobs keep their lease, then go.
	if st, err := f.s.Sweep(ctx); err != nil || st.Blobs != 0 {
		t.Errorf("sweep within the lease: %+v %v", st, err)
	}
	f.advance(Lease + 1e9)
	if st, err := f.s.Sweep(ctx); err != nil || st.Blobs != 4 {
		t.Errorf("sweep: %+v %v", st, err)
	}
}

func TestRemoveTenant(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	old := f.tenant(t, "acme")
	f.tenant(t, "idle")
	f.tenant(t, "other")
	m, n := f.push(t, "acme", map[string][]byte{"a": []byte("one")})
	if _, _, err := f.s.Commit(ctx, "acme", "app", "t1", m, n); err != nil {
		t.Fatal(err)
	}
	keep := f.put(t, "other", []byte("other's"))
	acme, err := f.s.Tenant(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.RemoveTenant(ctx, "acme", "2001-01-01T00:00:00Z"); !errors.Is(err, ErrTenantUnknown) {
		t.Errorf("made at another time: %v", err)
	}
	for _, name := range []string{"", "..", "../tenants", "nope"} {
		if err := f.s.RemoveTenant(ctx, name, acme.Created); !errors.Is(err, ErrTenantUnknown) {
			t.Errorf("%q: %v", name, err)
		}
	}

	// An upload that is under way when the tenant goes writes nothing.
	pr, pw := io.Pipe()
	late := []byte("late")
	done := make(chan error, 1)
	go func() {
		_, err := f.s.PutBlob(ctx, "acme", protocol.Digest(late), int64(len(late)), Raw, pr)
		done <- err
	}()
	pw.Write(late[:2]) // PutBlob is reading now
	if err := f.s.RemoveTenant(ctx, "acme", acme.Created); err != nil {
		t.Fatal(err)
	}
	pw.Write(late[2:])
	pw.Close()
	wantCode(t, <-done, 401, "UNAUTHORIZED")

	if _, _, err := f.s.Authenticate(ctx, old); !errors.Is(err, ErrUnauthorized) {
		t.Errorf("its token still works: %v", err)
	}
	for _, table := range []string{"sync_jobs", "sync_snapshots", "sync_blobs"} {
		var rows int
		if err := f.db.QueryRow(`SELECT COUNT(*) FROM ` + table + ` WHERE tenant = 'acme'`).Scan(&rows); err != nil || rows != 0 {
			t.Errorf("%s: %d rows left (%v)", table, rows, err)
		}
	}
	if _, err := os.Stat(f.s.tenantDir("acme")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("its folder is still there: %v", err)
	}
	if b, err := f.s.ReadBlob(ctx, "other", keep); err != nil || !bytes.Equal(b, []byte("other's")) {
		t.Errorf("another tenant's blob: %q %v", b, err)
	}
	// One that never pushed has no folder.
	idle, _ := f.s.Tenant(ctx, "idle")
	if err := f.s.RemoveTenant(ctx, "idle", idle.Created); err != nil {
		t.Error(err)
	}
	// The name is free again, and starts empty.
	f.tenant(t, "acme")
	if got, err := f.s.Tenant(ctx, "acme"); err != nil || got.Snapshots != 0 || got.Blobs != 0 {
		t.Errorf("again: %+v %v", got, err)
	}

	// A sweep finishes what a crash left.
	left := filepath.Join(f.dir, "tenants", removedPrefix+"acme-1")
	if err := os.MkdirAll(filepath.Join(left, "acme", "blobs"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(left); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("a removed tenant's folder survived a sweep: %v", err)
	}
}
