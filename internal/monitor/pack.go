package monitor

import (
	"encoding/binary"
	"math"
)

// The metrics of a point, in the units they are kept in.
const (
	mCPU    = iota // 0.01 percent
	mCPUMax        // the highest, never less than mCPU
	mLoad          // 0.01
	mMemory        // kB, as the next two
	mSwap
	mDisk
	mRead // bytes a second, as the next three
	mWrite
	mIn
	mOut
	metrics
)

// narrow are the metrics of a container: the first ones that it has.
var (
	wideOrder   = []int{mCPU, mCPUMax, mLoad, mMemory, mSwap, mDisk, mRead, mWrite, mIn, mOut}
	narrowOrder = []int{mCPU, mCPUMax, mMemory}
)

func orderOf(wide bool) []int {
	if wide {
		return wideOrder
	}
	return narrowOrder
}

// slow metrics change little: how much they changed is kept.
var slow = [metrics]bool{mMemory: true, mSwap: true, mDisk: true}

// point is a time of the history. The zero point is one that nobody measured.
type point struct {
	ok bool
	v  [metrics]int64
}

// merge is the average of what was measured, and the highest of the peaks.
func merge(points []point) point {
	var out point
	n := int64(0)
	for _, p := range points {
		if !p.ok {
			continue
		}
		n++
		for m, v := range p.v {
			if m == mCPUMax {
				out.v[m] = max(out.v[m], v)
			} else {
				out.v[m] += v
			}
		}
	}
	if n == 0 {
		return point{}
	}
	for m := range out.v {
		if m != mCPUMax {
			out.v[m] = (out.v[m] + n/2) / n
		}
	}
	out.ok = true
	return out
}

// pack writes points small: numbers of as many bytes as they need. A point
// that nobody measured is one byte.
func pack(points []point, wide bool) []byte {
	b := make([]byte, 0, 16*len(points))
	var last [metrics]int64
	for _, p := range points {
		if !p.ok {
			b = append(b, 0)
			continue
		}
		for _, m := range orderOf(wide) {
			v := max(0, p.v[m])
			switch {
			case m == mCPU:
				b = binary.AppendUvarint(b, uint64(v)+1)
			case m == mCPUMax:
				b = binary.AppendUvarint(b, uint64(max(0, v-p.v[mCPU])))
			case slow[m]:
				b = binary.AppendVarint(b, v-last[m])
				last[m] = v
			default:
				b = binary.AppendUvarint(b, uint64(v))
			}
		}
	}
	return b
}

// unpack reads n points. What is damaged is as not measured.
func unpack(b []byte, n int, wide bool) []point {
	out := make([]point, n)
	var last [metrics]int64
	u := func() (int64, bool) {
		v, w := binary.Uvarint(b)
		if w <= 0 || v > math.MaxInt64 {
			return 0, false
		}
		b = b[w:]
		return int64(v), true
	}
	for i := range out {
		cpu, ok := u()
		if !ok {
			return out
		}
		if cpu == 0 {
			continue
		}
		p := point{ok: true}
		p.v[mCPU] = cpu - 1
		for _, m := range orderOf(wide)[1:] {
			if slow[m] {
				d, w := binary.Varint(b)
				if w <= 0 {
					return out
				}
				b = b[w:]
				last[m] += d
				p.v[m] = last[m]
				continue
			}
			v, ok := u()
			if !ok {
				return out
			}
			p.v[m] = v
			if m == mCPUMax {
				p.v[m] += p.v[mCPU]
			}
		}
		out[i] = p
	}
	return out
}
