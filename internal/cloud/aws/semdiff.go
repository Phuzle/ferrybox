package aws

import (
	"fmt"
	"strings"
)

// FieldChange is one setting a change adds (From ""), removes (To "") or
// changes. Secret values show as Hidden.
type FieldChange struct {
	Key  string `json:"key"`
	From string `json:"from,omitempty"`
	To   string `json:"to,omitempty"`
}

// SectionChange is one section a change adds, removes or changes, read
// from both files (not from a text diff).
type SectionChange struct {
	// Kind is "sso-session", "profile" ([default] too), or another
	// section's kind ("services", "plugins"...).
	Kind   string        `json:"kind"`
	Name   string        `json:"name"`
	Change string        `json:"change"` // added, removed, changed
	Owner  Owner         `json:"owner,omitempty"`
	Fields []FieldChange `json:"fields,omitempty"`
}

// Section changes.
const (
	Added   = "added"
	Removed = "removed"
	Changed = "changed"
)

// sectionID names a section across two versions of a file: [profile dev]
// and [profile "dev"] are one, and [default] is profile default.
func sectionID(s *Section) (kind, name, id string) {
	kind, name = s.Kind, s.Name
	if kind == "default" {
		kind, name = "profile", "default"
	}
	if name == "" {
		return kind, s.Header, "[" + s.Header + "]"
	}
	return kind, name, kind + " " + name
}

// settingValue is a setting's value with its nested lines, a secret hidden.
func settingValue(st Setting) string {
	if Secret(st.Key) {
		return Hidden
	}
	return shownValue(st.Key, rawValue(st))
}

// rawValue is a setting's value with its nested lines, as written.
func rawValue(st Setting) string {
	v := st.Value
	for _, l := range st.Sub {
		v += "\n" + strings.TrimSpace(l)
	}
	return v
}

// SemanticDiff lists the sections that differ between from and to: those
// of from in its order, then the ones only to has. A repeated section
// counts once (the first, as the AWS CLI reads it).
func SemanticDiff(from, to *File) []SectionChange {
	type sec struct {
		kind, name string
		s          *Section
	}
	index := func(f *File) (map[string]sec, []string) {
		m, order := map[string]sec{}, []string{}
		for _, s := range f.Sections {
			k, n, id := sectionID(s)
			if _, dup := m[id]; dup {
				continue
			}
			m[id] = sec{k, n, s}
			order = append(order, id)
		}
		return m, order
	}
	a, aOrder := index(from)
	b, bOrder := index(to)
	out := []SectionChange{}
	for _, id := range aOrder {
		x := a[id]
		y, ok := b[id]
		if !ok {
			out = append(out, SectionChange{Kind: x.kind, Name: x.name, Change: Removed, Owner: x.s.Owner, Fields: fieldsOf(x.s, true)})
			continue
		}
		if fields := diffFields(x.s, y.s); len(fields) > 0 {
			out = append(out, SectionChange{Kind: x.kind, Name: x.name, Change: Changed, Owner: y.s.Owner, Fields: fields})
		}
	}
	for _, id := range bOrder {
		if _, ok := a[id]; !ok {
			y := b[id]
			out = append(out, SectionChange{Kind: y.kind, Name: y.name, Change: Added, Owner: y.s.Owner, Fields: fieldsOf(y.s, false)})
		}
	}
	return out
}

func fieldsOf(s *Section, removed bool) []FieldChange {
	var out []FieldChange
	for _, st := range s.Settings {
		if removed {
			out = append(out, FieldChange{Key: st.Key, From: settingValue(st)})
		} else {
			out = append(out, FieldChange{Key: st.Key, To: settingValue(st)})
		}
	}
	return out
}

func diffFields(a, b *Section) []FieldChange {
	first := func(s *Section) (map[string]Setting, []string) {
		m, order := map[string]Setting{}, []string{}
		for _, st := range s.Settings {
			if _, dup := m[st.Key]; !dup {
				m[st.Key] = st
				order = append(order, st.Key)
			}
		}
		return m, order
	}
	am, aOrder := first(a)
	bm, bOrder := first(b)
	var out []FieldChange
	for _, k := range aOrder {
		if v, ok := bm[k]; !ok {
			out = append(out, FieldChange{Key: k, From: settingValue(am[k])})
		} else if rawValue(v) != rawValue(am[k]) {
			out = append(out, FieldChange{Key: k, From: settingValue(am[k]), To: settingValue(v)})
		}
	}
	for _, k := range bOrder {
		if _, ok := am[k]; !ok {
			out = append(out, FieldChange{Key: k, To: settingValue(bm[k])})
		}
	}
	return out
}

// Label names a section for people: "SSO session corp", "profile dev",
// "[services local]".
func (c SectionChange) Label() string {
	switch c.Kind {
	case "sso-session":
		return "SSO session " + c.Name
	case "profile":
		return "profile " + c.Name
	}
	if strings.HasPrefix(c.Name, "[") || strings.Contains(c.Name, " ") || c.Name == c.Kind {
		return "[" + strings.Trim(c.Name, "[]") + "]"
	}
	return "[" + c.Kind + " " + c.Name + "]"
}

// Summarize says in one line what changes did: "Added SSO session corp;
// added profiles a, b; changed profile dev (region)".
func Summarize(changes []SectionChange) string {
	if len(changes) == 0 {
		return "No change"
	}
	type group struct {
		verb, kind string
		names      []string
	}
	var groups []*group
	find := func(verb, kind string) *group {
		for _, g := range groups {
			if g.verb == verb && g.kind == kind {
				return g
			}
		}
		g := &group{verb: verb, kind: kind}
		groups = append(groups, g)
		return g
	}
	for _, c := range changes {
		kind := c.Kind
		name := c.Name
		if kind != "sso-session" && kind != "profile" {
			kind, name = "section", c.Label()
		}
		if c.Change == Changed && len(c.Fields) > 0 && len(c.Fields) <= 3 {
			keys := make([]string, len(c.Fields))
			for i, f := range c.Fields {
				keys[i] = f.Key
			}
			name += " (" + strings.Join(keys, ", ") + ")"
		}
		g := find(c.Change, kind)
		g.names = append(g.names, name)
	}
	parts := make([]string, 0, len(groups))
	for _, g := range groups {
		noun := map[string][2]string{
			"sso-session": {"SSO session", "SSO sessions"},
			"profile":     {"profile", "profiles"},
			"section":     {"section", "sections"},
		}[g.kind]
		n := noun[0]
		if len(g.names) > 1 {
			n = noun[1]
		}
		parts = append(parts, fmt.Sprintf("%s %s %s", g.verb, n, joinMax(g.names, 4)))
	}
	s := strings.Join(parts, "; ")
	return strings.ToUpper(s[:1]) + s[1:]
}

// joinMax joins names, at most max of them, then "and N more".
func joinMax(names []string, max int) string {
	if len(names) <= max {
		return strings.Join(names, ", ")
	}
	return strings.Join(names[:max], ", ") + fmt.Sprintf(" and %d more", len(names)-max)
}
