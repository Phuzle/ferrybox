package chunk

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"io"
	"testing"
	"testing/iotest"
)

func TestGearTable(t *testing.T) {
	var all []byte
	for i := range 256 {
		s := sha256.Sum256(append([]byte("ferrybox fastcdc gear v1"), byte(i)))
		if want := binary.BigEndian.Uint64(s[:8]); gear[i] != want {
			t.Fatalf("gear[%d] = %#016x, want %#016x", i, gear[i], want)
		}
		all = binary.BigEndian.AppendUint64(all, gear[i])
	}
	sum := sha256.Sum256(all)
	if got, want := hex.EncodeToString(sum[:]), "7a88462c416863e2efe9335b1e781b088895b76f71d84fff27302a3751bb6910"; got != want {
		t.Fatalf("gear table sha256 = %s, want %s", got, want)
	}
}

func TestMasks(t *testing.T) {
	ones := func(m uint64) (n int) {
		for ; m != 0; m &= m - 1 {
			n++
		}
		return n
	}
	if ones(MaskS) != 22 || ones(MaskL) != 18 {
		t.Fatalf("mask bits: S=%d L=%d, want 22 and 18", ones(MaskS), ones(MaskL))
	}
	// Both masks sit in the top 32 bits, so a client can test the high word only.
	if MaskS&0xffffffff != 0 || MaskL&0xffffffff != 0 {
		t.Fatal("masks must only use the high 32 bits")
	}
}

func TestCutSmallInputs(t *testing.T) {
	data := rnd("small", MaxSize+1)
	for _, n := range []int{0, 1, 1000, MinSize - 1, MinSize} {
		if got := Cut(data[:n]); got != n {
			t.Errorf("Cut(%d bytes) = %d, want the whole input", n, got)
		}
	}
	if got := Split(nil); len(got) != 0 {
		t.Errorf("Split(nil) = %v, want no chunks", got)
	}
}

func TestCutLowEntropy(t *testing.T) {
	// A run of one byte value never matches a mask, so it cuts at MaxSize.
	for _, b := range []byte{0x00, 0xff} {
		data := bytes.Repeat([]byte{b}, 10<<20)
		got := Split(data)
		want := []int{MaxSize, MaxSize, 2 << 20}
		if !equalInts(got, want) {
			t.Errorf("Split(10 MiB of %#x) = %v, want %v", b, got, want)
		}
	}
}

func TestSplitBounds(t *testing.T) {
	data := rnd("bounds", 48<<20)
	sizes := Split(data)
	total := 0
	for i, n := range sizes {
		last := i == len(sizes)-1
		if n > MaxSize || (!last && n < MinSize) {
			t.Fatalf("chunk %d has %d bytes, outside [%d, %d]", i, n, MinSize, MaxSize)
		}
		total += n
	}
	if total != len(data) {
		t.Fatalf("chunks add up to %d, want %d", total, len(data))
	}
	// The expected mean is about 1.2 MiB (docs/protocol.md, section 3.2).
	mean := total / len(sizes)
	if mean < 900<<10 || mean > 1500<<10 {
		t.Fatalf("mean chunk %d bytes over %d chunks, expected about 1.2 MiB", mean, len(sizes))
	}
}

func TestChunkerMatchesSplit(t *testing.T) {
	data := append(rnd("stream", 9<<20+12345), bytes.Repeat([]byte{0}, 5<<20)...)
	want := Split(data)
	readers := map[string]func() io.Reader{
		"whole":   func() io.Reader { return bytes.NewReader(data) },
		"onebyte": func() io.Reader { return iotest.OneByteReader(bytes.NewReader(data)) },
		"half":    func() io.Reader { return iotest.HalfReader(bytes.NewReader(data)) },
		"dataerr": func() io.Reader { return iotest.DataErrReader(bytes.NewReader(data)) },
	}
	for name, r := range readers {
		t.Run(name, func(t *testing.T) {
			c := New(r())
			var got []int
			var off int64
			for {
				ch, err := c.Next()
				if errors.Is(err, io.EOF) {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if ch.Offset != off || !bytes.Equal(ch.Data, data[off:off+int64(len(ch.Data))]) {
					t.Fatalf("chunk at %d: wrong offset or bytes", off)
				}
				off += int64(len(ch.Data))
				got = append(got, len(ch.Data))
			}
			if !equalInts(got, want) {
				t.Fatalf("streamed sizes %v, want %v", got, want)
			}
		})
	}
}

func TestChunkerEmptyAndError(t *testing.T) {
	if _, err := New(bytes.NewReader(nil)).Next(); !errors.Is(err, io.EOF) {
		t.Fatalf("empty stream: %v, want io.EOF", err)
	}
	boom := errors.New("boom")
	c := New(iotest.ErrReader(boom))
	if _, err := c.Next(); !errors.Is(err, boom) {
		t.Fatalf("got %v, want the reader's error", err)
	}
	if _, err := c.Next(); !errors.Is(err, boom) {
		t.Fatalf("error not sticky: %v", err)
	}
}

func TestShiftResistance(t *testing.T) {
	base := rnd("shift", 24<<20)
	edited := append(append(append([]byte{}, base[:10<<20]...), "an insert"...), base[10<<20:]...)
	a, b := digests(base), digests(edited)
	shared := 0
	for d := range b {
		if a[d] {
			shared++
		}
	}
	// One insert changes the chunk it lands in, and rarely the next one.
	if len(b)-shared > 2 {
		t.Fatalf("an insert changed %d of %d chunks, want at most 2", len(b)-shared, len(b))
	}
}

func BenchmarkCut(b *testing.B) {
	data := rnd("bench", 64<<20)
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		Split(data)
	}
}

func digests(data []byte) map[[32]byte]bool {
	m := map[[32]byte]bool{}
	for _, n := range Split(data) {
		m[sha256.Sum256(data[:n])] = true
		data = data[n:]
	}
	return m
}

func equalInts(a, b []int) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}
