package system

import (
	"testing"
	"time"
)

// BenchmarkRead is one look at this very machine; and its parts.
func BenchmarkRead(b *testing.B) {
	r := New()
	r.Read(time.Now())
	b.Run("all", func(b *testing.B) {
		b.ReportAllocs()
		for b.Loop() {
			r.round = 1
			r.Read(time.Now())
		}
	})
	for _, f := range []string{"/proc/stat", "/proc/meminfo", "/proc/loadavg", "/proc/vmstat", "/proc/diskstats", "/proc/net/dev", "/proc/self/mountinfo"} {
		b.Run(f, func(b *testing.B) {
			for b.Loop() {
				r.read(f)
			}
		})
	}
	b.Run("containers", func(b *testing.B) {
		for b.Loop() {
			r.containers(false)
		}
	})
	b.Run("walk", func(b *testing.B) {
		for b.Loop() {
			r.parents = nil
			r.containers(false)
		}
	})
	for _, c := range r.containers(false) {
		for _, f := range []string{"/cpu.stat", "/memory.current", "/memory.stat", "/memory.max", "/memory.events"} {
			b.Run("container"+f, func(b *testing.B) {
				for b.Loop() {
					r.read(c.Path + f)
				}
			})
		}
		break
	}
}
