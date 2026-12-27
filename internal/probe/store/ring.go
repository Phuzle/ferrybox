// Package store keeps the probe's figures in files that never grow: rings of
// blocks that are overwritten in place, and a slot file for its state. All
// have checksums, so what a crash or a full disk left half written is known
// as such and skipped.
package store

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"slices"
)

// A ring is blocks of BlockSize. A block begins with a header and has records
// after it; it is only ever appended to, until the next one is begun:
//
//	header: magic, seq (8), the time of its first record (8), CRC-32C (4)
//	record: length (2), CRC-32C over the block's seq and the payload (4), payload
//
// The block of number seq is at seq modulo the number of blocks.
const (
	BlockSize  = 8 << 10
	headerSize = 24
	recordHead = 6
	// MaxRecord is the longest payload.
	MaxRecord = BlockSize - headerSize - recordHead
	// maxWaiting is how many full blocks wait in memory for a disk that
	// takes none, before the oldest is given up.
	maxWaiting = 8
)

var (
	magic = [4]byte{'F', 'B', 'X', '1'}
	table = crc32.MakeTable(crc32.Castagnoli)
)

type block struct {
	seq   uint64
	buf   []byte
	used  int
	clean int // what is on the disk already
}

func newBlock(seq uint64, at int64) *block {
	b := &block{seq: seq, buf: make([]byte, BlockSize), used: headerSize}
	copy(b.buf, magic[:])
	binary.LittleEndian.PutUint64(b.buf[4:], seq)
	binary.LittleEndian.PutUint64(b.buf[12:], uint64(at))
	binary.LittleEndian.PutUint32(b.buf[20:], crc32.Checksum(b.buf[:20], table))
	return b
}

func (b *block) renumber(seq uint64) *block {
	_, at, _ := parseHeader(b.buf)
	n := newBlock(seq, at)
	records(b.buf, b.seq, func(p []byte) { n.add(p) })
	return n
}

func (b *block) add(payload []byte) {
	binary.LittleEndian.PutUint16(b.buf[b.used:], uint16(len(payload)))
	binary.LittleEndian.PutUint32(b.buf[b.used+2:], recordSum(b.seq, payload))
	copy(b.buf[b.used+recordHead:], payload)
	b.used += recordHead + len(payload)
}

func parseHeader(b []byte) (seq uint64, at int64, ok bool) {
	if len(b) < headerSize || [4]byte(b[:4]) != magic || crc32.Checksum(b[:20], table) != binary.LittleEndian.Uint32(b[20:]) {
		return 0, 0, false
	}
	return binary.LittleEndian.Uint64(b[4:]), int64(binary.LittleEndian.Uint64(b[12:])), true
}

func recordSum(seq uint64, payload []byte) uint32 {
	var s [8]byte
	binary.LittleEndian.PutUint64(s[:], seq)
	return crc32.Update(crc32.Checksum(s[:], table), table, payload)
}

// records calls do for each record of a block that is whole, and says where
// they end. The payload is only good until do returns.
func records(b []byte, seq uint64, do func(payload []byte)) (end int) {
	at := headerSize
	for at+recordHead <= len(b) {
		n := int(binary.LittleEndian.Uint16(b[at:]))
		if n == 0 || at+recordHead+n > len(b) {
			break
		}
		p := b[at+recordHead : at+recordHead+n]
		if recordSum(seq, p) != binary.LittleEndian.Uint32(b[at+2:]) {
			break
		}
		if do != nil {
			do(p)
		}
		at += recordHead + n
	}
	return at
}

// Ring is the writer of a ring file. It is used by one goroutine.
type Ring struct {
	path    string
	blocks  int
	f       *os.File // nil while the disk has no room for the file
	now     *block
	waiting []*block
}

// OpenRing opens a ring file, or makes it with all its blocks, so that it
// needs no room later. last gets the records of the block that goes on. When
// the file cannot be made, the ring works in memory, and every Flush tries
// again: err is for the log only.
func OpenRing(path string, blocks int, last func(payload []byte)) (*Ring, error) {
	r := &Ring{path: path, blocks: blocks}
	err := r.open(last)
	return r, err
}

