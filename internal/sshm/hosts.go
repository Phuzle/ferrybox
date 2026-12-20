package sshm

import (
	"strings"
)

// Source says where a host is defined.
type Source string

const (
	// FromUser hosts are in ~/.ssh/config or a file it Includes. ferrybox
	// reads them and never edits them (except "move to ferrybox").
	FromUser Source = "config"
	// FromFerrybox hosts are in ~/.ssh/ferrybox/config, which ferrybox owns.
	FromFerrybox Source = "ferrybox"
)

// Host is one concrete host alias (a Host pattern without wildcards or !)
// and what ssh resolves for it.
type Host struct {
	Name   string `json:"name"`
	Source Source `json:"source"`
	// File and Line are where its Host line is.
	File string `json:"file"`
	Line int    `json:"line"`
	// Shadowed means an earlier Host line with the same name wins in ssh
	// (e.g. a ferrybox host also defined in the user's file, or the other
	// way round).
	Shadowed bool `json:"shadowed,omitempty"`

	HostName      string   `json:"hostname"`
	User          string   `json:"user"`
	Port          int      `json:"port"`
	IdentityFiles []string `json:"identity_files,omitempty"`
	ProxyJump     string   `json:"proxy_jump,omitempty"`
	// ProxyCommand is the host's ProxyCommand as written (not "none").
	ProxyCommand string `json:"proxy_command,omitempty"`
	// Uncertain is set when Match lines ferrybox cannot evaluate apply.
	Uncertain []string `json:"uncertain,omitempty"`
}

// Concrete reports whether pattern names one host (no *, ? or !).
func Concrete(pattern string) bool {
	return pattern != "" && !strings.ContainsAny(pattern, "*?!")
}

// Hosts lists every concrete host alias: the user's (in ssh's reading
// order) and ferrybox's, each resolved as ssh would. If ferrybox's file is not
// linked yet, its hosts are listed anyway (resolved as if it were included
// at the top, where IncludeLine goes). A name defined twice is listed once,
// from where ssh finds it first; the other copy is marked Shadowed.
func (c *Config) Hosts(localUser string) []Host {
	var out []Host
	seen := map[string]int{}
	add := func(f *File, e Entry) {
		src := FromUser
		if f.Path == c.Paths.FerryboxConfig() {
			src = FromFerrybox
		}
		for _, p := range e.Args {
			if !Concrete(p) {
				continue
			}
			h := Host{Name: p, Source: src, File: f.Path, Line: e.Line}
			key := p // ssh's Host matching is case-sensitive
			if _, dup := seen[key]; dup {
				h.Shadowed = true
			} else {
				seen[key] = len(out)
			}
			out = append(out, h)
		}
	}
	if !c.Linked {
		c.eachHostLine(c.Ferrybox, map[string]bool{}, add)
	}
	c.eachHostLine(c.Root, map[string]bool{}, add)
	for i := range out {
		if out[i].Shadowed {
			continue
		}
		r := c.resolveListed(out[i].Name, localUser)
		out[i].HostName, out[i].User, out[i].Port = r.HostName(), r.User(), r.Port()
		out[i].IdentityFiles, out[i].ProxyJump, out[i].Uncertain = r.IdentityFiles(), r.ProxyJump(), r.Uncertain
		out[i].ProxyCommand = r.ProxyCommand()
	}
	return out
}

// Host returns the host named name exactly (the copy ssh uses), or false.
func (c *Config) Host(name, localUser string) (Host, bool) {
	for _, h := range c.Hosts(localUser) {
		if h.Name == name && !h.Shadowed {
			return h, true
		}
	}
	return Host{}, false
}

// resolveListed resolves name as ssh will once ferrybox's file is linked.
func (c *Config) resolveListed(name, localUser string) *Resolved {
	if c.Linked {
		return c.Resolve(name, localUser)
	}
	r := &Resolved{Host: name, values: map[string][]Value{}, locUser: localUser}
	active := true
	c.walk(c.Ferrybox, name, r, &active, false)
	active = true // the user's file starts outside any Host block
	c.walk(c.Root, name, r, &active, false)
	return r
}

// eachHostLine calls fn for every Host line in f and the files it
// Includes, in ssh's reading order (an included file's lines at its Include).
func (c *Config) eachHostLine(f *File, seen map[string]bool, fn func(*File, Entry)) {
	if f == nil || seen[f.Path] || len(seen) > 4096 {
		return
	}
	seen[f.Path] = true
	for _, e := range f.Entries {
		switch e.Key {
		case "host":
			fn(f, e)
		case "include":
			for _, t := range c.includes[f.Path][e.Line] {
				c.eachHostLine(c.Files[t], seen, fn)
			}
		}
	}
}
