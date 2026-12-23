package store

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/db"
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

// leftover makes a tenant with a blob, then deletes its row, as a crash
// half way through RemoveTenant does (marked) or a lost database (not).
func (f *fixture) leftover(t *testing.T, name string, marked bool) (file string) {
	t.Helper()
	f.tenant(t, name)
	dg := f.put(t, name, []byte("left by "+name))
	file = f.s.blobPath(name, dg)
	if marked {
		if err := f.s.mark(name); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.db.Exec(`DELETE FROM sync_tenants WHERE name = ?`, name); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); err != nil {
		t.Fatal(err)
	}
	return file
}

func (f *fixture) tenantFolders(t *testing.T) []string {
	t.Helper()
	ents, err := os.ReadDir(filepath.Join(f.dir, "tenants"))
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, e := range ents {
		names = append(names, e.Name())
	}
	return names
}

// After a crash between the row delete and the rename, a sweep deletes the
// folder, and only that one.
func TestSweepFinishesRemoval(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.leftover(t, "gone", true)
	f.tenant(t, "other")
	keep := f.put(t, "other", []byte("other's"))
	// Not a name a tenant can have: not ours to delete.
	if err := os.Mkdir(filepath.Join(f.dir, "tenants", "Not_a_tenant"), 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.tenantFolders(t); !slices.Equal(got, []string{"Not_a_tenant", "other"}) {
		t.Errorf("folders after a sweep: %v", got)
	}
	if b, err := f.s.ReadBlob(ctx, "other", keep); err != nil || string(b) != "other's" {
		t.Errorf("another tenant's blob: %q %v", b, err)
	}
}

// After a crash between the marker and the row delete the tenant is still
// there: a sweep takes the marker away, and it can be removed again.
func TestSweepRemovesStaleMarker(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.tenant(t, "acme")
	keep := f.put(t, "acme", []byte("one"))
	if err := f.s.mark("acme"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if on, err := f.s.marked("acme"); on || err != nil {
		t.Errorf("still marked: %v %v", on, err)
	}
	if b, err := f.s.ReadBlob(ctx, "acme", keep); err != nil || string(b) != "one" {
		t.Errorf("its blob: %q %v", b, err)
	}
	acme, err := f.s.Tenant(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if err := f.s.RemoveTenant(ctx, "acme", acme.Created); err != nil {
		t.Fatal(err)
	}
	if got := f.tenantFolders(t); len(got) != 0 {
		t.Errorf("folders after the remove: %v", got)
	}
}

// With a new, empty database next to the files, sweeps delete no backup:
// they warn, and the old database finds everything again.
func TestSweepKeepsBackupsOfLostDatabase(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.tenant(t, "acme")
	m, n := f.push(t, "acme", map[string][]byte{"a": []byte("one")})
	if _, _, err := f.s.Commit(ctx, "acme", "app", "t1", m, n); err != nil {
		t.Fatal(err)
	}

	r := db.NewRegistry()
	RegisterMigrations(r)
	empty, err := db.OpenFile(ctx, filepath.Join(t.TempDir(), "ferrybox.db"), r)
	if err != nil {
		t.Fatal(err)
	}
	defer empty.Close()
	var log bytes.Buffer
	s, err := Open(Options{Dir: f.dir, DB: empty, Secrets: f.sec, Now: f.now, Log: slog.New(slog.NewTextHandler(&log, nil))})
	if err != nil {
		t.Fatal(err)
	}
	for range 2 {
		f.advance(Lease + time.Hour)
		if _, err := s.Sweep(ctx); err != nil {
			t.Fatal(err)
		}
	}
	if !strings.Contains(log.String(), "level=WARN") || !strings.Contains(log.String(), "tenant=acme") {
		t.Errorf("no warning: %s", log.String())
	}
	if _, err := os.Stat(filepath.Join(f.s.jobDir("acme", "app"), "snapshots", "t1.json")); err != nil {
		t.Error(err)
	}
	if b, err := f.s.ReadBlob(ctx, "acme", protocol.Digest([]byte("one"))); err != nil || string(b) != "one" {
		t.Errorf("the backup's blob: %q %v", b, err)
	}
}

// When the database cannot say whether a tenant exists, its folder stays,
// marked or not.
func TestSweepKeepsFoldersWithoutDatabase(t *testing.T) {
	f := newFixture(t)
	file := f.leftover(t, "gone", true)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	f.s.finishRemovals(ctx)
	if _, err := os.Stat(file); err != nil {
		t.Error(err)
	}
}

// Both ways to make a tenant: one that pushes, and one that is pulled.
var addTenantWays = map[string]func(*Store, context.Context, string) error{
	"push": func(s *Store, ctx context.Context, name string) error { _, err := s.AddTenant(ctx, name); return err },
	"pull": (*Store).AddPulledTenant,
}

func eachAddTenant(t *testing.T, test func(t *testing.T, add func(*Store, context.Context, string) error)) {
	for name, add := range addTenantWays {
		t.Run(name, func(t *testing.T) { test(t, add) })
	}
}

// A new tenant over what a removal left deletes it.
func TestAddTenantClearsRemoved(t *testing.T) { eachAddTenant(t, testAddTenantClearsRemoved) }

func testAddTenantClearsRemoved(t *testing.T, add func(*Store, context.Context, string) error) {
	f := newFixture(t)
	f.leftover(t, "acme", true)
	if err := add(f.s, context.Background(), "acme"); err != nil {
		t.Fatal(err)
	}
	if got := f.tenantFolders(t); len(got) != 0 {
		t.Errorf("folders of a tenant that never pushed: %v", got)
	}
	// Adding one that exists leaves its files alone.
	keep := f.put(t, "acme", []byte("new"))
	if err := add(f.s, context.Background(), "acme"); !errors.Is(err, ErrTenantExists) {
		t.Errorf("again: %v", err)
	}
	if b, err := f.s.ReadBlob(context.Background(), "acme", keep); err != nil || string(b) != "new" {
		t.Errorf("its blob: %q %v", b, err)
	}
}

// A new tenant over a folder no removal left starts empty, and the old
// files are kept aside, also by later sweeps.
func TestAddTenantKeepsOrphan(t *testing.T) { eachAddTenant(t, testAddTenantKeepsOrphan) }

func testAddTenantKeepsOrphan(t *testing.T, add func(*Store, context.Context, string) error) {
	f := newFixture(t)
	ctx := context.Background()
	old := f.leftover(t, "acme", false)
	want, err := os.ReadFile(old)
	if err != nil {
		t.Fatal(err)
	}
	if err := add(f.s, ctx, "acme"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(f.s.tenantDir("acme")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the new tenant has the old folder: %v", err)
	}
	f.put(t, "acme", []byte("new"))
	if _, err := f.s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	got := f.tenantFolders(t)
	if len(got) != 2 || !strings.HasPrefix(got[0], orphanPrefix+"acme-") || got[1] != "acme" {
		t.Fatalf("folders: %v", got)
	}
	rel, err := filepath.Rel(f.s.tenantDir("acme"), old)
	if err != nil {
		t.Fatal(err)
	}
	if b, err := os.ReadFile(filepath.Join(f.dir, "tenants", got[0], "acme", rel)); err != nil || !bytes.Equal(b, want) {
		t.Errorf("the old file: %q %v", b, err)
	}
}

// A removal whose row delete fails takes its marker away again.
func TestRemoveTenantDeleteFails(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.tenant(t, "acme")
	keep := f.put(t, "acme", []byte("one"))
	acme, err := f.s.Tenant(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(`CREATE TRIGGER no_delete BEFORE DELETE ON sync_tenants BEGIN SELECT RAISE(ABORT, 'refused'); END`); err != nil {
		t.Fatal(err)
	}
	if err := f.s.RemoveTenant(ctx, "acme", acme.Created); err == nil {
		t.Fatal("removed")
	}
	if on, err := f.s.marked("acme"); on || err != nil {
		t.Errorf("still marked: %v %v", on, err)
	}
	if b, err := f.s.ReadBlob(ctx, "acme", keep); err != nil || string(b) != "one" {
		t.Errorf("its blob: %q %v", b, err)
	}
}

// The marker comes before the row delete: when it cannot be written, the
// tenant stays.
func TestRemoveTenantMarkerFails(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write anywhere")
	}
	f := newFixture(t)
	ctx := context.Background()
	f.tenant(t, "acme")
	f.put(t, "acme", []byte("one"))
	acme, err := f.s.Tenant(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	dir := f.s.tenantDir("acme")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if err := f.s.RemoveTenant(ctx, "acme", acme.Created); err == nil || errors.Is(err, ErrTenantUnknown) {
		t.Errorf("remove: %v", err)
	}
	if _, err := f.s.Tenant(ctx, "acme"); err != nil {
		t.Errorf("the tenant went without a marker: %v", err)
	}
}

// When a removed tenant's folder cannot be moved away the tenant is still
// removed, no new one gets its files, and a later sweep deletes them.
func TestRemoveTenantRenameFails(t *testing.T) {
	if os.Getuid() == 0 {
		t.Skip("root can write anywhere")
	}
	f := newFixture(t)
	ctx := context.Background()
	f.tenant(t, "acme")
	f.put(t, "acme", []byte("one"))
	acme, err := f.s.Tenant(ctx, "acme")
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Join(f.dir, "tenants")
	if err := os.Chmod(dir, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.Chmod(dir, 0o700) })
	if err := f.s.RemoveTenant(ctx, "acme", acme.Created); err != nil {
		t.Fatal(err)
	}
	if got := f.tenantFolders(t); !slices.Equal(got, []string{"acme"}) {
		t.Fatalf("the rename did not fail: %v", got)
	}
	if _, err := f.s.AddTenant(ctx, "acme"); err == nil {
		t.Error("a new tenant took over the folder")
	}
	if _, err := f.s.Tenant(ctx, "acme"); !errors.Is(err, ErrTenantUnknown) {
		t.Errorf("after a refused add: %v", err)
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if _, err := f.s.Sweep(ctx); err != nil {
		t.Fatal(err)
	}
	if got := f.tenantFolders(t); len(got) != 0 {
		t.Errorf("folders after a sweep: %v", got)
	}
}

// RetentionDrops counts what the new values drop and the old ones keep, and
// the next Prune deletes exactly that.
func TestRetentionDrops(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.tenant(t, "acme")
	for _, tag := range []string{"d5", "d4", "d3", "d2", "d1"} { // named by their age in days
		m, n := f.push(t, "acme", map[string][]byte{"a": []byte(tag)})
		if _, _, err := f.s.Commit(ctx, "acme", "app", tag, m, n); err != nil {
			t.Fatal(err)
		}
		f.advance(24 * time.Hour)
	}
	set := func(days, last int) {
		t.Helper()
		if err := f.s.SetRetention(ctx, "acme", "app", days, last); err != nil {
			t.Fatal(err)
		}
	}
	for _, c := range []struct {
		days, last, newDays, newLast int
		count                        int
		oldest, newest               string
	}{
		{30, 7, 0, 1, 4, "d5", "d2"},
		{30, 7, 3, 1, 2, "d5", "d4"},
		{30, 7, 30, 1, 0, "", ""}, // the days still keep them all
		{30, 7, 0, 5, 0, "", ""},  // the count still does
		{30, 7, 60, 9, 0, "", ""},
		{3, 1, 0, 2, 1, "d3", "d3"},       // d5 and d4 go already
		{0, 1, 1 << 40, 1, 0, "", ""},     // no overflow
		{1 << 40, 1, 0, 1, 4, "d5", "d2"}, // nor in the old value
	} {
		set(c.days, c.last)
		d, err := f.s.RetentionDrops(ctx, "acme", "app", c.newDays, c.newLast)
		if err != nil {
			t.Fatal(err)
		}
		var oldest, newest string
		if d.Oldest != nil {
			oldest, newest = d.Oldest.Tag, d.Newest.Tag
		}
		if d.Count != c.count || oldest != c.oldest || newest != c.newest {
			t.Errorf("%d/%d to %d/%d: %d, %s to %s", c.days, c.last, c.newDays, c.newLast, d.Count, oldest, newest)
		}
	}
	_, err := f.s.RetentionDrops(ctx, "acme", "nope", 1, 1)
	wantCode(t, err, 404, "JOB_UNKNOWN")

	set(1<<40, 1)
	if n, err := f.s.Prune(ctx); err != nil || n != 0 {
		t.Errorf("prune with a huge keep_days: %d %v", n, err)
	}
	set(3, 1)
	if n, err := f.s.Prune(ctx); err != nil || n != 2 {
		t.Errorf("prune: %d %v", n, err)
	}
}
