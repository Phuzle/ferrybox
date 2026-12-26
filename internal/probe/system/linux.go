//go:build linux

package system

import (
	"encoding/binary"
	"io"
	"syscall"
	"time"
	"unsafe"
)

// readInto reads a whole small file with as little work as there is: this
// runs hundreds of times a minute.
func readInto(name string, buf *[]byte) ([]byte, error) {
	fd, err := syscall.Open(name, syscall.O_RDONLY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer syscall.Close(fd)
	n := 0
	for {
		if n == len(*buf) {
			if n >= 1<<20 {
				return nil, io.ErrShortBuffer
			}
			*buf = append(*buf, make([]byte, n)...)
		}
		m, err := syscall.Read(fd, (*buf)[n:])
		if err == syscall.EINTR {
			continue
		}
		if err != nil {
			return nil, err
		}
		if m == 0 {
			return (*buf)[:n], nil
		}
		n += m
	}
}

var direntBuf = make([]byte, 16<<10)

// readDirs are the folders in one. Only one goroutine reads.
func readDirs(name string) ([]string, error) {
	fd, err := syscall.Open(name, syscall.O_RDONLY|syscall.O_DIRECTORY|syscall.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	defer syscall.Close(fd)
	var out []string
	for {
		n, err := syscall.ReadDirent(fd, direntBuf)
		if err == syscall.EINTR {
			continue
		}
		if err != nil || n <= 0 {
			return out, err
		}
		// inode (8), offset (8), length (2), type (1), name, 0
		for b := direntBuf[:n]; len(b) > 19; {
			size := int(binary.NativeEndian.Uint16(b[16:]))
			if size < 20 || size > len(b) {
				break
			}
			if b[18] == syscall.DT_DIR || b[18] == syscall.DT_UNKNOWN {
				name := b[19:size]
				for i, c := range name {
					if c == 0 {
						name = name[:i]
						break
					}
				}
				if s := string(name); s != "." && s != ".." {
					out = append(out, s)
				}
			}
			b = b[size:]
		}
	}
}

func inode(name string) uint64 {
	var st syscall.Stat_t
	if syscall.Stat(name, &st) != nil {
		return 0
	}
	return st.Ino
}

// space counts as df does: what is kept back for root is neither used nor
// free, so the size is what programs can fill, and full is 100%.
func space(name string) (size, used int64, ok bool) {
	var st syscall.Statfs_t
	if syscall.Statfs(name, &st) != nil || st.Bsize <= 0 {
		return 0, 0, false
	}
	unit := uint64(st.Bsize)
	if st.Frsize > 0 {
		unit = uint64(st.Frsize)
	}
	taken := st.Blocks - min(st.Bfree, st.Blocks)
	return signed((taken + st.Bavail) * unit), signed(taken * unit), true
}

func usage() time.Duration {
	var u syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &u) != nil {
		return 0
	}
	return time.Duration(u.Utime.Nano() + u.Stime.Nano())
}

// watch counts the cgroups of containers that are made. A container that ends
// at once and is started again every minute is never seen by looking every 15
// seconds; here it is.
type watch struct {
	root string
	fd   int
	dirs map[string]int32
}

func newWatch(root string) (*watch, error) {
	fd, err := syscall.InotifyInit1(syscall.IN_CLOEXEC | syscall.IN_NONBLOCK)
	if err != nil {
		return nil, err
	}
	return &watch{root: root, fd: fd, dirs: map[string]int32{}}, nil
}

// on sets which cgroups are watched. One that is gone and made again has
// another watch, which adding it again gives.
func (w *watch) on(dirs []string) {
	now := map[string]int32{}
	for _, d := range dirs {
		if id, err := syscall.InotifyAddWatch(w.fd, w.root+d, syscall.IN_CREATE|syscall.IN_ONLYDIR); err == nil {
			now[d] = int32(id)
		}
	}
	for d, id := range w.dirs {
		if _, ok := now[d]; !ok {
			syscall.InotifyRmWatch(w.fd, uint32(id))
		}
	}
	w.dirs = now
}

// take reads what the kernel has kept for us since the last time: nothing
// wakes the probe for it. The kernel keeps 16384 of them.
func (w *watch) take() map[string]int {
	out := map[string]int{}
	buf := make([]byte, 4<<10)
	for {
		n, err := syscall.Read(w.fd, buf)
		if err == syscall.EINTR {
			continue
		}
		if err != nil || n <= 0 {
			return out
		}
		for b := buf[:n]; len(b) >= syscall.SizeofInotifyEvent; {
			e := (*syscall.InotifyEvent)(unsafe.Pointer(&b[0]))
			end := syscall.SizeofInotifyEvent + int(e.Len)
			if end > len(b) {
				break
			}
			name := b[syscall.SizeofInotifyEvent:end]
			for i, c := range name {
				if c == 0 {
					name = name[:i]
					break
				}
			}
			if id := containerID(string(name)); id != "" && e.Mask&syscall.IN_ISDIR != 0 {
				out[id]++
			}
			b = b[end:]
		}
	}
}
