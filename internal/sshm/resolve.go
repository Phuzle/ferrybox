package sshm

import (
	"fmt"
	"path"
	"strconv"
	"strings"
)

// Resolved is what ssh would use for one host, from the user's
// configuration (what `ssh -G host` prints, for the options set in files).
type Resolved struct {
	// Host is the name asked for.
	Host string
	// Uncertain lists Match criteria ferrybox does not evaluate (exec,
	// localnetwork, …); with any, ssh may resolve differently.
	Uncertain []string

	values  map[string][]Value
	order   []string
	locUser string
}

// Value is one setting and where it came from.
type Value struct {
	Args []string
	File string
	Line int
}

// String joins the arguments with spaces.
func (v Value) String() string { return strings.Join(v.Args, " ") }

// multiKeys accumulate every occurrence; all other options keep the first.
var multiKeys = map[string]bool{
	"identityfile": true, "certificatefile": true, "localforward": true, "remoteforward": true,
	"dynamicforward": true, "sendenv": true, "setenv": true,
}

// Resolve applies the configuration for host the way ssh does: files in
// order, Includes inline, Host and Match sections gating what follows, the
// first value of an option winning (all values for IdentityFile, forwards
// and the like). localUser is the user name ssh would default to.
func (c *Config) Resolve(host, localUser string) *Resolved {
	r := &Resolved{Host: host, values: map[string][]Value{}, locUser: localUser}
	active := true
	c.walk(c.Root, host, r, &active, false)
	return r
}

func (c *Config) walk(f *File, host string, r *Resolved, active *bool, neverMatch bool) {
	c.walkDepth(f, host, r, active, neverMatch, 0)
}

func (c *Config) walkDepth(f *File, host string, r *Resolved, active *bool, neverMatch bool, depth int) {
	if depth > maxDepth { // read refuses loops; this is a second guard
		return
	}
	for _, e := range f.Entries {
		switch e.Key {
		case "host":
			*active = !neverMatch && matchHostLine(host, e.Args)
		case "match":
			*active = !neverMatch && c.matchCriteria(e, host, r)
		case "include":
			was := *active
			for _, target := range c.includes[f.Path][e.Line] {
				if inc, ok := c.Files[target]; ok {
					c.walkDepth(inc, host, r, active, neverMatch || !was, depth+1)
				}
			}
			*active = was
		default:
			if *active {
				r.set(e, f.Path)
			}
		}
	}
}

func (r *Resolved) set(e Entry, file string) {
	v := Value{Args: e.Args, File: file, Line: e.Line}
	if _, seen := r.values[e.Key]; !seen {
		r.order = append(r.order, e.Key)
	} else if !multiKeys[e.Key] {
		return
	}
	r.values[e.Key] = append(r.values[e.Key], v)
}

// Get returns the value of a single-valued option (lower-case key), if set.
func (r *Resolved) Get(key string) (Value, bool) {
	vs := r.values[key]
	if len(vs) == 0 {
		return Value{}, false
	}
	return vs[0], true
}

// All returns every value of an option, in order.
func (r *Resolved) All(key string) []Value { return r.values[key] }

// Keys returns the options set, in the order first seen.
func (r *Resolved) Keys() []string { return append([]string(nil), r.order...) }

// HostName is the address to connect to: HostName (with %h and %%
// expanded) or the name asked for. ssh lower-cases the name it uses for %h
// and the default.
func (r *Resolved) HostName() string {
	v, ok := r.Get("hostname")
	if !ok || len(v.Args) == 0 {
		return strings.ToLower(r.Host)
	}
	return expandPercentH(v.Args[0], strings.ToLower(r.Host))
}

// User is the login name: User, or the local user.
func (r *Resolved) User() string {
	if v, ok := r.Get("user"); ok && len(v.Args) > 0 {
		return v.Args[0]
	}
	return r.locUser
}

// Port is Port, or 22.
func (r *Resolved) Port() int {
	if v, ok := r.Get("port"); ok && len(v.Args) > 0 {
		if p, err := strconv.Atoi(v.Args[0]); err == nil {
			return p
		}
	}
	return 22
}

// IdentityFiles are the IdentityFile values as written (ssh -G does not
// expand ~ either).
func (r *Resolved) IdentityFiles() []string {
	var out []string
	for _, v := range r.All("identityfile") {
		out = append(out, v.Args...)
	}
	return out
}

// ProxyJump is ProxyJump, or "".
func (r *Resolved) ProxyJump() string {
	if v, ok := r.Get("proxyjump"); ok {
		return v.String()
	}
	return ""
}

