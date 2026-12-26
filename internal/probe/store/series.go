package store

import (
	"encoding/binary"
	"encoding/hex"
	"math"
	"slices"

	"github.com/Phuzle/ferrybox/internal/probe"
)

// MaxContainers is how many containers a sample keeps, and maxMounts how many
// disks: the files hold a day and a week with that many.
const (
	MaxContainers = 64
	maxMounts     = 8
	maxMountName  = 255
)

// Point is a sample as it is kept: with the names of its disks, as the list
// of a server's disks changes.
type Point struct {
	probe.Sample
	Mounts []string
}

// names is what a block has named so far. A sample refers to its disks and
// containers by their place here, so a block can be read alone.
type names struct {
	mounts     []string
	containers []container
	last       int64 // the time of the last sample
}

type container struct {
	id    [6]byte
	limit int64
}

// Series writes samples to a ring.
type Series struct {
	ring  *Ring
	names names
}

// OpenSeries opens a ring of samples; about err see OpenRing.
func OpenSeries(path string, blocks int) (*Series, error) {
	s := &Series{}
	var err error
	s.ring, err = OpenRing(path, blocks, func(b []byte) { decode(b, &s.names) })
	return s, err
}

func (s *Series) Flush() error { return s.ring.Flush() }
func (s *Series) Close() error { return s.ring.Close() }

func (s *Series) Add(p Point) error {
	had := s.names
	b := encode(p, &s.names)
	if !s.ring.Fits(len(b)) {
		s.names = names{}
		b = encode(p, &s.names)
		s.ring.Next(p.At)
	}
	if err := s.ring.Append(p.At, b); err != nil {
		s.names = had
		return err
	}
	return nil
}

func kib(n int64) uint64 { return (uint64(max(n, 0)) + 512) >> 10 }

func times(f float64, n int) uint64 {
	if !(f > 0) { // nor NaN
		return 0
	}
	return uint64(min(f*float64(n)+0.5, 1<<40))
}

// encode writes, all as varints: new disks, new containers, and the sample.
func encode(p Point, n *names) []byte {
	b := make([]byte, 0, 256)
	u := func(v uint64) { b = binary.AppendUvarint(b, v) }

	mounts := p.Mounts[:min(len(p.Mounts), len(p.Disks), maxMounts)]
	at := make([]int, len(mounts))
	var fresh []string
	for i, m := range mounts {
		m = m[:min(len(m), maxMountName)]
		if at[i] = slices.Index(n.mounts, m); at[i] < 0 {
			at[i] = len(n.mounts)
			n.mounts = append(n.mounts, m)
			fresh = append(fresh, m)
		}
	}
	u(uint64(len(fresh)))
	for _, m := range fresh {
		u(uint64(len(m)))
		b = append(b, m...)
	}

	type use struct {
		at int
		probe.Use
	}
	uses := make([]use, 0, len(p.Containers))
	var added []container
	for _, id := range most(p.Containers) {
		c := container{limit: int64(kib(p.Containers[id].Limit))}
		if len(id) != 12 {
			continue
		}
		if _, err := hex.Decode(c.id[:], []byte(id)); err != nil {
			continue
		}
		i := slices.Index(n.containers, c)
		if i < 0 {
			i = len(n.containers)
			n.containers = append(n.containers, c)
			added = append(added, c)
		}
		uses = append(uses, use{i, p.Containers[id]})
	}
	u(uint64(len(added)))
	for _, c := range added {
		b = append(b, c.id[:]...)
		u(uint64(c.limit))
	}

	b = binary.AppendVarint(b, p.At-n.last)
	n.last = p.At
	u(uint64(max(p.Step, 0)))
	u(times(p.CPU, 100))
	u(times(p.CPUMax, 100))
	u(times(p.Load, 100))
	u(kib(p.Memory))
	u(kib(p.Swap))
	for _, v := range []int64{p.Read, p.Write, p.NetIn, p.NetOut} {
		u(uint64(max(v, 0)))
	}
	u(uint64(len(at)))
	for i, m := range at {
		u(uint64(m))
		u(kib(p.Disks[i]))
	}
	u(uint64(len(uses)))
	for _, c := range uses {
		u(uint64(c.at))
		u(times(c.CPU, 1000))
		u(kib(c.Memory))
	}
	return b
}

