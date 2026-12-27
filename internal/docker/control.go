package docker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/history"
)

const (
	// dockerGrace is how long Docker waits for a container to stop by itself
	// when the container does not say.
	dockerGrace = 10 * time.Second
	// longestGrace bounds a container that asks for a very long time, or for
	// ever.
	longestGrace = 10 * time.Minute
	// askFor is how long a question to Docker may take.
	askFor = 30 * time.Second
)

// Control is what can be done to containers: start, stop, restart, remove,
// limits, logs, and running a new one. It keeps nothing: every answer is read
// from Docker again.
type Control struct {
	// Engine is the half that watches Docker. Client is nil when Docker
	// cannot be used, and Status then says why. Refresh tells it that
	// something changed; it must not wait for Docker.
	Engine interface {
		Client() (*Client, Status)
		Refresh()
	}
	// Reconnect repairs the connection to Docker (Service.Reconnect).
	Reconnect func(context.Context) (Reconnected, error)
	// Unlocked says whether a request from the dashboard comes from a page
	// that the password unlocked (webterm.Service.Unlocked). nil: none does.
	Unlocked func(*http.Request) bool
	// Hide takes what looks secret out of one line of text. nil hides
	// nothing.
	Hide func(string) string
	// History gets a line for each action.
	History history.Recorder
	// Host is the server that Docker runs on, "" for this computer.
	Host string
	// Home is the user's home folder (default: the user's).
	Home string
	// Now is the clock of the confirm tokens and of runs.
	Now func() time.Time

	log     *slog.Logger
	ws      daemon.Workspace
	closing <-chan struct{}
	ctx     context.Context // ends when the daemon stops
	stop    context.CancelFunc
	wg      sync.WaitGroup // one for each run that goes on
	tokens  confirm.Tokens
	turns   turns

	mu      sync.Mutex
	stopped bool
	runs    []*runJob // oldest first
	streams int
	exposes map[string][]Port // the ports of an image, by its ID
}

var (
	_ daemon.Service  = (*Control)(nil)
	_ daemon.Router   = (*Control)(nil)
	_ activity.Source = (*Control)(nil)
)

// Name implements daemon.Service.
func (c *Control) Name() string { return "docker-control" }

// Start implements daemon.Service.
func (c *Control) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	if c.Now == nil {
		c.Now = time.Now
	}
	if c.Home == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("docker: %w", err)
		}
		c.Home = home
	}
	c.ws, c.log = h.Workspace(), h.Logger().With("service", c.Name())
	c.closing = make(<-chan struct{})
	if d, ok := h.(interface{ Closing() <-chan struct{} }); ok {
		c.closing = d.Closing()
	}
	c.ctx, c.stop = context.WithCancel(context.WithoutCancel(ctx))
	c.exposes = map[string][]Port{}
	return func(ctx context.Context) error {
		c.mu.Lock()
		c.stopped = true
		c.mu.Unlock()
		// A download is cut off; a container that is being made gets the
		// time to be made.
		c.stop()
		done := make(chan struct{})
		go func() { c.wg.Wait(); close(done) }()
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return fmt.Errorf("docker: %w", ctx.Err())
		}
	}, nil
}

// Refusal is the body of an error. Code says what the dashboard does about
// it.
type Refusal struct {
	Error string `json:"error"`
	Code  string `json:"code"`
	// Health is Docker's, with code "unavailable".
	Health Health `json:"health,omitempty"`
	// MemoryUsed is what the container uses now, with code "below_use".
	MemoryUsed int64 `json:"memory_used,omitempty"`
	// Port is the one that is taken and FreePort one that is not, with code
	// "port_taken".
	Port     int `json:"port,omitempty"`
	FreePort int `json:"free_port,omitempty"`
}

// ctlError is an answer that is not what was asked for.
type ctlError struct {
	status int
	Refusal
}

func (e *ctlError) Error() string { return e.Refusal.Error }

func ctlRefuse(status int, code, format string, a ...any) *ctlError {
	return &ctlError{status, Refusal{Error: fmt.Sprintf(format, a...), Code: code}}
}

func ctlBad(format string, a ...any) *ctlError {
	return ctlRefuse(http.StatusBadRequest, "bad_request", format, a...)
}