func (r *Ring) open(last func([]byte)) error {
	size := int64(r.blocks) * BlockSize
	f, err := openPlain(r.path, os.O_RDWR)
	if err == nil {
		if st, serr := f.Stat(); serr != nil || st.Size() != size {
			f.Close()
			err = os.ErrNotExist // of another version, or cut: begin anew
		}
	}
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, errNotPlain) {
			return err
		}
		if f, err = makeFile(r.path, size); err != nil {
			return err
		}
	}
	r.f = f
	heads, err := readHeads(f, r.blocks)
	if err != nil || len(heads) == 0 {
		return err
	}
	h := heads[len(heads)-1]
	if r.now != nil {
		// It could not be opened until now, and what is in memory comes after
		// what is in it.
		for i, b := range r.waiting {
			r.waiting[i] = b.renumber(h.seq + 1 + uint64(i))
		}
		r.now = r.now.renumber(h.seq + 1 + uint64(len(r.waiting)))
		return nil
	}
	b := &block{seq: h.seq, buf: make([]byte, BlockSize)}
	if _, err := f.ReadAt(b.buf, h.offset); err != nil {
		return err
	}
	b.used = records(b.buf, h.seq, last)
	b.clean = b.used
	if slices.ContainsFunc(b.buf[b.used:], func(c byte) bool { return c != 0 }) {
		// A record that did not make it. It must not come back to life
		// behind a new one.
		clear(b.buf[b.used:])
		if _, err := f.WriteAt(b.buf[b.used:], h.offset+int64(b.used)); err != nil {
			return err
		}
	}
	r.now = b
	return nil
}

// Fits says whether a payload of n bytes goes into the block that is begun.
func (r *Ring) Fits(n int) bool {
	return r.now != nil && r.now.used+recordHead+n <= BlockSize
}

// Next begins a new block. at is the time of its first record.
func (r *Ring) Next(at int64) {
	seq := uint64(1)
	if r.now != nil {
		seq = r.now.seq + 1
		if r.now.clean < r.now.used {
			r.waiting = append(r.waiting, r.now)
			if len(r.waiting) > maxWaiting {
				r.waiting = slices.Delete(r.waiting, 0, 1)
			}
		}
	}
	r.now = newBlock(seq, at)
}

// Append adds a record to memory; Flush writes it.
func (r *Ring) Append(at int64, payload []byte) error {
	if len(payload) == 0 || len(payload) > MaxRecord {
		return fmt.Errorf("a record of %d bytes", len(payload))
	}
	if !r.Fits(len(payload)) {
		r.Next(at)
	}
	r.now.add(payload)
	return nil
}

// Flush writes what is new. After an error everything is still in memory, and
// the next Flush writes it.
func (r *Ring) Flush() error {
	if r.now == nil || len(r.waiting) == 0 && r.now.clean == r.now.used {
		return nil
	}
	if r.f == nil {
		if err := r.open(nil); err != nil {
			return err
		}
	}
	for len(r.waiting) > 0 {
		if err := r.write(r.waiting[0]); err != nil {
			return err
		}
		r.waiting = r.waiting[1:]
	}
	return r.write(r.now)
}

func (r *Ring) write(b *block) error {
	end := b.used
	if b.clean == 0 {
		end = BlockSize // nothing of the block that was here before stays
	}
	if b.clean == end {
		return nil
	}
	at := int64(b.seq%uint64(r.blocks)) * BlockSize
	if _, err := r.f.WriteAt(b.buf[b.clean:end], at+int64(b.clean)); err != nil {
		return err
	}
	b.clean = b.used
	return nil
}

// Close writes the rest.
func (r *Ring) Close() error {
	err := r.Flush()
	if r.f != nil {
		err = errors.Join(err, r.f.Close())
		r.f = nil
	}
	return err
}

type head struct {
	seq    uint64
	at     int64
	offset int64
}

// readHeads are a ring's blocks, the oldest first.
func readHeads(f io.ReaderAt, blocks int) ([]head, error) {
	var out []head
	b := make([]byte, headerSize)
	for i := range int64(blocks) {
		if _, err := f.ReadAt(b, i*BlockSize); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return nil, err
		}
		if seq, at, ok := parseHeader(b); ok && seq%uint64(blocks) == uint64(i) {
			out = append(out, head{seq, at, i * BlockSize})
		}
	}
	slices.SortFunc(out, func(a, b head) int {
		if a.seq < b.seq {
			return -1
		}
		return 1
	})
	return out, nil
}

// Read calls do for the records of every block that can have one after since,
// the oldest first, and block before each of them. It may run while another
// process writes. A file that is not there has no records.
func Read(path string, since int64, block func(), do func(payload []byte)) error {
	f, err := openPlain(path, os.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return err
	}
	heads, err := readHeads(f, int(min(st.Size(), 64<<20)/BlockSize))
	if err != nil {
		return err
	}
	buf := make([]byte, BlockSize)
	for i, h := range heads {
		// A block's last record is about as old as the next block's first.
		if i+1 < len(heads) && heads[i+1].at <= since && h.at <= since {
			continue
		}
		if _, err := f.ReadAt(buf, h.offset); err != nil {
			return err
		}
		// Written anew since the headers were read: its turn has passed.
		if seq, _, ok := parseHeader(buf); !ok || seq != h.seq {
			continue
		}
		if block != nil {
			block()
		}
		records(buf, h.seq, do)
	}
	return nil
}
