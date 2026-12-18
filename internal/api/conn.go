package api

import (
	"context"
	"net"
)

type connKey struct{}

// ConnContext is an http.Server ConnContext that keeps the connection in
// the request context, so a handler on the unix socket can ask who is on
// the other end (see Conn).
func ConnContext(ctx context.Context, c net.Conn) context.Context {
	return context.WithValue(ctx, connKey{}, c)
}

// Conn is the request's connection, if the server kept it (ConnContext).
func Conn(ctx context.Context) net.Conn {
	c, _ := ctx.Value(connKey{}).(net.Conn)
	return c
}
