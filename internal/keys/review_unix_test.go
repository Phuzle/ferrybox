//go:build unix

package keys

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestImportRefusesFIFO(t *testing.T) {
	m, _ := newTestManager(t, NewMemRepo())
	fifo := filepath.Join(t.TempDir(), "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Fatal(err)
	}
	// Opening a FIFO for reading waits for a writer; give it one so the
	// test cannot hang, then expect a refusal.
	go func() {
		if f, err := os.OpenFile(fifo, os.O_WRONLY, 0); err == nil {
			f.Close()
		}
	}()
	if _, err := m.Import(context.Background(), ImportRequest{Path: fifo}); err == nil {
		t.Error("imported a FIFO")
	}
}
