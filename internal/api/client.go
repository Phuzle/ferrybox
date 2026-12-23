package api

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"syscall"
)

// ErrNotRunning means nothing is listening on the socket.
var ErrNotRunning = errors.New("ferrybox is not running")

// Client talks to the daemon over its unix socket. The CLI uses it.
type Client struct {
	socket string
	hc     *http.Client
}

// NewSocketClient returns a client for the daemon listening on socketPath.
func NewSocketClient(socketPath string) *Client {
	tr := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			var d net.Dialer
			return d.DialContext(ctx, "unix", socketPath)
		},
	}
	return &Client{socket: socketPath, hc: &http.Client{Transport: tr}}
}

// Status calls GET /v1/status.
func (c *Client) Status(ctx context.Context) (Status, error) {
	var st Status
	err := c.get(ctx, "/v1/status", &st)
	return st, err
}

// Get calls GET path and decodes the JSON answer into out.
func (c *Client) Get(ctx context.Context, path string, out any) error { return c.get(ctx, path, out) }

// Post calls POST path (no body) and decodes the JSON answer into out.
func (c *Client) Post(ctx context.Context, path string, out any) error {
	return c.Do(ctx, http.MethodPost, path, nil, out)
}

func (c *Client) get(ctx context.Context, path string, out any) error {
	return c.Do(ctx, http.MethodGet, path, nil, out)
}

// StatusError is an error answer from the daemon.
type StatusError struct {
	Code    int    // the HTTP status
	Message string // the answer's "error", or the status text
	Body    []byte // the whole answer, e.g. a 409 with a confirm token
}

func (e *StatusError) Error() string { return "daemon: " + e.Message }

// Do calls method path, sending in as JSON unless it is nil, and decodes
// the JSON answer into out unless out is nil. Any 2xx is success; other
// answers are a *StatusError.
func (c *Client) Do(ctx context.Context, method, path string, in, out any) error {
	var reqBody io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		reqBody = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://ferrybox"+path, reqBody)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.hc.Do(req)
	if err != nil {
		if errors.Is(err, syscall.ENOENT) || errors.Is(err, syscall.ECONNREFUSED) {
			return fmt.Errorf("%w (no daemon on %s)", ErrNotRunning, c.socket)
		}
		return err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		var e Error
		if json.Unmarshal(body, &e) == nil && e.Error != "" {
			return &StatusError{resp.StatusCode, e.Error, body}
		}
		return &StatusError{resp.StatusCode, resp.Status, body}
	}
	if out == nil {
		return nil
	}
	return json.Unmarshal(body, out)
}