// most are the containers to keep, sorted by ID: all, or those that use the
// most memory.
func most(m map[string]probe.Use) []string {
	ids := make([]string, 0, len(m))
	for id := range m {
		ids = append(ids, id)
	}
	if len(ids) > MaxContainers {
		slices.SortFunc(ids, func(a, b string) int {
			if m[a].Memory != m[b].Memory {
				if m[a].Memory > m[b].Memory {
					return -1
				}
				return 1
			}
			if a < b {
				return -1
			}
			return 1
		})
		ids = ids[:MaxContainers]
	}
	slices.Sort(ids)
	return ids
}

// decode is encode's other way. A record has a checksum, so what does not fit
// here is of another version, or somebody made it: ok is false.
func decode(b []byte, n *names) (p Point, ok bool) {
	good := true
	u := func() uint64 {
		v, size := binary.Uvarint(b)
		if size <= 0 {
			good, b = false, nil
			return 0
		}
		b = b[size:]
		return v
	}
	take := func(size uint64) []byte {
		if size > uint64(len(b)) {
			good, b = false, nil
			return nil
		}
		t := b[:size]
		b = b[size:]
		return t
	}
	whole := func(unit uint64) int64 {
		v := u()
		if v > math.MaxInt64/unit {
			good = false
			return 0
		}
		return int64(v * unit)
	}

	for i := u(); good && i > 0; i-- {
		n.mounts = append(n.mounts, string(take(u())))
	}
	for i := u(); good && i > 0; i-- {
		var c container
		copy(c.id[:], take(6))
		c.limit = whole(1 << 10)
		if good {
			n.containers = append(n.containers, container{c.id, c.limit >> 10})
		}
	}
	gap, size := binary.Varint(b)
	if size <= 0 {
		return p, false
	}
	b = b[size:]
	n.last += gap
	p.At = n.last
	p.Step = int(min(u(), 1<<20))
	p.CPU = float64(u()) / 100
	p.CPUMax = float64(u()) / 100
	p.Load = float64(u()) / 100
	p.Memory, p.Swap = whole(1<<10), whole(1<<10)
	for _, v := range []*int64{&p.Read, &p.Write, &p.NetIn, &p.NetOut} {
		*v = whole(1)
	}
	for i := u(); good && i > 0; i-- {
		at, v := u(), whole(1<<10)
		if at >= uint64(len(n.mounts)) {
			return p, false
		}
		p.Mounts, p.Disks = append(p.Mounts, n.mounts[at]), append(p.Disks, v)
	}
	for i := u(); good && i > 0; i-- {
		at, cpu, mem := u(), u(), whole(1<<10)
		if at >= uint64(len(n.containers)) {
			return p, false
		}
		if p.Containers == nil {
			p.Containers = map[string]probe.Use{}
		}
		c := n.containers[at]
		p.Containers[hex.EncodeToString(c.id[:])] = probe.Use{CPU: float64(cpu) / 1000, Memory: mem, Limit: c.limit << 10}
	}
	return p, good
}

// ReadSeries calls do for every sample after since, in the order in which
// they were written, until it says no.
func ReadSeries(path string, since int64, do func(Point) bool) error {
	var n names
	on, bad := true, false
	return Read(path, since, func() { n, bad = names{}, false }, func(b []byte) {
		if !on || bad {
			return
		}
		p, ok := decode(b, &n)
		if !ok {
			bad = true
			return
		}
		if p.At > since {
			on = do(p)
		}
	})
}
