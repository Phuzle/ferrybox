//go:build !unix

package daemon

import "net"

func listenUnix(path string) (net.Listener, error) {
	return net.Listen("unix", path)
}
