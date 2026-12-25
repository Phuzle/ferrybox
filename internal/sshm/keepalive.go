package sshm

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
)

// KeepAliveOptions are what the keep-alive switch writes to a host: a
// keep-alive message every 60 seconds, and give up after 3 go unanswered.
var KeepAliveOptions = []Option{
	{Keyword: "ServerAliveInterval", Args: []string{"60"}},
	{Keyword: "ServerAliveCountMax", Args: []string{"3"}},
}

// SetKeepAlive returns a copy of f with keep-alive switched on or off for
// name, which must be in f.
func (f *File) SetKeepAlive(name string, on bool) (*File, error) {
	if _, err := f.hostBlock(name); err != nil {
		return nil, err
	}
	if on {
		return f.SetHost(name, KeepAliveOptions, nil)
	}
	return f.SetHost(name, nil, []string{"ServerAliveInterval", "ServerAliveCountMax"})
}

// KeepAlive reports whether name's block in f has keep-alive on (both
// lines, as the switch writes them).
func (f *File) KeepAlive(name string) bool {
	opts, err := f.HostOptions(name)
	if err != nil {
		return false
	}
	got := map[string]string{}
	for _, o := range opts {
		got[strings.ToLower(o.Keyword)] = strings.Join(o.Args, " ")
	}
	return got["serveraliveinterval"] == "60" && got["serveralivecountmax"] == "3"
}

// OwnHosts are the names of the hosts in ferrybox's file, in its order.
func (c *Config) OwnHosts() []string {
	names := []string{}
	for _, h := range c.Hosts(LocalUser()) {
		if h.Source == FromFerrybox && !h.Shadowed {
			names = append(names, h.Name)
		}
	}
	return names
}

// SaveKeepAlive switches keep-alive on or off for names, hosts in ferrybox's
// file, and saves that file after copying it (SaveFerryboxBackup): the lines it
// replaces can have values that the user wrote. backup is "" if nothing
// changed.
func (c *Config) SaveKeepAlive(names []string, on bool, now time.Time) (backup string, err error) {
	f := c.Ferrybox
	for _, n := range names {
		if f, err = f.SetKeepAlive(n, on); err != nil {
			return "", err
		}
	}
	if len(names) == 0 || slices.Equal(f.Lines, c.Ferrybox.Lines) {
		return "", nil
	}
	return c.SaveFerryboxBackup(f, now)
}

// KeepAliveView is the body of GET and PUT /v1/ssh/keepalive: ferrybox's own
// hosts by what keep-alive does there.
type KeepAliveView struct {
	On  []string `json:"on"`
	Off []string `json:"off"`
	// Own are the hosts with other values than the switch writes. The
	// dashboard's switch leaves them alone.
	Own []string `json:"own"`
	// Lines is what the switch writes to a host, and File where.
	Lines []string `json:"lines"`
	File  string   `json:"file"`
	// Changed are the hosts a PUT changed, and Backup the copy of File from
	// before.
	Changed []string `json:"changed,omitempty"`
	Backup  string   `json:"backup,omitempty"`
}

// KeepAliveRequest is the body of PUT /v1/ssh/keepalive. Without Hosts it is
// for every host that has the other state.
type KeepAliveRequest struct {
	On    *bool    `json:"on"`
	Hosts []string `json:"hosts,omitempty"`
}

func (e *HostEditor) keepAliveView(c *Config) KeepAliveView {
	v := KeepAliveView{On: []string{}, Off: []string{}, Own: []string{}, File: e.Paths.FerryboxConfig()}
	for _, o := range KeepAliveOptions {
		v.Lines = append(v.Lines, o.Keyword+" "+strings.Join(o.Args, " "))
	}
	for _, n := range c.OwnHosts() {
		switch {
		case c.Ferrybox.KeepAlive(n):
			v.On = append(v.On, n)
		case hasKeepAliveLine(c.Ferrybox, n):
			v.Own = append(v.Own, n)
		default:
			v.Off = append(v.Off, n)
		}
	}
	return v
}

// hasKeepAliveLine: the host has a line that the switch would replace.
func hasKeepAliveLine(f *File, name string) bool {
	opts, _ := f.HostOptions(name)
	return slices.ContainsFunc(opts, func(o Option) bool {
		return slices.ContainsFunc(KeepAliveOptions, func(k Option) bool { return strings.EqualFold(o.Keyword, k.Keyword) })
	})
}

func (e *HostEditor) serveKeepAlive(w http.ResponseWriter, r *http.Request) {
	c, err := Load(e.Paths)
	if err != nil {
		hostFail(w, http.StatusInternalServerError, err)
		return
	}
	api.WriteJSON(w, http.StatusOK, e.keepAliveView(c))
}

// serveSetKeepAlive is `ferrybox hosts keepalive on|off` for the dashboard. It
// changes only hosts that have the other state, so that Hosts can take back
// just what an earlier answer said was Changed.
func (e *HostEditor) serveSetKeepAlive(w http.ResponseWriter, r *http.Request) {
	var req KeepAliveRequest
	if err := decodeHost(w, r, &req); err != nil {
		hostFail(w, http.StatusBadRequest, err)
		return
	}
	if req.On == nil {
		hostFail(w, http.StatusBadRequest, badHost("on must be true or false"))
		return
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	c, err := Load(e.Paths)
	if err != nil {
		hostFail(w, http.StatusInternalServerError, err)
		return
	}
	was := e.keepAliveView(c)
	if len(was.On)+len(was.Off)+len(was.Own) == 0 {
		hostFail(w, http.StatusConflict, errors.New("ferrybox has no hosts yet"))
		return
	}
	names := was.On
	if *req.On {
		names = was.Off
	}
	if req.Hosts != nil {
		for _, n := range req.Hosts {
			if !ownHost(w, c, n) {
				return
			}
		}
		names = slices.DeleteFunc(slices.Clone(names), func(n string) bool { return !slices.Contains(req.Hosts, n) })
	}
	backup, err := c.SaveKeepAlive(names, *req.On, e.Now())
	if err != nil {
		hostFail(w, http.StatusInternalServerError, fmt.Errorf("keep-alive: %w", err))
		return
	}
	if len(names) > 0 {
		e.log.Info("keep-alive changed", "on", *req.On, "hosts", names, "backup", backup)
	}
	v := e.keepAliveView(c)
	v.Changed, v.Backup = names, backup
	api.WriteJSON(w, http.StatusOK, v)
}
