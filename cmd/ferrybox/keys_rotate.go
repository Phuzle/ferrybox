package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/rotate"
)

// rotatePoll is how often the CLI asks the daemon how a rotation goes.
var rotatePoll = 500 * time.Millisecond

func keysRotate(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("keys rotate", stderr)
	var req rotate.Request
	fs.StringVar(&req.New, "to", "", "rotate to this `key` of ferrybox (default: make a new one)")
	typ := fs.String("type", "", "`type` of the new key: ed25519 (default), rsa or ecdsa")
	fs.Func("on", "also look on this `host` (repeat)", func(v string) error { req.On = append(req.On, v); return nil })
	fs.BoolVar(&req.Scan, "scan", false, "look for the old key on every host in your ssh config")
	dry := fs.Bool("dry-run", false, "show the servers and what would happen, then stop")
	yes := fs.Bool("y", false, "do not ask for confirmation")
	status := fs.Bool("status", false, "show the key's rotation")
	resume := fs.Bool("resume", false, "go on with every server that is not finished")
	cancel := fs.Bool("cancel", false, "end the rotation; finished servers stay finished, the others keep both keys")
	skip := fs.String("skip", "", "stop counting `host`: it is gone, or you changed the key there yourself")
	undo := fs.String("undo", "", "put `host` back on the old key, while its old line is still there")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" keys rotate [-to key | -type type] [-on host]... [-scan] [-dry-run] [-y] key")
		fmt.Fprintln(stderr, "       "+prog+" keys rotate -status | -resume | -cancel | -skip host | -undo host  key")
		fmt.Fprintln(stderr, "Replaces a key on every server that uses it. On each one ferrybox adds the new key, proves a")
		fmt.Fprintln(stderr, "login with only the new key, points its own hosts at it, and only then removes the old key.")
		fmt.Fprintln(stderr, "If anything goes wrong while the old key is removed, the server puts it back by itself.")
		fmt.Fprintln(stderr, "The daemon does the work ("+prog+" serve). The old key is never deleted from ferrybox.")
		fs.PrintDefaults()
	}
	pos, code, ok := parseMixed(fs, args)
	if !ok {
		return code
	}
	modes := 0
	for _, on := range []bool{*status, *resume, *cancel, *skip != "", *undo != ""} {
		if on {
			modes++
		}
	}
	starting := req.New != "" || *typ != "" || len(req.On) > 0 || req.Scan || *dry
	if len(pos) != 1 || modes > 1 || modes == 1 && starting || req.New != "" && *typ != "" {
		fs.Usage()
		return exitUsage
	}
	req.Type = keys.Type(*typ)
	ws, err := daemon.ResolveWorkspace(keysWorkspace)
	if err != nil {
		return keysFail(stderr, "rotate", err)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()
	c := &rotateClient{c: api.NewSocketClient(ws.SocketPath()), out: stdout, err: stderr, yes: *yes}
	switch {
	case *status:
		err = c.status(ctx, pos[0])
	case *resume:
		err = c.act(ctx, pos[0], "resume", "")
	case *cancel:
		err = c.act(ctx, pos[0], "cancel", "")
	case *skip != "":
		err = c.act(ctx, pos[0], "skip", *skip)
	case *undo != "":
		err = c.act(ctx, pos[0], "undo", *undo)
	default:
		err = c.start(ctx, pos[0], req, *dry)
	}
	var ee exitErr
	switch {
	case err == nil:
		return exitOK
	case errors.As(err, &ee):
		if ee.msg != "" {
			fmt.Fprintln(stderr, ee.msg)
		}
		return ee.code
	case errors.Is(err, api.ErrNotRunning):
		return keysFail(stderr, "rotate", fmt.Errorf("%w; a rotation needs the daemon (%s serve)", err, prog))
	}
	return keysFail(stderr, "rotate", err)
}

type rotateClient struct {
	c        *api.Client
	out, err io.Writer
	yes      bool
}

