//go:build unix

package daemon

import (
	"net"
	"syscall"
)

// listenUnix creates the socket with mode 0600 from the start (the caller
// still chmods it, in case the umask was ignored).
func listenUnix(path string) (net.Listener, error) {
	old := syscall.Umask(0o177)
	defer syscall.Umask(old)
	return net.Listen("unix", path)
}
