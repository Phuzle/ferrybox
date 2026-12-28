package docker

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/Phuzle/ferrybox/internal/history"
)

const (
	// repairLimit bounds a repair: a login, a stuck connection, and a few
	// seconds for each socket and port.
	repairLimit = 2 * time.Minute
	// answerWait is what Docker gets to answer over the new connection.
	answerWait = 5 * time.Second
)

var (
	errNotNeeded   = ctlRefuse(http.StatusConflict, "not_needed", "Docker answers: there is nothing to repair.")
	errNotPossible = ctlRefuse(http.StatusConflict, "not_possible", "ferrybox can only repair the connection to Colima's virtual machine, and only while Docker runs in there.")
	errRepairing   = ctlRefuse(http.StatusConflict, "busy", "The connection is being repaired already.")
)

// Reconnect repairs the connection to the virtual machine while Docker is
// Unreachable. It restarts nothing.
func (s *Service) Reconnect(ctx context.Context) (Reconnected, error) {
	if !s.repairing.TryLock() {
		return Reconnected{}, errRepairing
	}
	defer s.repairing.Unlock()
	if s.server != nil {
		return s.reconnectServer(ctx)
	}
	s.mu.Lock()
	health, p := s.status.Health, s.place
	s.mu.Unlock()
	switch {
	case health == Healthy:
		return Reconnected{}, errNotNeeded
	case health != Unreachable || p.lima == "":
		return Reconnected{}, errNotPossible
	}
	// What was seen can be some seconds old, and a repair takes the socket
	// away for a moment.
	if answers(ctx, p.socket) == nil {
		wake(s.looks)
		return Reconnected{}, errNotNeeded
	}
	ctx, cancel := context.WithTimeout(ctx, repairLimit)
	defer cancel()
	repair := s.reconnect
	if repair == nil {
		repair = func(ctx context.Context, lima string) (Reconnected, error) { return NewLima(lima).Reconnect(ctx) }
	}
	did, err := repair(ctx, p.lima)
	if err == nil {
		for end := time.Now().Add(answerWait); ; time.Sleep(200 * time.Millisecond) {
			if err = answers(ctx, p.socket); err == nil || ctx.Err() != nil || time.Now().After(end) {
				break
			}
		}
		if err != nil {
			err = errors.New("the connection is new, but Docker still does not answer: " + pingProblem(err))
		}
	}
	wake(s.looks)
	return did, err
}

// reconnectServer makes the ssh connection to the server anew. Nothing there
// notices.
func (s *Service) reconnectServer(ctx context.Context) (Reconnected, error) {
	did := Reconnected{Sockets: []string{}, Ports: []string{}, Lost: []string{}}
	if c, _ := s.Client(); c != nil {
		return did, errNotNeeded
	}
	ctx, cancel := context.WithTimeout(ctx, repairLimit)
	defer cancel()
	defer wake(s.looks)
	if err := s.server.tunnel.restart(ctx); err != nil {
		_, why := sshProblem(s.server.host, err)
		return did, errors.New(why)
	}
	did.NewConnection = true
	did.Sockets = append(did.Sockets, s.server.tunnel.local)
	if err := answers(ctx, s.server.tunnel.local); err != nil {
		return did, errors.New("the connection is new, but Docker on " + s.server.host + " still does not answer")
	}
	return did, nil
}

func answers(ctx context.Context, socket string) error {
	ctx, cancel := context.WithTimeout(ctx, pingLimit)
	defer cancel()
	c := NewClient(socket)
	defer c.Close()
	return c.Ping(ctx)
}

// repair is Reconnect with its line in the timeline.
func (c *Control) repair(ctx context.Context, by string) (Reconnected, error) {
	if c.Reconnect == nil {
		return Reconnected{}, errNotPossible
	}
	leave, err := c.turns.join("the connection to Docker is being repaired")
	if err != nil {
		return Reconnected{}, err
	}
	defer leave()
	did, err := c.Reconnect(context.WithoutCancel(ctx)) // half a repair is worse than none
	var no *ctlError
	if errors.As(err, &no) {
		return did, no
	}
	to, link := "", "/docker/colima"
	if c.Host != "" {
		to, link = "to "+c.Host+" ", "/docker"
	}
	e := history.Event{Kind: history.Docker, Object: "Docker", Result: history.OK, Text: "Repaired the connection " + to + by,
		Detail: "no container was restarted", Link: atLink(link, c.Host)}
	if err != nil {
		why := c.words(err.Error())
		c.log.Warn("docker: the connection could not be repaired", "err", why)
		e.Result, e.Text, e.Detail = history.Failed, "Could not repair the connection "+to+by, ""
		err = ctlRefuse(http.StatusBadGateway, "failed", "The connection could not be repaired: %s", why)
	} else {
		c.log.Info("docker: the connection is repaired", "new", did.NewConnection, "sockets", did.Sockets, "ports", did.Ports, "lost", did.Lost)
	}
	if c.History != nil {
		c.History.Record(e)
	}
	return did, err
}
