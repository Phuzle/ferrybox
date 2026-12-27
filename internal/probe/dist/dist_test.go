package dist

import (
	"bytes"
	"compress/gzip"
	"debug/elf"
	"io"
	"os"
	"testing"
)

// The release builds the programs first and sets FERRYBOX_EXPECT_PROBE, so
// this checks the Go build really embeds them.
func TestBinary(t *testing.T) {
	if _, _, ok := Binary("386"); ok {
		t.Error("there is one for 386")
	}
	if _, _, ok := Binary("../README.md"); ok {
		t.Error("another file")
	}
	if os.Getenv("FERRYBOX_EXPECT_PROBE") == "" {
		t.Skip("set FERRYBOX_EXPECT_PROBE=1 after scripts/build-probe.sh to check the embed")
	}
	if Version() == "" {
		t.Error("no version")
	}
	for arch, machine := range map[string]elf.Machine{"amd64": elf.EM_X86_64, "arm64": elf.EM_AARCH64} {
		data, sum, ok := Binary(arch)
		if !ok || len(sum) != 64 {
			t.Fatalf("the probe for %s is not embedded: run scripts/build-probe.sh", arch)
		}
		z, err := gzip.NewReader(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		b, err := io.ReadAll(z)
		if err != nil {
			t.Fatal(err)
		}
		f, err := elf.NewFile(bytes.NewReader(b))
		if err != nil {
			t.Fatal(err)
		}
		if f.Machine != machine || f.Section(".interp") != nil {
			t.Errorf("%s: %s, or not static", arch, f.Machine)
		}
		if !bytes.Contains(b, []byte(Version())) {
			t.Errorf("%s is not version %s", arch, Version())
		}
		// Every byte of it goes over ssh to each server.
		if len(data) > 5<<20 || len(b) > 12<<20 {
			t.Errorf("%s: %d bytes, %d gzipped", arch, len(b), len(data))
		}
	}
}
