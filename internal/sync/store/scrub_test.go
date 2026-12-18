package store

import (
	"bytes"
	"context"
	"errors"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// A scrub finds damaged and missing blob files and marks them bad; a bad
// blob counts as not stored until an upload replaces it.
func TestScrub(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.tenant(t, "acme")
	f.tenant(t, "zeta")
	files := map[string][]byte{"a": bytes.Repeat([]byte("a"), 5000), "b": []byte("bee"), "c": []byte("sea")}
	man, size := f.push(t, "acme", files)
	if _, _, err := f.s.Commit(ctx, "acme", "app", "20261218T100000Z", man, size); err != nil {
		t.Fatal(err)
	}
	f.put(t, "zeta", []byte("other tenant"))
	if due, err := f.s.ScrubDue(ctx); err != nil || !due {
		t.Errorf("no scrub yet: due %v %v", due, err)
	}

	rep, err := f.s.Scrub(ctx, ScrubOptions{Rate: -1})
	if err != nil || rep.Bad != 0 || rep.Blobs != 5 || rep.Finished == "" {
		t.Fatalf("clean scrub: %+v %v", rep, err)
	}
	if due, _ := f.s.ScrubDue(ctx); due {
		t.Error("due right after a scrub")
	}
	f.advance(ScrubEvery)
	if due, _ := f.s.ScrubDue(ctx); !due {
		t.Error("not due a week later")
	}

	// Damage one chunk, lose another.
	da, db := protocol.Digest(files["b"]), protocol.Digest(files["c"])
	os.WriteFile(f.s.blobPath("acme", da), []byte("garbage"), 0o600)
	os.Remove(f.s.blobPath("acme", db))
	rep, err = f.s.Scrub(ctx, ScrubOptions{Rate: -1})
	if err != nil || rep.Bad != 2 || rep.Blobs != 5 {
		t.Fatalf("scrub: %+v %v", rep, err)
	}
	if last, _ := f.s.LastScrub(ctx); last == nil || last.ID != rep.ID || last.Bad != 2 {
		t.Errorf("last scrub %+v", last)
	}
	bad, _ := f.s.BadBlobs(ctx)
	if len(bad) != 2 {
		t.Fatalf("bad blobs %+v", bad)
	}
	dam, err := f.s.DamagedSnapshots(ctx)
	if err != nil || len(dam) != 1 || dam[0].Tag != "20261218T100000Z" || dam[0].Bad != 2 {
		t.Errorf("damaged snapshots %+v %v", dam, err)
	}
	// Bad blobs are not stored: missing lists them, a commit needs them,
	// a read is 404.
	miss, _ := f.s.Missing(ctx, "acme", []string{da, db, man})
	if len(miss) != 2 {
		t.Errorf("missing %v", miss)
	}
	_, _, err = f.s.Commit(ctx, "acme", "app", "20261219T100000Z", man, size)
	wantCode(t, err, http.StatusBadRequest, "BLOB_UNKNOWN")
	_, err = f.s.OpenBlob(ctx, "acme", da)
	wantCode(t, err, http.StatusNotFound, "BLOB_UNKNOWN")
	// A scrub does not read them again.
	rep, _ = f.s.Scrub(ctx, ScrubOptions{Rate: -1})
	if rep.Blobs != 3 || rep.Bad != 0 {
		t.Errorf("rescrub %+v", rep)
	}

	// An upload repairs them.
	for _, d := range []string{"b", "c"} {
		created, err := f.s.PutBlob(ctx, "acme", protocol.Digest(files[d]), int64(len(files[d])), Raw, bytes.NewReader(files[d]))
		if err != nil || !created {
			t.Fatalf("re-upload %s: %v %v", d, created, err)
		}
	}
	if bad, _ := f.s.BadBlobs(ctx); len(bad) != 0 {
		t.Errorf("still bad %+v", bad)
	}
	if got, err := f.s.ReadBlob(ctx, "acme", da); err != nil || string(got) != "bee" {
		t.Errorf("repaired blob: %q %v", got, err)
	}
	if _, _, err := f.s.Commit(ctx, "acme", "app", "20261219T100000Z", man, size); err != nil {
		t.Errorf("commit after repair: %v", err)
	}
	if dam, _ := f.s.DamagedSnapshots(ctx); len(dam) != 0 {
		t.Errorf("damaged after repair %+v", dam)
	}
}

func TestScrubOneAtATime(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.tenant(t, "acme")
	f.put(t, "acme", []byte("x"))
	var inner error
	var progress *ScrubReport
	_, err := f.s.Scrub(ctx, ScrubOptions{Rate: -1, OnStart: func() {
		progress = f.s.ScrubProgress()
		_, inner = f.s.Scrub(ctx, ScrubOptions{})
	}})
	if err != nil || !errors.Is(inner, ErrScrubRunning) || progress == nil {
		t.Errorf("outer %v, inner %v, progress %+v", err, inner, progress)
	}
	if f.s.ScrubProgress() != nil {
		t.Error("progress left after the scrub")
	}
	// A cancelled scrub is recorded as not finished.
	cctx, cancel := context.WithCancel(ctx)
	rep, err := f.s.Scrub(cctx, ScrubOptions{Rate: -1, OnStart: cancel})
	if err == nil || rep.Finished != "" {
		t.Errorf("cancelled: %+v %v", rep, err)
	}
	if last, _ := f.s.LastScrub(ctx); last == nil || last.Finished != "" || last.Error == "" {
		t.Errorf("last %+v", last)
	}
}

func TestScrubRate(t *testing.T) {
	f := newFixture(t)
	f.tenant(t, "acme")
	var stored int64
	for i := range 4 {
		d := f.put(t, "acme", bytes.Repeat([]byte{byte(i)}, 1000+i))
		_, s, _, _ := blobSize(context.Background(), f.db, "acme", d)
		stored += s
	}
	start := time.Now()
	if _, err := f.s.Scrub(context.Background(), ScrubOptions{Rate: stored * 4}); err != nil { // 250 ms worth
		t.Fatal(err)
	}
	if d := time.Since(start); d < 200*time.Millisecond {
		t.Errorf("rate not applied: %v", d)
	}
}

func TestJobs(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.tenant(t, "acme")
	f.tenant(t, "zeta")
	for i, tag := range []string{"20261218T100000Z", "20261218T110000Z"} {
		man, size := f.push(t, "acme", map[string][]byte{"a": []byte{byte(i)}})
		if _, _, err := f.s.Commit(ctx, "acme", "app", tag, man, size); err != nil {
			t.Fatal(err)
		}
		f.advance(time.Hour)
	}
	man, size := f.push(t, "zeta", map[string][]byte{"z": []byte("z")})
	f.s.Commit(ctx, "zeta", "db", "20261218T100000Z", man, size)
	f.s.SetRetention(ctx, "acme", "app", 3, 2)

	all, err := f.s.Jobs(ctx, "")
	if err != nil || len(all) != 2 {
		t.Fatalf("jobs %+v %v", all, err)
	}
	j := all[0]
	if j.Tenant != "acme" || j.Name != "app" || j.Snapshots != 2 || j.Newest != "20261218T110000Z" || j.KeepDays != 3 || j.KeepLast != 2 {
		t.Errorf("acme/app %+v", j)
	}
	if one, _ := f.s.Jobs(ctx, "zeta"); len(one) != 1 || one[0].Name != "db" {
		t.Errorf("zeta %+v", one)
	}
	rows, err := f.s.JobSnapshots(ctx, "acme", "app")
	if err != nil || len(rows) != 2 || rows[0].Tag != "20261218T110000Z" || rows[0].Files != 1 || rows[0].Bytes != 1 {
		t.Errorf("snapshots %+v %v", rows, err)
	}
	_, err = f.s.JobSnapshots(ctx, "acme", "nope")
	wantCode(t, err, http.StatusNotFound, "JOB_UNKNOWN")
}

// A blob that cannot be read for a reason that is not its damage (here a
// read error from the file system) is left as it is; many of them stop
// the scrub.
func TestScrubSkipsReadErrors(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.tenant(t, "acme")
	var digests []string
	for i := range MaxScrubSkips + 2 {
		digests = append(digests, f.put(t, "acme", []byte{byte(i), 1, 2, 3}))
	}
	unreadable := func(d string) {
		// A directory opens, then every read fails with EISDIR, as a disk
		// read error would.
		p := f.s.blobPath("acme", d)
		if err := os.Remove(p); err != nil {
			t.Fatal(err)
		}
		if err := os.Mkdir(p, 0o700); err != nil {
			t.Fatal(err)
		}
	}
	unreadable(digests[0])
	rep, err := f.s.Scrub(ctx, ScrubOptions{Rate: -1})
	if err != nil || rep.Bad != 0 || rep.Blobs != int64(len(digests)-1) || rep.Finished == "" ||
		!strings.Contains(rep.Error, "1 blobs could not be read") {
		t.Fatalf("one unreadable: %+v %v", rep, err)
	}
	if bad, _ := f.s.BadBlobs(ctx); len(bad) != 0 {
		t.Errorf("marked bad: %+v", bad)
	}
	for _, d := range digests[1 : MaxScrubSkips+1] {
		unreadable(d)
	}
	rep, err = f.s.Scrub(ctx, ScrubOptions{Rate: -1})
	if err == nil || !strings.Contains(err.Error(), "stopped") || rep.Finished != "" || rep.Bad != 0 {
		t.Fatalf("many unreadable: %+v %v", rep, err)
	}
	if last, _ := f.s.LastScrub(ctx); last == nil || !strings.Contains(last.Error, "stopped") {
		t.Errorf("last %+v", last)
	}
	if bad, _ := f.s.BadBlobs(ctx); len(bad) != 0 {
		t.Errorf("marked bad: %+v", bad)
	}
}
