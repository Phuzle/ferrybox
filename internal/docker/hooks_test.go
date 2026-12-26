package docker

import (
	"strings"
	"testing"
	"time"
)

func TestHooks(t *testing.T) {
	s := &Service{}
	var snaps []Snapshot
	var heard []Event
	s.OnRound(func(x Snapshot) { snaps = append(snaps, x) })
	s.OnEvent(func(e Event) { heard = append(heard, e) })
	s.boxes = map[string]*box{"b": {c: Container{ID: "b", Name: "b"}}, "a": {c: Container{ID: "a", Name: "a"}}}
	s.stale, s.dirty, s.asked = map[string]bool{}, map[string]bool{}, make(chan struct{}, 1)
	s.tellRound(time.Unix(1000, 0))
	if len(snaps) != 1 || len(snaps[0].Containers) != 2 || snaps[0].Containers[0].Name != "a" || !snaps[0].At.Equal(time.Unix(1000, 0)) {
		t.Fatalf("the round told %+v", snaps)
	}
	s.events(strings.NewReader(`{"Action":"die","Actor":{"ID":"a","Attributes":{"name":"web","exitCode":"137"}},"timeNano":1500000000}
{"Action":"oom","Actor":{"ID":"a","Attributes":{"name":"web"}},"timeNano":1600000000}`), "")
	if len(heard) != 2 || heard[0].Name != "web" || heard[0].Exit == nil || *heard[0].Exit != 137 || heard[1].Action != "oom" || heard[1].Exit != nil {
		t.Fatalf("the events told %+v", heard)
	}
	if !s.dirty["a"] {
		t.Error("an event does not have its container read again any more")
	}
}

func TestLow(t *testing.T) {
	if (*Machine)(nil).memoryLow() || (&Machine{}).memoryLow() || (&Machine{}).diskLow() {
		t.Error("what was not measured is not low")
	}
	if m := (&Machine{Memory: 100, MemoryUsed: 80, Disk: 100, DiskUsed: 90}); m.memoryLow() || m.diskLow() {
		t.Error("a fifth of the memory and a tenth of the disk left is not low yet")
	}
	if m := (&Machine{Memory: 100, MemoryUsed: 81, Disk: 100, DiskUsed: 91}); !m.memoryLow() || !m.diskLow() {
		t.Error("that is low")
	}
}
