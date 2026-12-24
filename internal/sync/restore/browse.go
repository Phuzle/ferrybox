package restore

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

var (
	// ErrNoEntry: the snapshot has nothing at that path.
	ErrNoEntry = errors.New("the snapshot has nothing at this path")
	// ErrNotFolder and ErrNotFile: the path is something else.
	ErrNotFolder = errors.New("not a folder")
	ErrNotFile   = errors.New("not a file")
)

// An Item is one name in a folder of a snapshot.
type Item struct {
	Name   string  `json:"name"`
	Path   string  `json:"path"`
	Type   string  `json:"type"` // "file", "dir" or "symlink"
	Mode   *uint32 `json:"mode,omitempty"`
	Mtime  *string `json:"mtime,omitempty"`
	Size   *int64  `json:"size,omitempty"`   // a file's
	Target *string `json:"target,omitempty"` // a symlink's
	// Files and Bytes count every file under a folder.
	Files *int64 `json:"files,omitempty"`
	Bytes *int64 `json:"bytes,omitempty"`
}

// List returns what is directly in the folder at path ("" is the top, with
// one name per source): folders first, then by name, bytewise. Folders the
// manifest leaves out are listed too.
func (s *Snapshot) List(path string) ([]Item, error) {
	prefix := ""
	if path != "" {
		prefix = path + "/"
	}
	found := path == ""
	var out []Item
	at := map[string]int{} // name -> index in out
	for _, e := range s.Manifest.Entries {
		if e.Path == path {
			if e.Type != "dir" {
				return nil, fmt.Errorf("%q: %w", path, ErrNotFolder)
			}
			found = true
			continue
		}
		rest, ok := strings.CutPrefix(e.Path, prefix)
		if !ok {
			continue
		}
		found = true
		name, _, deeper := strings.Cut(rest, "/")
		i, seen := at[name]
		if !seen {
			i = len(out)
			at[name] = i
			out = append(out, Item{Name: name, Path: prefix + name, Type: "dir"})
		}
		it := &out[i]
		if !deeper {
			it.Type, it.Mode, it.Mtime, it.Size, it.Target = e.Type, e.Mode, e.Mtime, e.Size, e.Target
		}
		if it.Type == "dir" {
			if it.Files == nil {
				it.Files, it.Bytes = new(int64), new(int64)
			}
			if e.Type == "file" {
				*it.Files++
				*it.Bytes += *e.Size
			}
		}
	}
	if !found {
		return nil, fmt.Errorf("%q: %w", path, ErrNoEntry)
	}
	slices.SortFunc(out, func(a, b Item) int {
		if ad, bd := a.Type == "dir", b.Type == "dir"; ad != bd {
			if ad {
				return -1
			}
			return 1
		}
		return cmp.Compare(a.Name, b.Name)
	})
	return out, nil
}

// Entry returns the entry at path; a folder the manifest leaves out is a
// bare dir.
func (s *Snapshot) Entry(path string) (protocol.Entry, error) {
	implied := false
	for _, e := range s.Manifest.Entries {
		if e.Path == path {
			return e, nil
		}
		implied = implied || strings.HasPrefix(e.Path, path+"/")
	}
	if implied {
		return protocol.Entry{Path: path, Type: "dir"}, nil
	}
	return protocol.Entry{}, fmt.Errorf("%q: %w", path, ErrNoEntry)
}

// Sub is the snapshot with only what is at path and under it, moved to the
// top: Sub("files/images") holds "images" and "images/…". It is for ToDir,
// ToTar and Verify; its Receipt is still the whole snapshot's. Sub("") is s.
func (s *Snapshot) Sub(path string) (*Snapshot, error) {
	if path == "" {
		return s, nil
	}
	cut := strings.LastIndexByte(path, '/') + 1
	m := *s.Manifest
	m.Entries = nil
	for _, e := range s.Manifest.Entries {
		if e.Path == path || strings.HasPrefix(e.Path, path+"/") {
			e.Path = e.Path[cut:]
			m.Entries = append(m.Entries, e)
		}
	}
	if len(m.Entries) == 0 {
		return nil, fmt.Errorf("%q: %w", path, ErrNoEntry)
	}
	return &Snapshot{Ref: s.Ref, Receipt: s.Receipt, Manifest: &m, src: s.src}, nil
}

// Filter is the snapshot with only the entries that keep wants, for ToDir
// and Verify; its Receipt is still the whole snapshot's.
func (s *Snapshot) Filter(keep func(protocol.Entry) bool) *Snapshot {
	m := *s.Manifest
	m.Entries = nil
	for _, e := range s.Manifest.Entries {
		if keep(e) {
			m.Entries = append(m.Entries, e)
		}
	}
	return &Snapshot{Ref: s.Ref, Receipt: s.Receipt, Manifest: &m, src: s.src}
}

// WriteFile writes the content of the file at path to w. Each blob is
// checked before any of it is written.
func (s *Snapshot) WriteFile(ctx context.Context, path string, w io.Writer) error {
	e, err := s.Entry(path)
	if err != nil {
		return err
	}
	if e.Type != "file" {
		return fmt.Errorf("%q: %w", path, ErrNotFile)
	}
	for _, b := range e.Blobs {
		if err := ctx.Err(); err != nil {
			return err
		}
		data, err := s.blob(ctx, b)
		if err != nil {
			return fmt.Errorf("%s: %w", path, err)
		}
		if _, err := w.Write(data); err != nil {
			return err
		}
	}
	return nil
}