// ProxyCommand is ProxyCommand as written, or "" (also for "none").
func (r *Resolved) ProxyCommand() string {
	if v, ok := r.Get("proxycommand"); ok && !strings.EqualFold(v.String(), "none") {
		return v.String()
	}
	return ""
}

func expandPercentH(s, host string) string {
	if !strings.Contains(s, "%") {
		return s
	}
	var b strings.Builder
	for i := 0; i < len(s); i++ {
		if s[i] == '%' && i+1 < len(s) {
			switch s[i+1] {
			case 'h':
				b.WriteString(host)
				i++
				continue
			case '%':
				b.WriteByte('%')
				i++
				continue
			}
		}
		b.WriteByte(s[i])
	}
	return b.String()
}

// matchHostLine is OpenSSH's Host matching: any pattern must match the
// name as typed and no negated (!) one may. Case counts (checked against
// OpenSSH 10: `ssh -G WEB2` matches "Host WEB2", `ssh -G web2` does not).
func matchHostLine(host string, patterns []string) bool {
	return matchList(host, patterns, false)
}

// matchList matches s against patterns with ! negation. foldPatterns lower-
// cases the patterns first (Match host and originalhost do; Host lines and
// Match user do not).
func matchList(s string, patterns []string, foldPatterns bool) bool {
	found := false
	for _, p := range patterns {
		neg := strings.HasPrefix(p, "!")
		p = strings.TrimPrefix(p, "!")
		if foldPatterns {
			p = strings.ToLower(p)
		}
		if globMatch(p, s) {
			if neg {
				return false
			}
			found = true
		}
	}
	return found
}

// globMatch matches ssh patterns: * and ? only.
func globMatch(pattern, s string) bool {
	// path.Match also understands [ and \; ssh does not, so escape them.
	p := strings.NewReplacer(`\`, `\\`, `[`, `\[`).Replace(pattern)
	ok, err := path.Match(p, s)
	if err != nil {
		return false
	}
	if ok {
		return true
	}
	// path.Match's * does not cross "/"; ssh's does. Host names rarely have
	// one, but be exact.
	if strings.Contains(s, "/") && strings.Contains(pattern, "*") {
		return wildMatch(pattern, s)
	}
	return false
}

func wildMatch(p, s string) bool {
	for len(p) > 0 {
		switch p[0] {
		case '*':
			for i := 0; i <= len(s); i++ {
				if wildMatch(p[1:], s[i:]) {
					return true
				}
			}
			return false
		case '?':
			if s == "" {
				return false
			}
		default:
			if s == "" || s[0] != p[0] {
				return false
			}
		}
		p, s = p[1:], s[1:]
	}
	return s == ""
}

// matchCriteria evaluates a Match line. ferrybox evaluates all, host,
// originalhost, user and localuser; the others (exec, canonical, final,
// localnetwork, tagged, …) count as not matching and are listed in
// r.Uncertain, since ssh might match them.
func (c *Config) matchCriteria(e Entry, host string, r *Resolved) bool {
	args := e.Args
	if len(args) == 0 {
		return false
	}
	result := true
	for i := 0; i < len(args); i++ {
		crit := strings.ToLower(args[i])
		neg := strings.HasPrefix(crit, "!")
		crit = strings.TrimPrefix(crit, "!")
		if crit == "all" {
			if neg {
				result = false
			}
			continue
		}
		if i+1 >= len(args) && crit != "canonical" && crit != "final" {
			r.Uncertain = append(r.Uncertain, fmt.Sprintf("%s:%d: Match %s has no argument", e.Keyword, e.Line, crit))
			return false
		}
		var ok bool
		switch crit {
		case "host":
			i++
			ok = matchList(strings.ToLower(r.HostName()), strings.Split(args[i], ","), true)
		case "originalhost":
			i++
			ok = matchList(strings.ToLower(host), strings.Split(args[i], ","), true)
		case "user":
			i++
			ok = matchList(r.User(), strings.Split(args[i], ","), false)
		case "localuser":
			i++
			ok = matchList(r.locUser, strings.Split(args[i], ","), false)
		case "canonical", "final":
			r.Uncertain = append(r.Uncertain, "Match "+crit)
			ok = false
		default:
			i++
			r.Uncertain = append(r.Uncertain, "Match "+crit+" "+args[i])
			ok = false
		}
		if neg {
			ok = !ok
		}
		if !ok {
			result = false
		}
	}
	return result
}
