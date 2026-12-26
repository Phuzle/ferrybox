package docker

import (
	"context"
	"errors"
	"net"
	"strconv"
	"syscall"
	"time"
)

// portUse is a port of this computer.
type portUse struct {
	port  int
	proto string
}

// publishedPorts are the ports of this computer that lead to containers, and
// to which.
func publishedPorts(ctx context.Context, cl *Client) (map[portUse]string, error) {
	var list []struct {
		Names []string
		Ports []struct {
			PublicPort int
			Type       string
		}
	}
	if err := cl.Get(ctx, "/containers/json", nil, &list); err != nil {
		return nil, err
	}
	out := map[portUse]string{}
	for _, b := range list {
		name := "another container"
		if len(b.Names) > 0 && len(b.Names[0]) > 1 {
			name = "the container " + b.Names[0][1:]
		}
		for _, p := range b.Ports {
			if p.PublicPort > 0 {
				out[portUse{p.PublicPort, p.Type}] = name
			}
		}
	}
	return out, nil
}

// portBusy says whether something on this computer listens on a port. It
// binds to this computer's own addresses only: to try all of them would make
// macOS's firewall ask the user. A program that listens on all is found by
// calling it, as macOS lets two have the port in that case. With UDP it does
// not.
func portBusy(ctx context.Context, p portUse) bool {
	for _, ip := range []string{"127.0.0.1", "::1"} {
		addr := net.JoinHostPort(ip, strconv.Itoa(p.port))
		var l interface{ Close() error }
		var err error
		if p.proto == "udp" {
			l, err = net.ListenPacket("udp", addr)
		} else {
			l, err = net.Listen("tcp", addr)
		}
		if err == nil {
			l.Close()
		} else if errors.Is(err, syscall.EADDRINUSE) {
			return true
		}
		// Any other error is about ferrybox: a low port, or no IPv6 here.
		if p.proto == "tcp" {
			d := net.Dialer{Timeout: 300 * time.Millisecond}
			if conn, err := d.DialContext(ctx, "tcp", addr); err == nil {
				conn.Close()
				return true
			}
		}
	}
	return false
}

// freePort is a free port of the computer that Docker runs on. What listens on
// a server is not known, but for containers: there Docker has the last word.
func (c *Control) freePort(ctx context.Context, want int, proto string, taken func(portUse) bool) int {
	return freePort(ctx, want, proto, func(p portUse) bool { return taken(p) || c.Host == "" && portBusy(ctx, p) })
}

// freePort is a port from about want on that taken does not know, 0 if there
// is none near.
func freePort(ctx context.Context, want int, proto string, taken func(portUse) bool) int {
	if want < 1024 {
		want += 8000 // 80 is 8080, 443 is 8443
	}
	for n := range 100 {
		p := portUse{want + n, proto}
		if p.port > 65535 {
			p.port -= 65535 - 1024
		}
		if ctx.Err() != nil {
			return 0
		}
		if !taken(p) {
			return p.port
		}
	}
	return 0
}
