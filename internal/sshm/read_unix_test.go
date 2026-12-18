//go:build unix

package sshm

import (
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestIncludeNotARegularFile(t *testing.T) {
	p := tempHome(t)
	big := filepath.Join(p.Home, "big")
	write(t, big, strings.Repeat("# padding\n", maxFileSize/10+1))
	fifo := filepath.Join(p.Home, "fifo")
	if err := syscall.Mkfifo(fifo, 0o600); err != nil {
		t.Skip(err)
	}
	for _, target := range []string{"/dev/zero", fifo, big, p.Home} {
		write(t, p.UserConfig(), "Include "+target+"\n")
		done := make(chan error, 1)
		go func() { _, err := Load(p); done <- err }()
		select {
		case err := <-done:
			if target == p.Home {
				if err != nil {
					t.Errorf("a folder is skipped, not an error: %v", err)
				}
			} else if err == nil {
				t.Errorf("Include %s was read", target)
			}
		case <-time.After(5 * time.Second):
			t.Fatalf("Include %s blocked", target)
		}
	}
}
