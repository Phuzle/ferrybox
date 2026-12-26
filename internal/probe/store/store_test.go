package store

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/probe"
)

func point(at int64, containers int) Point {
	p := Point{Mounts: []string{"/", "/srv/data"}}
	p.Sample = probe.Sample{At: at, Step: 60, CPU: 12.34, CPUMax: 50.5, Load: 1.25, Memory: 3 << 30, Swap: 1 << 20,
		Disks: []int64{40 << 30, 7 << 40}, Read: 123456, Write: 7, NetIn: 1 << 33, NetOut: at % 1000}
	for i := range containers {
		if p.Containers == nil {
			p.Containers = map[string]probe.Use{}
		}
		p.Containers[fmt.Sprintf("%012x", i*7919)] = probe.Use{CPU: 0.125 * float64(i), Memory: int64(i+1) << 20, Limit: int64(i%3) << 28}
	}
	return p
}

func all(t *testing.T, path string, since int64) (out []Point) {
	t.Helper()
	if err := ReadSeries(path, since, func(p Point) bool { out = append(out, p); return true }); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestSeries(t *testing.T) {
	path := filepath.Join(t.TempDir(), "minutes")
	s, err := OpenSeries(path, 3)
	if err != nil {
		t.Fatal(err)
	}
	var want []Point
	for i := range int64(300) {
		p := point(1000+60*i, int(i%20))
		want = append(want, p)
		if err := s.Add(p); err != nil {
			t.Fatal(err)
		}
		if i%7 == 0 {
			if err := s.Flush(); err != nil {
				t.Fatal(err)
			}
		}
		if i%50 == 49 { // the probe is started again
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			if s, err = OpenSeries(path, 3); err != nil {
				t.Fatal(err)
			}
		}
	}
	s.Close()
	got := all(t, path, 0)
	if len(got) < 60 || len(got) == len(want) {
		t.Fatalf("%d of %d are kept in 3 blocks", len(got), len(want))
	}
	if !reflect.DeepEqual(got, want[len(want)-len(got):]) {
		t.Error("what is read is not what was written")
	}
	if got := all(t, path, 1000+60*289); len(got) != 10 {
		t.Errorf("%d after the time", len(got))
	}
	if st, _ := os.Stat(path); st.Size() != 3*BlockSize {
		t.Errorf("the file has %d bytes", st.Size())
	}
}

// The files hold what they are meant to hold, also with the most containers.
func TestAWeekFits(t *testing.T) {
	path := filepath.Join(t.TempDir(), "minutes")
	s, err := OpenSeries(path, 640)
	if err != nil {
		t.Fatal(err)
	}
	const week = 7 * 24 * 60
	r := rand.New(rand.NewPCG(1, 2))
	for i := range int64(week + 100) {
		p := point(1.79e9+60*i, MaxContainers+10)
		p.CPU, p.CPUMax, p.Read, p.Write = 100*r.Float64(), 100, r.Int64N(1<<30), r.Int64N(1<<30)
		for id, u := range p.Containers {
			u.Memory, u.CPU = r.Int64N(2<<30), r.Float64()
			p.Containers[id] = u
		}
		if err := s.Add(p); err != nil {
			t.Fatal(err)
		}
		if i%60 == 0 {
			s.Flush()
		}
	}
	s.Close()
	got := all(t, path, 0)
	if len(got) < week {
		t.Errorf("%.1f days with %d containers", float64(len(got))/24/60, MaxContainers)
	}
	if n := len(got[0].Containers); n != MaxContainers {
		t.Errorf("%d containers", n)
	}
}

// A crash can leave any part of the last write.
func TestHalfWritten(t *testing.T) {
	path := filepath.Join(t.TempDir(), "minutes")
	s, _ := OpenSeries(path, 4)
	for i := range int64(60) {
		s.Add(point(60*(i+1), 5))
	}
	s.Flush()
	before, _ := os.ReadFile(path)
	for i := range int64(3) {
		s.Add(point(60*(i+61), 5))
	}
	s.Close()
	after, _ := os.ReadFile(path)
	first := 0
	for first < len(before) && before[first] == after[first] {
		first++
	}
	last := len(after)
	for last > 0 && before[last-1] == after[last-1] {
		last--
	}
	for cut := first; cut <= last; cut += 3 {
		torn := append(append([]byte{}, after[:cut]...), before[cut:]...)
		if err := os.WriteFile(path, torn, 0o644); err != nil {
			t.Fatal(err)
		}
		n := len(all(t, path, 0))
		s, err := OpenSeries(path, 4)
		if err != nil {
			t.Fatal(err)
		}
		s.Add(point(60*100, 5))
		s.Close()
		got := all(t, path, 0)
		if len(got) != n+1 || got[len(got)-1].At != 6000 {
			t.Fatalf("cut at %d: %d, then %d", cut, n, len(got))
		}
	}
}

// The other half: later parts of a write arrived, earlier ones did not.
func TestHoles(t *testing.T) {
	path := filepath.Join(t.TempDir(), "events")
	r, _ := OpenRing(path, 4, nil)
	for i := range 40 {
		r.Append(int64(i), bytes.Repeat([]byte{byte(i + 1)}, 100))
	}
	r.Close()
	whole, _ := os.ReadFile(path)
	for at := BlockSize; at < BlockSize+5000; at += 97 {
		b := bytes.Clone(whole)
		clear(b[at : at+50])
		os.WriteFile(path, b, 0o644)
		r, err := OpenRing(path, 4, nil)
		if err != nil {
			t.Fatal(err)
		}
		r.Append(99, []byte("after"))
		r.Close()
		var got [][]byte
		Read(path, 0, nil, func(p []byte) { got = append(got, bytes.Clone(p)) })
		if len(got) == 0 || string(got[len(got)-1]) != "after" {
			t.Fatalf("hole at %d: %d records", at, len(got))
		}
		for i, p := range got[:len(got)-1] {
			if p[0] != byte(i+1) || len(p) != 100 {
				t.Fatalf("hole at %d: record %d is wrong", at, i)
			}
		}
	}
}

func TestNoRoom(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "later")
	path := filepath.Join(dir, "minutes")
	s, err := OpenSeries(path, 8)
	if err == nil {
		t.Fatal("a file in no folder")
	}
	for i := range int64(50) {
		if err := s.Add(point(60*(i+1), 3)); err != nil {
			t.Fatal(err)
		}
		if s.Flush() == nil {
			t.Fatal("nothing was written")
		}
	}
	os.Mkdir(dir, 0o755) // there is room again
	if err := s.Flush(); err != nil {
		t.Fatal(err)
	}
	s.Add(point(60*51, 3))
	s.Close()
	if got := all(t, path, 0); len(got) != 51 {
		t.Errorf("%d are there", len(got))
	}

	// A file that could not be opened is gone on with.
	os.Chmod(path, 0)
	if os.Getuid() != 0 {
		s, err = OpenSeries(path, 8)
		if err == nil {
			t.Fatal("opened")
		}
		s.Add(point(60*52, 2))
		os.Chmod(path, 0o644)
		if err := s.Close(); err != nil {
			t.Fatal(err)
		}
		if got := all(t, path, 0); len(got) != 52 || got[51].At != 60*52 {
			t.Errorf("%d are there", len(got))
		}
	}
	os.Chmod(path, 0o644)

	// Kept in memory, but not without end.
	r, _ := OpenRing(filepath.Join(t.TempDir(), "no", "ring"), 8, nil)
	for range 5000 {
		r.Append(1, make([]byte, 1000))
	}
	if len(r.waiting) > maxWaiting {
		t.Errorf("%d blocks in memory", len(r.waiting))
	}
}

