package restore

import (
	"fmt"
	"slices"

	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// A Change is one difference between two manifests.
type Change struct {
	Op     string `json:"op"` // "+" added, "-" removed, "~" changed
	Path   string `json:"path"`
	Type   string `json:"type"`             // the entry's type (the new one when changed)
	Detail string `json:"detail,omitempty"` // for "~": what changed
}

func (c Change) String() string {
	s := c.Op + " " + c.Path
	if c.Type == "dir" {
		s += "/"
	}
	if c.Detail != "" {
		s += "  (" + c.Detail + ")"
	}
	return s
}

// Diff lists what changed from manifest a to manifest b, in path order.
func Diff(a, b *protocol.Manifest) []Change {
	var out []Change
	i, j := 0, 0
	for i < len(a.Entries) || j < len(b.Entries) {
		switch {
		case j == len(b.Entries) || (i < len(a.Entries) && a.Entries[i].Path < b.Entries[j].Path):
			out = append(out, Change{Op: "-", Path: a.Entries[i].Path, Type: a.Entries[i].Type})
			i++
		case i == len(a.Entries) || b.Entries[j].Path < a.Entries[i].Path:
			out = append(out, Change{Op: "+", Path: b.Entries[j].Path, Type: b.Entries[j].Type})
			j++
		default:
			if d := entryDiff(a.Entries[i], b.Entries[j]); d != "" {
				out = append(out, Change{Op: "~", Path: b.Entries[j].Path, Type: b.Entries[j].Type, Detail: d})
			}
			i++
			j++
		}
	}
	return out
}

func entryDiff(a, b protocol.Entry) string {
	if a.Type != b.Type {
		return a.Type + " → " + b.Type
	}
	var d []string
	switch a.Type {
	case "file":
		if !slices.Equal(a.Blobs, b.Blobs) {
			if *a.Size != *b.Size {
				d = append(d, fmt.Sprintf("size %d → %d", *a.Size, *b.Size))
			} else {
				d = append(d, "content")
			}
		}
	case "symlink":
		if *a.Target != *b.Target {
			d = append(d, fmt.Sprintf("target %q → %q", *a.Target, *b.Target))
		}
	}
	if ma, mb := modeText(a.Mode), modeText(b.Mode); ma != mb {
		d = append(d, "mode "+ma+" → "+mb)
	}
	if ta, tb := optText(a.Mtime), optText(b.Mtime); ta != tb {
		d = append(d, "mtime "+ta+" → "+tb)
	}
	out := ""
	for i, s := range d {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}

func modeText(m *uint32) string {
	if m == nil {
		return "-"
	}
	return fmt.Sprintf("%04o", *m)
}

func optText(s *string) string {
	if s == nil {
		return "-"
	}
	return *s
}
