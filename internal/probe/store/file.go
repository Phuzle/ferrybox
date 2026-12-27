package store

import (
	"encoding/binary"
	"errors"
	"fmt"
	"hash/crc32"
	"io"
	"os"
	"path/filepath"
)

var errNotPlain = errors.New("not a plain file")

// openPlain opens a file that is one: no link is followed, and a pipe or a
// device does not hold us up.
func openPlain(path string, flag int) (*os.File, error) {
	f, err := os.OpenFile(path, flag|noFollow, 0)
	if err != nil {
		if isLink(err) {
			return nil, fmt.Errorf("%s: %w", path, errNotPlain)
		}
		return nil, err
	}
	if st, err := f.Stat(); err != nil || !st.Mode().IsRegular() {
		f.Close()
		return nil, errors.Join(err, fmt.Errorf("%s: %w", path, errNotPlain))
	}
	return f, nil
}

// ReadPlain reads a file of at most limit bytes, with the care of openPlain.
func ReadPlain(path string, limit int64) ([]byte, error) {
	f, err := openPlain(path, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err == nil && int64(len(b)) > limit {
		err = fmt.Errorf("%s is larger than %d KB", path, limit>>10)
	}
	if err != nil {
		return nil, err
	}
	return b, nil
}

// WriteWhole replaces a file at once: a crash leaves the old one or the new
// one.
func WriteWhole(path string, b []byte, mode os.FileMode, sync bool) error {
	tmp := path + ".new"
	os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL|noFollow, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if err == nil && sync {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		os.Remove(tmp)
		return err
	}
	if d, derr := os.Open(filepath.Dir(path)); sync && derr == nil {
		d.Sync() // not every file system can
		d.Close()
	}
	return nil
}

// makeFile makes a file of zeros that has its room on the disk.
func makeFile(path string, size int64) (*os.File, error) {
	tmp := path + ".new"
	os.Remove(tmp)
	f, err := os.OpenFile(tmp, os.O_RDWR|os.O_CREATE|os.O_EXCL|noFollow, 0o644)
	if err != nil {
		return nil, err
	}
	zero := make([]byte, 64<<10)
	for left := size; err == nil && left > 0; {
		var n int
		n, err = f.Write(zero[:min(left, int64(len(zero)))])
		left -= int64(n)
	}
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		f.Close()
		os.Remove(tmp)
		return nil, err
	}
	return f, nil
}

// A slot file has two slots that are written in turn, so that one is always
// whole: magic, seq (8), length (4), CRC-32C over all but itself (4), payload.
const (
	SlotSize = 128 << 10
	slotHead = 20
)

// ErrTooLarge is Slots.Write's answer to more than fits.
var ErrTooLarge = errors.New("too large for its slot")

// Slots is the writer of a slot file.
type Slots struct {
	path string
	f    *os.File
	seq  uint64
}

// OpenSlots opens a slot file, or makes it, and gives what was written last.
// Like a ring, it tries again later when there is no room.
func OpenSlots(path string) (*Slots, []byte, error) {
	s := &Slots{path: path}
	last, err := s.open()
	return s, last, err
}

func (s *Slots) open() ([]byte, error) {
	f, err := openPlain(s.path, os.O_RDWR)
	if err == nil {
		if st, serr := f.Stat(); serr != nil || st.Size() != 2*SlotSize {
			f.Close()
			err = os.ErrNotExist
		}
	}
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) && !errors.Is(err, errNotPlain) {
			return nil, err
		}
		if f, err = makeFile(s.path, 2*SlotSize); err != nil {
			return nil, err
		}
	}
	s.f = f
	last, seq := newestSlot(f)
	s.seq = max(s.seq, seq)
	return last, nil
}

func (s *Slots) Write(payload []byte) error {
	if len(payload) > SlotSize-slotHead {
		return ErrTooLarge
	}
	if s.f == nil {
		if _, err := s.open(); err != nil {
			return err
		}
	}
	b := make([]byte, slotHead, slotHead+len(payload))
	copy(b, magic[:])
	binary.LittleEndian.PutUint64(b[4:], s.seq+1)
	binary.LittleEndian.PutUint32(b[12:], uint32(len(payload)))
	b = append(b, payload...)
	binary.LittleEndian.PutUint32(b[16:], slotSum(b))
	if _, err := s.f.WriteAt(b, int64((s.seq+1)%2)*SlotSize); err != nil {
		return err
	}
	s.seq++
	return nil
}

func (s *Slots) Close() error {
	if s.f == nil {
		return nil
	}
	return s.f.Close()
}

func slotSum(b []byte) uint32 {
	return crc32.Update(crc32.Checksum(b[:16], table), table, b[slotHead:])
}

func newestSlot(f io.ReaderAt) (last []byte, seq uint64) {
	for i := range int64(2) {
		b := make([]byte, slotHead)
		if _, err := f.ReadAt(b, i*SlotSize); err != nil || [4]byte(b[:4]) != magic {
			continue
		}
		n, at := binary.LittleEndian.Uint32(b[12:]), binary.LittleEndian.Uint64(b[4:])
		if n > SlotSize-slotHead || last != nil && at < seq {
			continue
		}
		b = append(b, make([]byte, n)...)
		if _, err := f.ReadAt(b[slotHead:], i*SlotSize+slotHead); err != nil || slotSum(b) != binary.LittleEndian.Uint32(b[16:]) {
			continue
		}
		last, seq = b[slotHead:], at
	}
	return last, seq
}

// ReadSlots is the last state, for a reader. nil when there is none.
func ReadSlots(path string) ([]byte, error) {
	f, err := openPlain(path, os.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	last, _ := newestSlot(f)
	return last, nil
}