// client is Docker's, or why there is none.
func (c *Control) client() (*Client, error) {
	cl, st := c.Engine.Client()
	if cl != nil {
		return cl, nil
	}
	why := st.Why
	if why == "" {
		why = "Docker cannot be used now."
	}
	e := ctlRefuse(http.StatusServiceUnavailable, "unavailable", "%s", why)
	e.Health = st.Health
	return nil, e
}

// explain makes an answer of err, whatever it is. What Docker says can quote
// a command or a variable, so it is cleaned like a log line.
func (c *Control) explain(err error) *ctlError {
	var mine *ctlError
	var said *APIError
	switch {
	case errors.As(err, &mine):
		return mine
	case errors.Is(err, confirm.ErrStale):
		return ctlRefuse(http.StatusConflict, "confirm_stale", "%v", err)
	case errors.As(err, &said):
		status, code := http.StatusBadGateway, "docker"
		switch said.Status {
		case http.StatusNotFound:
			status, code = http.StatusNotFound, "not_found"
		case http.StatusConflict:
			status, code = http.StatusConflict, "conflict"
		case http.StatusBadRequest:
			status, code = http.StatusBadRequest, "bad_request"
		}
		return ctlRefuse(status, code, "Docker says: %s", c.words(said.Error()))
	case errors.Is(err, context.DeadlineExceeded):
		return ctlRefuse(http.StatusGatewayTimeout, "timeout", "Docker did not answer in time. It may still do what was asked.")
	case errors.Is(err, context.Canceled):
		return ctlRefuse(http.StatusServiceUnavailable, "stopping", "This was cut off before Docker answered.")
	}
	return ctlRefuse(http.StatusServiceUnavailable, "unavailable", "Docker stopped answering: %s", c.words(err.Error()))
}

// words is text from Docker as one safe line that is not too long.
func (c *Control) words(text string) string {
	text = c.hide(cleanText(strings.Join(strings.Fields(text), " ")))
	text, cut := cutText(text, 500)
	if cut {
		text += "…"
	}
	return text
}

func (c *Control) hide(line string) string {
	if c.Hide == nil {
		return line
	}
	return c.Hide(line)
}

// ctlBox is what Control reads of a container.
type ctlBox struct {
	ID           string `json:"Id"`
	Name         string
	Created      string
	RestartCount int
	State        struct {
		Status                string
		ExitCode              int
		Error                 string
		StartedAt, FinishedAt string
		Health                *struct{ Status string }
	}
	Config struct {
		Image       string
		Tty         bool
		StopTimeout *int
	}
	HostConfig struct {
		Memory, MemorySwap            int64
		NanoCpus, CpuPeriod, CpuQuota int64
		RestartPolicy                 struct{ Name string }
	}
}

// dockerTime reads Docker's times: it says year 1 for never.
func dockerTime(s string) time.Time {
	t, err := time.Parse(time.RFC3339Nano, s)
	if err != nil || t.Year() < 2 {
		return time.Time{}
	}
	return t.UTC()
}

func (b *ctlBox) name() string { return strings.TrimPrefix(b.Name, "/") }

// started says whether it ever ran.
func (b *ctlBox) started() bool { return !dockerTime(b.State.StartedAt).IsZero() }

// state is one of the State words.
func (b *ctlBox) state() string {
	switch b.State.Status {
	case "running":
		if b.State.Health != nil && b.State.Health.Status == "unhealthy" {
			return StateUnhealthy
		}
		return StateRunning
	case "restarting":
		return StateRestarting
	case "paused":
		return StatePaused
	}
	return StateStopped // created, exited, dead, removing
}

func (b *ctlBox) cpus() float64 {
	h := b.HostConfig
	switch {
	case h.NanoCpus > 0:
		return float64(h.NanoCpus) / 1e9
	case h.CpuQuota > 0:
		return float64(h.CpuQuota) / float64(b.period())
	}
	return 0
}

// period is what CpuQuota is a part of.
func (b *ctlBox) period() int64 {
	if b.HostConfig.CpuPeriod > 0 {
		return b.HostConfig.CpuPeriod
	}
	return 100_000 // the kernel's
}

