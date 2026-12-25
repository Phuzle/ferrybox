package sshm

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/cli"
	"github.com/Phuzle/ferrybox/internal/ns"
)

// ErrNotLinked means ~/.ssh/config does not Include ferrybox's file yet.
var ErrNotLinked = cli.Error(`~/.ssh/config does not Include ferrybox's hosts yet; run "%[1]s hosts link" first`)

// LinkState says how ~/.ssh/config pulls in ferrybox's file.
type LinkState struct {
	// Linked: ssh reads ferrybox's file.
	Linked bool `json:"linked"`
	// File and Line are the Include line that does it (0 if none).
	File string `json:"file,omitempty"`
	Line int    `json:"line,omitempty"`
	// AtTop: that line is ferrybox's own, outside any Host or Match block of
	// ~/.ssh/config, so ferrybox can remove it again.
	AtTop bool `json:"at_top"`
	// Problem explains a link that does not work as it should (an Include
	// inside a Host or Match block only applies to the hosts that match it).
	Problem string `json:"problem,omitempty"`
}

// Link reports whether and where ~/.ssh/config Includes ferrybox's file.
func (c *Config) Link() LinkState {
	var st LinkState
	target := c.Paths.FerryboxConfig()
	for _, b := range c.Root.Blocks() {
		for _, e := range b.Entries {
			if e.Key != "include" || !containsString(c.IncludesOf(c.Root.Path, e.Line), target) {
				continue
			}
			st = LinkState{Linked: true, File: c.Root.Path, Line: e.Line}
			if b.Kind == Global && len(e.Args) == 1 {
				st.AtTop = true
				return st
			}
			if b.Kind != Global {
				st.Problem = fmt.Sprintf("%s:%d Includes ferrybox's file inside a %s block, so its hosts only apply when that block matches; move the line to the top",
					c.Root.Path, e.Line, map[BlockKind]string{HostBlock: "Host", MatchBlock: "Match"}[b.Kind])
			}
		}
	}
	if !st.Linked && c.Linked {
		st.Linked = true
		for path, lines := range c.includes {
			for line, targets := range lines {
				if containsString(targets, target) {
					st.File, st.Line = path, line
				}
			}
		}
	}
	return st
}

func containsString(list []string, s string) bool {
	for _, v := range list {
		if v == s {
			return true
		}
	}
	return false
}

// AddInclude puts IncludeLine at the very top of ~/.ssh/config, after
// copying the file to a timestamped backup, and returns the backup's path
// ("" if there was no file to copy: then the file is made, 0600). It does
// nothing (and returns "") if ssh already reads ferrybox's file.
func (c *Config) AddInclude(now time.Time) (backup string, err error) {
	if st := c.Link(); st.Linked {
		if st.Problem != "" {
			return "", errors.New(st.Problem)
		}
		return "", nil
	}
	err = c.locked(func() error {
		u, err := c.openUserFile(c.Paths.UserConfig(), c.Root)
		if err != nil {
			return err
		}
		if backup, err = u.backup(now); err != nil {
			return err
		}
		return u.write(append([]byte(IncludeLine+u.newline()), u.data...))
	})
	if err != nil {
		return backup, err
	}
	return backup, c.reload()
}

// RemoveInclude takes ferrybox's Include line out of ~/.ssh/config (after a
// backup, whose path it returns). ferrybox's file stays, so linking again
// brings its hosts back. It does nothing if there is no such line, and
// refuses when ferrybox's file is pulled in some other way.
func (c *Config) RemoveInclude(now time.Time) (backup string, err error) {
	st := c.Link()
	if !st.Linked {
		return "", nil
	}
	if !st.AtTop || st.File != c.Root.Path {
		return "", fmt.Errorf("%s:%d pulls in ferrybox's file in a way ferrybox did not write; remove that line by hand", st.File, st.Line)
	}
	// Every top-level Include of exactly ferrybox's file goes.
	drop := map[int]bool{}
	for _, b := range c.Root.Blocks() {
		if b.Kind != Global {
			continue
		}
		for _, e := range b.Entries {
			if e.Key == "include" && len(e.Args) == 1 && containsString(c.IncludesOf(c.Root.Path, e.Line), c.Paths.FerryboxConfig()) {
				drop[e.Line] = true
			}
		}
	}
	err = c.locked(func() error {
		u, err := c.openUserFile(c.Paths.UserConfig(), c.Root)
		if err != nil {
			return err
		}
		if backup, err = u.backup(now); err != nil {
			return err
		}
		var kept []string
		for i, l := range splitKeepEnds(u.data) {
			if !drop[i+1] {
				kept = append(kept, l)
			}
		}
		nl := u.newline()
		data := []byte(strings.Join(kept, nl))
		if len(kept) > 0 {
			data = append(data, nl...)
		}
		return u.write(data)
	})
	if err != nil {
		return backup, err
	}
	return backup, c.reload()
}

// movedPrefix starts each line ferrybox comments out when it moves a host.
var movedPrefix = "# moved to " + ns.Name() + ": "