func (c *rotateClient) start(ctx context.Context, ref string, req rotate.Request, dry bool) error {
	var p rotate.Preview
	if err := c.c.Do(ctx, http.MethodPost, "/v1/keys/"+url.PathEscape(ref)+"/rotation/preview", req, &p); err != nil {
		return err
	}
	fmt.Fprintf(c.err, "Looking at the servers that use %q...\n", p.Old.Name)
	get := func() error { return c.c.Get(ctx, "/v1/key-rotation-previews/"+url.PathEscape(p.ID), &p) }
	for p.State == "running" {
		if err := pause(ctx, rotatePoll); err != nil {
			return err
		}
		if err := get(); err != nil {
			return err
		}
	}
	if p.State != "done" {
		return errors.New(p.Error)
	}
	to := fmt.Sprintf("a new %s key", p.NewType)
	if p.New != nil {
		to = fmt.Sprintf("%q", p.New.Name)
	}
	if len(p.Servers) == 0 {
		c.warnings(p.Warnings)
		return fmt.Errorf("ferrybox knows no server that uses %q; name some with -on, or look on all hosts with -scan", p.Old.Name)
	}
	fmt.Fprintf(c.out, "Rotate %q to %s on %d servers:\n\n", p.Old.Name, to, len(p.Servers))
	tw := tabwriter.NewWriter(c.out, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "SERVER\tADDRESS\t\tNOTE")
	for _, s := range p.Servers {
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", serverName(s.Server), shortAddress(s.Address), s.Group, s.Detail)
	}
	tw.Flush()
	c.warnings(p.Warnings)
	fmt.Fprintln(c.out, "\nferrybox cannot know about other computers or people that use the old key, or tools with their own key path.")
	if dry {
		fmt.Fprintln(c.out, "Nothing was changed.")
		return nil
	}
	if !c.yes && !confirm(c.err, fmt.Sprintf("Rotate %q to %s?", p.Old.Name, to)) {
		return exitErr{exitError, "Nothing was changed."}
	}
	if err := get(); err != nil { // the token may have run out meanwhile
		return err
	}
	var rot rotate.Rotation
	if err := c.c.Do(ctx, http.MethodPost, "/v1/keys/"+url.PathEscape(p.Old.ID)+"/rotation",
		map[string]string{"preview": p.ID, "confirm": p.Confirm}, &rot); err != nil {
		return err
	}
	return c.follow(ctx, rot)
}

func (c *rotateClient) warnings(list []string) {
	for _, w := range list {
		fmt.Fprintln(c.err, "Note: "+w)
	}
}

