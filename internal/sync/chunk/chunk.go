// Package chunk is the reference content-defined chunker for ferrybox Sync:
// FastCDC with normalized chunking, pinned as "fastcdc-v1" in docs/protocol.md
// (section 3). The TypeScript client must cut at exactly the same places, so
// nothing here may change without a new chunker id and new test vectors.
//
// It uses only the standard library.
package chunk

import (
	"errors"
	"io"
)

// The fastcdc-v1 parameters. See docs/protocol.md, section 3.2.
const (
	// ID names this chunker in manifests.
	ID = "fastcdc-v1"

	// MinSize is the smallest chunk, except the last chunk of an input.
	MinSize = 256 << 10 // 262144
	// AvgSize is the normalization point: before it the hard mask applies,
	// after it the easy one.
	AvgSize = 1 << 20 // 1048576
	// MaxSize is the largest chunk.
	MaxSize = 4 << 20 // 4194304

	// MaskS (22 one bits, the top of the word) applies from MinSize to AvgSize.
	MaskS uint64 = 0xfffffc0000000000
	// MaskL (18 one bits, the top of the word) applies from AvgSize to MaxSize.
	MaskL uint64 = 0xffffc00000000000
)

// Cut returns the length of the chunk that starts at data[0].
//
// data must hold every remaining byte of the input, or at least MaxSize of
// them: Cut never looks past data[MaxSize-1]. Cut returns 0 only for empty data.
func Cut(data []byte) int {
	n := len(data)
	if n <= MinSize {
		return n
	}
	if n > MaxSize {
		n = MaxSize
	}
	normal := AvgSize
	if n < normal {
		normal = n
	}

	var h uint64
	i := MinSize
	for ; i < normal; i++ {
		h = h<<1 + gear[data[i]]
		if h&MaskS == 0 {
			return i + 1
		}
	}
	for ; i < n; i++ {
		h = h<<1 + gear[data[i]]
		if h&MaskL == 0 {
			return i + 1
		}
	}
	return n
}

// Split returns the lengths of the chunks of a whole input held in memory.
// An empty input has no chunks.
func Split(data []byte) []int {
	var sizes []int
	for len(data) > 0 {
		n := Cut(data)
		sizes = append(sizes, n)
		data = data[n:]
	}
	return sizes
}

// A Chunk is one piece of a stream.
type Chunk struct {
	// Offset is where the chunk starts in the stream.
	Offset int64
	// Data is the chunk's bytes. It is only valid until the next call to Next.
	Data []byte
}

// A Chunker cuts a stream into chunks with bounded memory: one MaxSize buffer.
type Chunker struct {
	r        io.Reader
	buf      []byte
	pos, end int
	off      int64
	eof      bool
	err      error
}

// New returns a Chunker that reads from r.
func New(r io.Reader) *Chunker {
	return &Chunker{r: r, buf: make([]byte, MaxSize)}
}

// Next returns the next chunk, or io.EOF after the last one. An empty stream
// has no chunks. A read error from the underlying reader is returned as is.
func (c *Chunker) Next() (Chunk, error) {
	if c.err != nil {
		return Chunk{}, c.err
	}
	if !c.eof && c.end-c.pos < MaxSize {
		c.fill()
		if c.err != nil {
			return Chunk{}, c.err
		}
	}
	if c.pos == c.end {
		return Chunk{}, io.EOF
	}
	n := Cut(c.buf[c.pos:c.end])
	ch := Chunk{Offset: c.off, Data: c.buf[c.pos : c.pos+n]}
	c.pos += n
	c.off += int64(n)
	return ch, nil
}

// fill moves the unread bytes to the front of the buffer and reads until the
// buffer is full or the stream ends.
func (c *Chunker) fill() {
	c.end = copy(c.buf, c.buf[c.pos:c.end])
	c.pos = 0
	n, err := io.ReadFull(c.r, c.buf[c.end:])
	c.end += n
	switch {
	case err == nil:
	case errors.Is(err, io.EOF), errors.Is(err, io.ErrUnexpectedEOF):
		c.eof = true
	default:
		c.err = err
	}
}