// MovePlan is what moving a host from the user's file to ferrybox's does.
type MovePlan struct {
	Name string `json:"name"`
	// File and Header..End are the lines that get commented out.
	File   string `json:"file"`
	Header int    `json:"header"`
	End    int    `json:"end"`
	// Options are copied into ferrybox's file.
	Options []Option `json:"options"`
	// Changes are settings ssh would resolve differently for the host after
	// the move (ferrybox's file is read first, before the user's global and
	// Host * lines), as "keyword: before -> after".
	Changes []string `json:"changes,omitempty"`

	ferrybox *File // ferrybox's file after the move
	user     *File // the user's file after the move
}

// PlanMove works out moving name's Host block from the user's files into
// ferrybox's, without writing anything.
func (c *Config) PlanMove(name, localUser string) (*MovePlan, error) {
	if st := c.Link(); !st.Linked {
		return nil, ErrNotLinked
	} else if st.Problem != "" {
		return nil, errors.New(st.Problem)
	}
	h, ok := c.Host(name, localUser)
	if !ok {
		return nil, fmt.Errorf("%w %q", ErrNoHost, name)
	}
	if h.Source == FromFerrybox {
		return nil, fmt.Errorf("%s is already one of ferrybox's hosts", name)
	}
	f := c.Files[h.File]
	b, err := f.hostBlock(name)
	if err != nil {
		return nil, err
	}
	if _, err := c.Ferrybox.hostBlock(name); err == nil {
		return nil, fmt.Errorf("ferrybox's file already has a Host %s block", name)
	}
	p := &MovePlan{Name: name, File: f.Path, Header: b.Header, End: b.End}
	for _, e := range b.Entries {
		if e.Key == "include" {
			return nil, fmt.Errorf("%s:%d: the Host %s block has an Include; move it by hand", f.Path, e.Line, name)
		}
		p.Options = append(p.Options, Option{Keyword: e.Keyword, Args: e.Args})
	}
	if p.ferrybox, err = c.Ferrybox.SetHost(name, p.Options, nil); err != nil {
		return nil, err
	}
	lines := append([]string(nil), f.Lines...)
	for n := b.Header; n <= b.End; n++ {
		lines[n-1] = movedPrefix + lines[n-1]
	}
	if p.user, err = Parse(f.Path, joinLines(lines)); err != nil {
		return nil, err
	}

	after := *c
	after.Files = make(map[string]*File, len(c.Files))
	for k, v := range c.Files {
		after.Files[k] = v
	}
	after.Files[f.Path] = p.user
	after.Files[c.Paths.FerryboxConfig()] = p.ferrybox
	if f.Path == c.Root.Path {
		after.Root = p.user
	}
	after.Ferrybox = p.ferrybox
	p.Changes = diffResolved(c.Resolve(name, localUser), after.Resolve(name, localUser))
	return p, nil
}

// diffResolved lists the keywords whose first (or, for lists, every) value
// differs.
func diffResolved(before, after *Resolved) []string {
	keys := before.Keys()
	for _, k := range after.Keys() {
		if !containsString(keys, k) {
			keys = append(keys, k)
		}
	}
	var out []string
	for _, k := range keys {
		b, a := valuesOf(before, k), valuesOf(after, k)
		if b != a {
			out = append(out, fmt.Sprintf("%s: %s -> %s", k, orNone(b), orNone(a)))
		}
	}
	return out
}

func valuesOf(r *Resolved, key string) string {
	if multiKeys[key] {
		var parts []string
		for _, v := range r.All(key) {
			parts = append(parts, v.String())
		}
		return strings.Join(parts, ", ")
	}
	if v, ok := r.Get(key); ok {
		return v.String()
	}
	return ""
}

func orNone(s string) string {
	if s == "" {
		return "(none)"
	}
	return s
}

// Move carries out p, holding the edit lock: both files are checked
// against what the plan was made from, ferrybox's file is written first (it
// is read before the user's, so the host keeps working if the second write
// fails), then the original lines are commented out after a backup of their
// file, whose path it returns.
func (c *Config) Move(p *MovePlan, now time.Time) (backup string, err error) {
	src := c.Files[p.File]
	if src == nil {
		return "", fmt.Errorf("%s: %w", p.File, ErrChanged)
	}
	err = c.locked(func() error {
		// Check both files before writing either.
		u, err := c.openUserFile(p.File, src)
		if err != nil {
			return err
		}
		if err := c.saveFerryboxLocked(p.ferrybox); err != nil {
			return err
		}
		if backup, err = u.backup(now); err != nil {
			return err
		}
		lines := splitKeepEnds(u.data)
		for n := p.Header; n <= p.End; n++ {
			lines[n-1] = movedPrefix + lines[n-1]
		}
		nl := u.newline()
		return u.write([]byte(strings.Join(lines, nl) + nl))
	})
	if err != nil {
		return backup, err
	}
	return backup, c.reload()
}