func TestAnotherSizeBeginsAnew(t *testing.T) {
	path := filepath.Join(t.TempDir(), "minutes")
	for _, blocks := range []int{4, 8} {
		s, err := OpenSeries(path, blocks)
		if err != nil {
			t.Fatal(err)
		}
		s.Add(point(60, 1))
		s.Close()
		if n := len(all(t, path, 0)); n != 1 {
			t.Errorf("%d", n)
		}
	}
}

func TestSlots(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state")
	s, last, err := OpenSlots(path)
	if err != nil || last != nil {
		t.Fatal(err, last)
	}
	for i := range 5 {
		if err := s.Write([]byte(strings.Repeat(fmt.Sprint(i), 10000))); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Write(make([]byte, SlotSize)); !errors.Is(err, ErrTooLarge) {
		t.Error(err)
	}
	s.Close()
	b, err := ReadSlots(path)
	if err != nil || b[0] != '4' {
		t.Fatal(err)
	}
	// The newest is torn: the one before counts, and is not overwritten next.
	f, _ := os.OpenFile(path, os.O_RDWR, 0)
	f.WriteAt([]byte("x"), SlotSize+500)
	f.Close()
	s, last, _ = OpenSlots(path)
	if last[0] != '3' {
		t.Errorf("%c", last[0])
	}
	s.Write([]byte("5"))
	s.Close()
	if b, _ := ReadSlots(path); string(b) != "5" {
		t.Errorf("%.10s", b)
	}
	if f, _ := os.ReadFile(path); !bytes.Contains(f, []byte(strings.Repeat("3", 10000))) {
		t.Error("the whole one was overwritten")
	}
	if b, err := ReadSlots(path + "x"); b != nil || err != nil {
		t.Error(b, err)
	}
}

func TestPlainFilesOnly(t *testing.T) {
	dir := t.TempDir()
	secret := filepath.Join(dir, "secret")
	os.WriteFile(secret, []byte("secret"), 0o600)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(secret, link); err != nil {
		t.Skip(err)
	}
	if b, err := ReadPlain(link, 100); err == nil {
		t.Errorf("read through a link: %s", b)
	}
	if _, err := ReadPlain(dir, 100); err == nil {
		t.Error("read a folder")
	}
	if _, err := ReadPlain(secret, 5); err == nil {
		t.Error("read more than the limit")
	}
	if b, err := ReadPlain(secret, 6); err != nil || string(b) != "secret" {
		t.Error(b, err)
	}
	if err := WriteWhole(link, []byte("new"), 0o644, true); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(secret); string(b) != "secret" {
		t.Error("wrote through a link")
	}
	if list, _ := os.ReadDir(dir); len(list) != 2 {
		t.Errorf("%v", list)
	}
}

func FuzzReadSeries(f *testing.F) {
	path := filepath.Join(f.TempDir(), "seed")
	s, _ := OpenSeries(path, 2)
	for i := range int64(100) {
		s.Add(point(60*i, 3))
	}
	s.Close()
	seed, _ := os.ReadFile(path)
	f.Add(seed, uint16(0), byte(0))
	f.Add(seed, uint16(9000), byte(7))
	f.Fuzz(func(t *testing.T, b []byte, at uint16, with byte) {
		if len(b) > 0 {
			b = bytes.Clone(b)
			b[int(at)%len(b)] ^= with
		}
		path := filepath.Join(t.TempDir(), "f")
		os.WriteFile(path, b, 0o644)
		ReadSeries(path, 0, func(Point) bool { return true })
		ReadSlots(path)
		s, err := OpenSeries(path, max(len(b)/BlockSize, 1))
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Add(point(1, 1)); err != nil {
			t.Fatal(err)
		}
		s.Close()
	})
}

// What passes the checksum is still not trusted.
func FuzzDecode(f *testing.F) {
	f.Add(encode(point(60, 3), &names{}))
	f.Fuzz(func(t *testing.T, b []byte) {
		var n names
		if p, ok := decode(b, &n); ok {
			var again names
			q, ok := decode(encode(p, &again), &again)
			_ = q
			if !ok && len(p.Mounts) <= maxMounts {
				t.Errorf("%+v is not read again", p)
			}
		}
	})
}
