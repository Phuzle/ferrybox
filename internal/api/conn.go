package api

import (
	"context"
	"net"
	"time"
)

type connKey struct{}

type acceptedConn struct {
	c  net.Conn
	at time.Time
}

// ConnContext is an http.Server ConnContext that keeps the connection, and
// when it was accepted, in the request context, so a handler on the unix
// socket can ask who is on the other end (see Conn).
func ConnContext(ctx context.Context, c net.Conn) context.Context {
	return context.WithValue(ctx, connKey{}, acceptedConn{c, time.Now()})
}

// Conn is the request's connection and when the server accepted it, if the
// server kept them (ConnContext).
func Conn(ctx context.Context) (net.Conn, time.Time) {
	a, _ := ctx.Value(connKey{}).(acceptedConn)
	return a.c, a.at
}
