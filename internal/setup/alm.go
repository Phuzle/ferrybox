package setup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// Alm links the dashboard to a local HTTPS name through alm proxy
// (https://github.com/shivamdevs/alm). Callers ask the user before using it.
// Every argument is passed on its own, never through a shell.
type Alm struct {
	// Path is the alm executable.
	Path string
	Run  Runner
}

// AlmLink is one link of alm proxy ls --json.
type AlmLink struct {
	Host   string `json:"host"`
	Source string `json:"source"` // serve, docker or port
	Target string `json:"target"`
	HTTP   bool   `json:"http"`
	// HostHeader "target" hides the public name from the server.
	HostHeader string `json:"hostHeader"`
	URL        string `json:"url"`
}

// ErrLinkTaken means alm already links the name to something else.
var ErrLinkTaken = errors.New("the name is already linked to something else")

// almListTimeout is how long alm has to list or remove links. Adding one has
// no limit: alm may be waiting for the user's password.
const almListTimeout = 20 * time.Second

// serves reports whether l is the link Link makes: HTTPS to port, with the
// name kept as the Host.
func (l AlmLink) serves(port int) bool {
	return l.Source == "port" && strings.TrimPrefix(l.Target, ":") == strconv.Itoa(port) && !l.HTTP && l.HostHeader != "target"
}

// LinkStep, UnlinkStep and listStep are the commands Alm runs.
func (a Alm) LinkStep(port int, host string) Step {
	return Step{Name: a.Path, Args: []string{"proxy", "--source=port", ":" + strconv.Itoa(port), host}}
}

func (a Alm) UnlinkStep(host string) Step {
	return Step{Name: a.Path, Args: []string{"proxy", "rm", host}}
}

func (a Alm) listStep() Step { return Step{Name: a.Path, Args: []string{"proxy", "ls", "--json"}} }

func (a Alm) run(ctx context.Context, s Step) ([]byte, error) {
	return a.Run.Run(ctx, s.Name, s.Args...)
}

// Find is alm's link for host, nil when there is none. An answer it cannot
// read is an error, never "no link".
func (a Alm) Find(ctx context.Context, host string) (*AlmLink, error) {
	ctx, cancel := context.WithTimeout(ctx, almListTimeout)
	defer cancel()
	out, err := a.run(ctx, a.listStep())
	if err != nil {
		return nil, fmt.Errorf("reading alm's links: %w", err)
	}
	var links []AlmLink
	if err := json.Unmarshal(out, &links); err != nil {
		return nil, fmt.Errorf("reading alm's links (%s): %w; a newer alm may be needed", a.listStep(), err)
	}
	for _, l := range links {
		if strings.EqualFold(l.Host, host) {
			return &l, nil
		}
	}
	return nil, nil
}

// Link links https://host to port on this machine and returns the URL. alm
// replaces an existing link of the same name without a word, so Link looks
// first: the same link is kept (made is false), any other is ErrLinkTaken. A
// link alm made but could not finish (the user cancelled the password
// dialog) is removed again.
func (a Alm) Link(ctx context.Context, port int, host string) (u string, made bool, err error) {
	l, err := a.Find(ctx, host)
	if err != nil {
		return "", false, err
	}
	if l != nil && !l.serves(port) {
		return "", false, fmt.Errorf("%w: alm proxy points %s at %s %s", ErrLinkTaken, host, l.Source, l.Target)
	}
	if l == nil {
		undo := func(err error) error {
			if _, uerr := a.Unlink(ctx, port, host); uerr != nil {
				return fmt.Errorf("%w (and removing the link again failed: %v)", err, uerr)
			}
			return err
		}
		if _, err := a.run(ctx, a.LinkStep(port, host)); err != nil {
			return "", false, undo(fmt.Errorf("linking %s: %w", host, err))
		}
		made = true
		if l, err = a.Find(ctx, host); err != nil {
			return "", false, undo(err)
		}
		if l == nil || !l.serves(port) {
			return "", false, fmt.Errorf("alm proxy did not link %s to port %d", host, port)
		}
	}
	// alm adds the port when it does not serve HTTPS on 443.
	if p, err := url.Parse(l.URL); err != nil || p.Scheme != "https" || p.Hostname() != host {
		return "", made, fmt.Errorf("alm gave an unexpected address for %s: %q", host, l.URL)
	}
	return strings.TrimSuffix(l.URL, "/"), made, nil
}

// Unlink removes the link Link made. It returns false when there is none,
// and ErrLinkTaken, leaving it alone, when host is linked to anything else.
func (a Alm) Unlink(ctx context.Context, port int, host string) (bool, error) {
	l, err := a.Find(ctx, host)
	if err != nil || l == nil {
		return false, err
	}
	if !l.serves(port) {
		return false, fmt.Errorf("%w: alm proxy points %s at %s %s", ErrLinkTaken, host, l.Source, l.Target)
	}
	ctx, cancel := context.WithTimeout(ctx, almListTimeout)
	defer cancel()
	if _, err := a.run(ctx, a.UnlinkStep(host)); err != nil {
		return false, fmt.Errorf("unlinking %s: %w", host, err)
	}
	return true, nil
}
