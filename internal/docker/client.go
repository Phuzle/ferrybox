package docker

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// apiVersion is Docker 25's (January 2024). A newer Docker still speaks it.
const apiVersion = "/v1.44"

// maxAnswer bounds an answer that is read whole.
const maxAnswer = 32 << 20

// Client asks Docker's API on a unix socket. The zero value is not usable:
// see NewClient. It is safe for concurrent use.
type Client struct {
	socket string
	http   *http.Client
}

// NewClient returns a client for the socket at path. It does not connect.
func NewClient(path string) *Client {
	d := &net.Dialer{Timeout: 5 * time.Second}
	return &Client{socket: path, http: &http.Client{
		Transport: &http.Transport{
			DialContext:         func(ctx context.Context, _, _ string) (net.Conn, error) { return d.DialContext(ctx, "unix", path) },
			MaxIdleConnsPerHost: atOnceFar,
			IdleConnTimeout:     30 * time.Second,
		},
		// Docker does not redirect.
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}
}

// Socket is the path of the socket.
func (c *Client) Socket() string { return c.socket }

// Close drops the idle connections.
func (c *Client) Close() { c.http.CloseIdleConnections() }

// APIError is Docker saying no.
type APIError struct {
	Status  int
	Message string // Docker's own words
}

func (e *APIError) Error() string {
	if e.Message == "" {
		return fmt.Sprintf("docker answered %d %s", e.Status, http.StatusText(e.Status))
	}
	return e.Message
}

// IsNotFound says whether Docker has no such container, image or volume.
func IsNotFound(err error) bool { return hasStatus(err, http.StatusNotFound) }

// IsConflict says whether what was asked is in the way of something else,
// such as a name that is taken.
func IsConflict(err error) bool { return hasStatus(err, http.StatusConflict) }

func hasStatus(err error, status int) bool {
	var e *APIError
	return errors.As(err, &e) && e.Status == status
}

// Ping asks Docker whether it is there. Give ctx a deadline: over a dead
// tunnel the connection can open and stay silent.
func (c *Client) Ping(ctx context.Context) error {
	_, err := c.ping(ctx)
	return err
}

// ping is Ping, with the newest API that this Docker speaks, such as "1.57".
func (c *Client) ping(ctx context.Context) (api string, err error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://docker/_ping", nil)
	if err != nil {
		return "", err
	}
	res, err := c.http.Do(req)
	if err != nil {
		return "", plain(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 64))
	if err != nil {
		return "", plain(err)
	}
	if res.StatusCode != http.StatusOK || strings.TrimSpace(string(b)) != "OK" {
		return "", &APIError{Status: res.StatusCode, Message: "docker did not answer the ping with OK"}
	}
	return res.Header.Get("Api-Version"), nil
}

// tooOld says whether a Docker with this newest API does not speak ours. One
// that does not say is taken as new enough.
func tooOld(api string) bool {
	number := func(s string) (major, minor int, ok bool) {
		a, b, _ := strings.Cut(strings.TrimPrefix(s, "/v"), ".")
		major, err1 := strconv.Atoi(a)
		minor, err2 := strconv.Atoi(b)
		return major, minor, err1 == nil && err2 == nil
	}
	major, minor, ok := number(api)
	wantMajor, wantMinor, _ := number(apiVersion)
	return ok && (major < wantMajor || major == wantMajor && minor < wantMinor)
}

// Get reads path (such as "/containers/json") with query q into out.
func (c *Client) Get(ctx context.Context, path string, q url.Values, out any) error {
	return c.Do(ctx, http.MethodGet, path, q, nil, out)
}

// Do sends in as JSON, when there is one, and reads the answer into out, when
// there is one.
func (c *Client) Do(ctx context.Context, method, path string, q url.Values, in, out any) error {
	res, err := c.Stream(ctx, method, path, q, in)
	if err != nil {
		return err
	}
	defer res.Close()
	if out == nil {
		_, err := io.Copy(io.Discard, io.LimitReader(res, maxAnswer))
		return plain(err)
	}
	if err := json.NewDecoder(io.LimitReader(res, maxAnswer)).Decode(out); err != nil {
		return fmt.Errorf("docker: reading the answer to %s: %w", path, plain(err))
	}
	return nil
}

// Stream sends the request and gives back the body of a good answer, for
// what goes on for a while (logs, a download, events). The caller closes it.
func (c *Client) Stream(ctx context.Context, method, path string, q url.Values, in any) (io.ReadCloser, error) {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(b)
	}
	u := "http://docker" + apiVersion + path
	if len(q) > 0 {
		u += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, u, body)
	if err != nil {
		return nil, err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	res, err := c.http.Do(req)
	if err != nil {
		return nil, plain(err)
	}
	// 304 is "it is so already": started, or stopped.
	if res.StatusCode >= 200 && res.StatusCode < 300 || res.StatusCode == http.StatusNotModified {
		return res.Body, nil
	}
	defer res.Body.Close()
	var said struct {
		Message string `json:"message"`
	}
	b, _ := io.ReadAll(io.LimitReader(res.Body, 64<<10))
	if json.Unmarshal(b, &said) != nil {
		said.Message = ""
	}
	return nil, &APIError{Status: res.StatusCode, Message: said.Message}
}

// plain takes the made-up URL out of an error: it says nothing to a reader.
func plain(err error) error {
	var u *url.Error
	if errors.As(err, &u) {
		return u.Err
	}
	return err
}