func pause(ctx context.Context, d time.Duration) error {
	select {
	case <-time.After(d):
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// serverName is the server as the user calls it.
func serverName(s rotate.Server) string {
	names := []string{s.Dest}
	for _, h := range s.Hosts {
		if h.Name != s.Dest {
			names = append(names, h.Name)
		}
	}
	return strings.Join(names, ", ")
}

func shortAddress(a string) string {
	a, via, ok := strings.Cut(a, " via ")
	if ok && len(via) > 30 {
		via = "a command"
	}
	if ok {
		a += " via " + via
	}
	return a
}

// follow prints each server's changes until ferrybox stops working on it.
func (c *rotateClient) follow(ctx context.Context, rot rotate.Rotation) error {
	was := map[int]string{}
	asked := false
	for {
		for _, s := range rot.Servers {
			if s.State != was[s.ID] && s.State != rotate.Pending {
				fmt.Fprintf(c.out, "%s: %s\n", s.Dest, s.State)
			}
			was[s.ID] = s.State
		}
		if rot.Waiting && !asked {
			fmt.Fprintln(c.err, "ssh is asking something: answer it with \""+prog+" prompts\" in another terminal, or on the dashboard.")
		}
		asked = rot.Waiting
		if !rot.Running {
			break
		}
		if err := pause(ctx, rotatePoll); err != nil {
			return exitErr{exitError, "ferrybox goes on with it. See " + prog + " keys rotate -status " + rot.OldName + ", or -cancel to stop."}
		}
		if err := c.c.Get(ctx, "/v1/key-rotations/"+url.PathEscape(rot.ID), &rot); err != nil {
			if ctx.Err() != nil {
				continue
			}
			return err
		}
	}
	fmt.Fprintln(c.out)
	c.print(rot)
	if rot.State == rotate.Active {
		return exitErr{code: exitError}
	}
	return nil
}

func (c *rotateClient) print(rot rotate.Rotation) {
	left := rot.Left()
	fmt.Fprintf(c.out, "%s to %s: %s, %d of %d servers done\n", rot.OldName, rot.NewName, rot.State, len(rot.Servers)-left, len(rot.Servers))
	for _, s := range rot.Servers {
		if s.Edited {
			fmt.Fprintf(c.out, "  %s: ready to finish, your ssh config no longer names the old key\n", serverName(s))
			continue
		}
		fmt.Fprintf(c.out, "  %s: %s\n", serverName(s), s.State)
		for _, t := range []string{s.Detail, s.Warning} {
			if t != "" {
				fmt.Fprintln(c.out, "    "+strings.ReplaceAll(t, "\n", "\n    "))
			}
		}
	}
	switch rot.State {
	case rotate.Finished:
		fmt.Fprintf(c.out, "The old key is still in ferrybox. When nothing else needs it: %s keys rm %s\n", prog, rot.OldName)
	case rotate.Active:
		fmt.Fprintf(c.out, "Go on with: %s keys rotate -resume %s\n", prog, rot.OldName)
	}
}

// find is the newest rotation of a key, old or new; an active one first.
func (c *rotateClient) find(ctx context.Context, ref string) (rotate.Rotation, error) {
	var k keys.Key
	id := ref
	err := c.c.Get(ctx, "/v1/keys/"+url.PathEscape(ref), &k)
	var se *api.StatusError
	switch {
	case err == nil:
		id = k.ID
	case !errors.As(err, &se) || se.Code != http.StatusNotFound:
		return rotate.Rotation{}, err // a removed key may still have a rotation
	}
	var list struct{ Rotations []rotate.Rotation }
	if err := c.c.Get(ctx, "/v1/key-rotations", &list); err != nil {
		return rotate.Rotation{}, err
	}
	var found *rotate.Rotation
	for i, r := range list.Rotations {
		if r.Old != id && r.New != id && r.OldName != ref && r.NewName != ref {
			continue
		}
		if found == nil || found.State != rotate.Active && r.State == rotate.Active {
			found = &list.Rotations[i]
		}
	}
	if found == nil {
		return rotate.Rotation{}, fmt.Errorf("%q has no rotation", ref)
	}
	return *found, nil
}

func (c *rotateClient) status(ctx context.Context, ref string) error {
	rot, err := c.find(ctx, ref)
	if err != nil {
		return err
	}
	c.print(rot)
	if rot.Running {
		fmt.Fprintln(c.out, "ferrybox is working on it now.")
	}
	return nil
}

func (c *rotateClient) act(ctx context.Context, ref, what, server string) error {
	rot, err := c.find(ctx, ref)
	if err != nil {
		return err
	}
	path := "/v1/key-rotations/" + url.PathEscape(rot.ID) + "/" + what
	if server == "" {
		if err := c.c.Post(ctx, path, &rot); err != nil {
			return err
		}
		return c.follow(ctx, rot)
	}
	body := map[string]string{"server": server}
	var ask rotate.Confirmation
	var se *api.StatusError
	switch err := c.c.Do(ctx, http.MethodPost, path, body, nil); {
	case err == nil:
		return errors.New("the daemon did not ask to confirm")
	case !errors.As(err, &se) || json.Unmarshal(se.Body, &ask) != nil || ask.Confirm == "":
		return err
	}
	text, _, _ := strings.Cut(ask.Error, ". Send the request again")
	if !c.yes && !confirm(c.err, strings.ToUpper(text[:1])+text[1:]+". Go on?") {
		return exitErr{exitError, "Nothing was changed."}
	}
	if err := c.c.Do(ctx, http.MethodPost, path+"?confirm="+url.QueryEscape(ask.Confirm), body, &rot); err != nil {
		return err
	}
	return c.follow(ctx, rot)
}
