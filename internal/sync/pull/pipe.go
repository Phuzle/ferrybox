package pull

import (
	"bufio"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"
)

// bannerMax is how much a server may print (a login message) before the
// line ferrybox waits for.
const bannerMax = 64 << 10

var errBanner = errors.New("the server printed too much before the backup client started")

// readLine reads one line of at most what is left of *budget.
func readLine(r *bufio.Reader, budget *int) (string, error) {
	var b []byte
	for {
		c, err := r.ReadByte()
		if err != nil {
			return "", err
		}
		if *budget--; *budget < 0 {
			return "", errBanner
		}
		if c == '\n' {
			return strings.TrimSuffix(string(b), "\r"), nil
		}
		b = append(b, c)
	}
}

// pipeConn is a process's stdin and stdout as a net.Conn.
type pipeConn struct {
	r    io.Reader // out, buffered
	out  *os.File
	in   *os.File
	once sync.Once
	done chan struct{}
}

func (c *pipeConn) Read(b []byte) (int, error)  { return c.r.Read(b) }
func (c *pipeConn) Write(b []byte) (int, error) { return c.in.Write(b) }
func (c *pipeConn) Close() error {
	c.once.Do(func() {
		c.in.Close()
		c.out.Close()
		close(c.done)
	})
	return nil
}

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pull" }

func (c *pipeConn) LocalAddr() net.Addr  { return pipeAddr{} }
func (c *pipeConn) RemoteAddr() net.Addr { return pipeAddr{} }
func (c *pipeConn) SetDeadline(t time.Time) error {
	return errors.Join(c.out.SetReadDeadline(t), c.in.SetWriteDeadline(t))
}
func (c *pipeConn) SetReadDeadline(t time.Time) error  { return c.out.SetReadDeadline(t) }
func (c *pipeConn) SetWriteDeadline(t time.Time) error { return c.in.SetWriteDeadline(t) }

// onePipe is a net.Listener that gives out one connection.
type onePipe struct {
	conn  *pipeConn
	given chan struct{}
}

func (l *onePipe) Accept() (net.Conn, error) {
	select {
	case <-l.given:
		<-l.conn.done
		return nil, net.ErrClosed
	default:
		close(l.given)
		return l.conn, nil
	}
}
func (l *onePipe) Close() error   { return nil }
func (l *onePipe) Addr() net.Addr { return pipeAddr{} }

// servePipe speaks HTTP/2 on conn until it closes. It pings a quiet client
// every ping, and gives up on one that does not answer.
func servePipe(conn *pipeConn, h http.Handler, ping time.Duration) {
	p := new(http.Protocols)
	p.SetUnencryptedHTTP2(true)
	srv := &http.Server{
		Handler:   h,
		Protocols: p,
		HTTP2: &http.HTTP2Config{
			MaxConcurrentStreams:          32,
			MaxReceiveBufferPerConnection: 16 << 20,
			MaxReceiveBufferPerStream:     4 << 20,
			SendPingTimeout:               ping,
			PingTimeout:                   2 * ping,
		},
		ReadHeaderTimeout: 30 * time.Second,
		MaxHeaderBytes:    64 << 10,
		ErrorLog:          log.New(io.Discard, "", 0),
	}
	srv.Serve(&onePipe{conn: conn, given: make(chan struct{})})
	conn.Close()
	srv.Close()
}