// Acted is a container after something was done to it, read again from
// Docker. The names are Container's, and nothing is left out, so that a page
// can lay it over the one it has.
type Acted struct {
	ID       string    `json:"id"`
	Name     string    `json:"name"`
	Image    string    `json:"image"`
	State    string    `json:"state"`
	Since    time.Time `json:"since"`
	Exit     *int      `json:"exit"` // of a stopped one that ran
	Restarts int       `json:"restarts"`
	Restart  string    `json:"restart"`
	MemLimit int64     `json:"mem_limit"` // 0: none
	CPULimit float64   `json:"cpu_limit"`
}

func (b *ctlBox) acted() Acted {
	a := Acted{ID: b.ID, Name: b.name(), Image: b.Config.Image, State: b.state(), Since: dockerTime(b.State.StartedAt),
		Restarts: b.RestartCount, Restart: b.HostConfig.RestartPolicy.Name, MemLimit: b.HostConfig.Memory, CPULimit: b.cpus()}
	if a.Restart == "" {
		a.Restart = "no"
	}
	if a.State == StateStopped {
		if b.started() {
			a.Since, a.Exit = dockerTime(b.State.FinishedAt), &b.State.ExitCode
		} else {
			a.Since = dockerTime(b.Created)
		}
	}
	return a
}

// nameOrID matches what Docker takes as a container's name, and its IDs.
var nameOrID = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,254}$`)

// find is the container that ref names: its name, its ID, or the first 12
// digits of it or more. Docker itself would also take one digit.
func (c *Control) find(ctx context.Context, cl *Client, ref string) (*ctlBox, error) {
	if !nameOrID.MatchString(ref) {
		return nil, ctlBad("That is not a container's name or ID.")
	}
	b, err := ctlInspect(ctx, cl, ref)
	if err == nil && b.name() != ref && b.ID != ref && (len(ref) < 12 || !strings.HasPrefix(b.ID, ref)) {
		err = &APIError{Status: http.StatusNotFound}
	}
	if IsNotFound(err) {
		return nil, ctlRefuse(http.StatusNotFound, "not_found", "There is no container %s.", ref)
	}
	return b, err
}

func ctlInspect(ctx context.Context, cl *Client, id string) (*ctlBox, error) {
	var b ctlBox
	if err := cl.Get(ctx, "/containers/"+url.PathEscape(id)+"/json", nil, &b); err != nil {
		return nil, err
	}
	return &b, nil
}

// asker says who asked, for the timeline.
func asker(r *http.Request) string {
	if api.ViaHTTP(r.Context()) {
		return "from the dashboard"
	}
	return "from the command line"
}

// record writes what was done to the timeline and to ferrybox's log.
func (c *Control) record(object, text, by, detail string, err error) {
	if c.Host != "" {
		text = strings.TrimSuffix(text, ",") + " on " + c.Host
	}
	e := history.Event{Kind: history.Docker, Object: object, Result: history.OK, Text: text + " " + by, Detail: detail}
	if object != "" {
		e.Link = atLink(containerLink(object), c.Host)
	}
	level, args := slog.LevelInfo, []any{"container", object}
	if err != nil {
		// Docker's words stay in the log: the timeline has names only.
		e.Result, level, args = history.Failed, slog.LevelWarn, append(args, "err", c.explain(err).Refusal.Error)
	}
	c.log.Log(context.Background(), level, "docker: "+strings.ToLower(e.Text[:1])+e.Text[1:], args...)
	if c.History != nil {
		c.History.Record(e)
	}
}

func containerLink(name string) string { return "/docker/containers/" + url.PathEscape(name) }

// ctlVerb is start, stop or restart, in the words of the timeline.
type ctlVerb struct {
	path, done, failed string
	// already says that a container in this state needs nothing.
	already func(state string) bool
}

var (
	verbStart   = ctlVerb{"start", "Started", "Could not start", func(s string) bool { return s == StateRunning || s == StateUnhealthy }}
	verbStop    = ctlVerb{"stop", "Stopped", "Could not stop", func(s string) bool { return s == StateStopped }}
	verbRestart = ctlVerb{"restart", "Restarted", "Could not restart", func(string) bool { return false }}
)

// act does v to the container ref. It goes on when whoever asked goes away:
// Docker does too, and the timeline must have it.
func (c *Control) act(ctx context.Context, ref string, v ctlVerb, by string) (Acted, error) {
	leave, err := c.turns.join("a container is being started or stopped")
	if err != nil {
		return Acted{}, err
	}
	defer leave()
	cl, err := c.client()
	if err != nil {
		return Acted{}, err
	}
	base := context.WithoutCancel(ctx)
	ctx, cancel := context.WithTimeout(base, askFor)
	defer cancel()
	b, err := c.find(ctx, cl, ref)
	if err != nil {
		return Acted{}, err
	}
	nothing := v.already(b.state())
	slow, cancel := context.WithTimeout(base, stopGrace(b)+askFor)
	defer cancel()
	// By ID: the name can be another container's by now. Without a time to
	// wait, Docker takes the container's own, or 10 s.
	err = cl.Do(slow, http.MethodPost, "/containers/"+b.ID+"/"+v.path, nil, nil, nil)
	c.Engine.Refresh()
	if err != nil {
		c.record(b.name(), v.failed, by, "", err)
		return Acted{}, err
	}
	if !nothing {
		c.record(b.name(), v.done, by, "", nil)
	}
	return c.after(base, cl, b.ID)
}

// after reads a container again.
func (c *Control) after(ctx context.Context, cl *Client, id string) (Acted, error) {
	ctx, cancel := context.WithTimeout(ctx, askFor)
	defer cancel()
	b, err := ctlInspect(ctx, cl, id)
	if IsNotFound(err) {
		// Made to go when it stops (docker run --rm).
		return Acted{}, ctlRefuse(http.StatusGone, "gone", "It is done, and the container is gone: it was made to be removed when it stops.")
	}
	if err != nil {
		return Acted{}, err
	}
	return b.acted(), nil
}

// stopGrace is how long Docker may take to stop b.
func stopGrace(b *ctlBox) time.Duration {
	t := b.Config.StopTimeout
	switch {
	case t == nil:
		return dockerGrace
	case *t < 0 || *t > int(longestGrace/time.Second):
		return longestGrace
	}
	return time.Duration(*t) * time.Second
}

// ConfirmRemove is the 409 body of a removal from the dashboard that was not
// confirmed yet.
type ConfirmRemove struct {
	Error     string    `json:"error"`
	Code      string    `json:"code"` // confirm_needed
	Confirm   string    `json:"confirm"`
	Expires   time.Time `json:"expires"`
	Container Acted     `json:"container"`
}

// remove deletes a stopped container; its volumes stay. ask, when set, is the
// dashboard's: it needs a token for this container as it is now.
func (c *Control) remove(ctx context.Context, ref string, ask bool, token, by string) (*ConfirmRemove, error) {
	leave, err := c.turns.join("a container is being removed")
	if err != nil {
		return nil, err
	}
	defer leave()
	cl, err := c.client()
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*askFor)
	defer cancel()
	b, err := c.find(ctx, cl, ref)
	if err != nil {
		return nil, err
	}
	if s := b.state(); s != StateStopped {
		return nil, ctlRefuse(http.StatusConflict, "not_stopped", "%s is %s. Stop it before you remove it.", b.name(), s)
	}
	if ask {
		target := fmt.Sprintf("container %q %q %q", b.ID, b.Name, b.State.FinishedAt)
		ok, err := c.tokens.Take(c.Now(), token, target)
		if err != nil {
			return nil, err
		}
		if !ok {
			token, expires := c.tokens.Issue(c.Now(), target)
			return &ConfirmRemove{
				Error: fmt.Sprintf("This removes the container %s, its log and what it wrote inside itself. Its volumes stay. Send the request again with ?confirm=<token>.", b.name()+onHost(c.Host)),
				Code:  "confirm_needed", Confirm: token, Expires: expires, Container: b.acted(),
			}, nil
		}
	}
	// No force: if it was started just now, Docker says no.
	err = cl.Do(ctx, http.MethodDelete, "/containers/"+b.ID, url.Values{"v": {"0"}, "force": {"0"}}, nil, nil)
	if err == nil {
		if _, gone := ctlInspect(ctx, cl, b.ID); gone == nil {
			err = ctlRefuse(http.StatusBadGateway, "docker", "Docker said yes, but the container is still there.")
		} else if !IsNotFound(gone) {
			err = gone
		}
	}
	c.Engine.Refresh()
	if err != nil {
		c.record(b.name(), "Could not remove", by, "", err)
		return nil, err
	}
	c.record(b.name(), "Removed", by, "", nil)
	return nil, nil
}
