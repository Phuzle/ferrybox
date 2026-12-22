package protocol

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"unicode/utf8"

	"github.com/Phuzle/ferrybox/internal/sync/chunk"
)

// Manifest limits and constants (docs/protocol.md, sections 5 and 7.5).
const (
	ManifestMediaType  = "application/vnd.ferrybox.manifest.v1+json"
	ManifestMaxBytes   = 64 << 20
	ManifestMaxEntries = 1_000_000
	PathMaxBytes       = 4096
	SegmentMaxBytes    = 255
	LabelMaxBytes      = 256
	LabelsMax          = 64
	ClientFieldMax     = 128
)

// A Manifest lists the files of one snapshot and the blobs that hold them.
type Manifest struct {
	SchemaVersion int               `json:"schemaVersion"`
	MediaType     string            `json:"mediaType"`
	Chunker       string            `json:"chunker"`
	Created       string            `json:"created"`
	Client        Client            `json:"client"`
	Labels        map[string]string `json:"labels,omitempty"`
	Sources       []Source          `json:"sources"`
	Entries       []Entry           `json:"entries"`
}

// Client names the program that made the snapshot.
type Client struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

// A Source is one thing a job backs up: a folder, a file, a database dump.
type Source struct {
	Name string `json:"name"`
	Kind string `json:"kind"`
}

// An Entry is one file, folder or symlink.
type Entry struct {
	Path   string    `json:"path"`
	Type   string    `json:"type"` // "file", "dir" or "symlink"
	Mode   *uint32   `json:"mode,omitempty"`
	Mtime  *string   `json:"mtime,omitempty"`
	Size   *int64    `json:"size,omitempty"`
	Blobs  []BlobRef `json:"blobs,omitempty"`
	Target *string   `json:"target,omitempty"`
}

// A BlobRef is one blob of a file, in order.
type BlobRef struct {
	Digest string `json:"digest"`
	Size   int64  `json:"size"`
}

// MarshalJSON keeps "blobs" on every file entry, even an empty one.
func (e Entry) MarshalJSON() ([]byte, error) {
	m := map[string]any{"path": e.Path, "type": e.Type}
	if e.Mode != nil {
		m["mode"] = *e.Mode
	}
	if e.Mtime != nil {
		m["mtime"] = *e.Mtime
	}
	if e.Size != nil {
		m["size"] = *e.Size
	}
	if e.Type == "file" || e.Blobs != nil {
		blobs := make([]any, len(e.Blobs))
		for i, b := range e.Blobs {
			blobs[i] = map[string]any{"digest": b.Digest, "size": b.Size}
		}
		m["blobs"] = blobs
	}
	if e.Target != nil {
		m["target"] = *e.Target
	}
	return json.Marshal(m)
}

// Encode validates m and returns its canonical bytes. The manifest's blob id
// is Digest of those bytes.
func (m *Manifest) Encode() ([]byte, error) {
	if err := m.Validate(); err != nil {
		return nil, err
	}
	b, err := Marshal(m)
	if err != nil {
		return nil, err
	}
	if len(b) > ManifestMaxBytes {
		return nil, fmt.Errorf("manifest: %d bytes, over the %d limit", len(b), ManifestMaxBytes)
	}
	return b, nil
}

// ParseManifest checks that b is a canonical, valid manifest and decodes it.
// Unknown fields are allowed and ignored (docs/protocol.md, section 10).
func ParseManifest(b []byte) (*Manifest, error) {
	if len(b) > ManifestMaxBytes {
		return nil, fmt.Errorf("manifest: %d bytes, over the %d limit", len(b), ManifestMaxBytes)
	}
	if err := CheckCanonical(b); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	g, _ := decode(b) // cannot fail after CheckCanonical
	if err := checkKeys(g, knownKeys); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	var m Manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return nil, fmt.Errorf("manifest: %w", err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}

// Validate checks every rule of docs/protocol.md, section 5.
func (m *Manifest) Validate() error {
	fail := func(format string, a ...any) error { return fmt.Errorf("manifest: "+format, a...) }
	if m.SchemaVersion != 1 {
		return fail("schemaVersion %d, want 1", m.SchemaVersion)
	}
	if m.MediaType != ManifestMediaType {
		return fail("mediaType %q, want %q", m.MediaType, ManifestMediaType)
	}
	if m.Chunker != chunk.ID {
		return fail("unknown chunker %q", m.Chunker)
	}
	if !isCanonicalTime(m.Created) {
		return fail("created %q is not a canonical UTC time", m.Created)
	}
	for _, s := range []string{m.Client.Name, m.Client.Version} {
		if s == "" || len(s) > ClientFieldMax || !utf8.ValidString(s) {
			return fail("client name and version must be 1 to %d bytes of UTF-8", ClientFieldMax)
		}
	}
	if len(m.Labels) > LabelsMax {
		return fail("%d labels, at most %d", len(m.Labels), LabelsMax)
	}
	for k, v := range m.Labels {
		if !ValidSourceName(k) || len(v) > LabelMaxBytes || !utf8.ValidString(v) {
			return fail("bad label %q", k)
		}
	}

	if len(m.Sources) == 0 {
		return fail("no sources")
	}
	kinds := map[string]string{}
	for i, s := range m.Sources {
		if !ValidSourceName(s.Name) || !ValidSourceName(s.Kind) {
			return fail("bad source %q (kind %q)", s.Name, s.Kind)
		}
		if i > 0 && s.Name <= m.Sources[i-1].Name {
			return fail("sources must be sorted by name, without repeats")
		}
		kinds[s.Name] = s.Kind
	}

	if m.Entries == nil {
		return fail("no entries field (an empty snapshot has \"entries\":[])")
	}
	if len(m.Entries) > ManifestMaxEntries {
		return fail("%d entries, at most %d", len(m.Entries), ManifestMaxEntries)
	}
	perSource := map[string]int{}
	for i, e := range m.Entries {
		if i > 0 && e.Path <= m.Entries[i-1].Path {
			return fail("entries must be sorted by path (bytewise), without repeats: %q", e.Path)
		}
		if err := validPath(e.Path); err != nil {
			return fail("%q: %v", e.Path, err)
		}
		src, rest, _ := strings.Cut(e.Path, "/")
		kind, ok := kinds[src]
		if !ok {
			return fail("%q: no source named %q", e.Path, src)
		}
		perSource[src]++
		switch {
		case rest == "" && (kind != "folder" || e.Type != "dir"):
			return fail("%q: only a folder source has a root entry, and it is a dir", e.Path)
		case kind != "folder" && (strings.Contains(rest, "/") || e.Type != "file"):
			return fail("%q: a %s source holds one file, <source>/<name>", e.Path, kind)
		case kind != "folder" && perSource[src] > 1:
			return fail("%q: a %s source holds one file", e.Path, kind)
		}
		if err := validEntry(e); err != nil {
			return fail("%q: %v", e.Path, err)
		}
	}
	// Every ancestor of an entry is a dir entry or absent: nothing lives
	// under a file or a symlink (a restore would write through the link).
	types := make(map[string]string, len(m.Entries))
	for _, e := range m.Entries {
		types[e.Path] = e.Type
	}
	for _, e := range m.Entries {
		for p := e.Path; ; {
			i := strings.LastIndexByte(p, '/')
			if i < 0 {
				break
			}
			p = p[:i]
			if t, ok := types[p]; ok && t != "dir" {
				return fail("%q is under %q, which is a %s", e.Path, p, t)
			}
		}
	}
	return nil
}

// knownKeys are the field names of a v1 manifest. encoding/json matches keys
// without regard to case, so a key that differs from one of these only in case
// is refused: it would mean one thing to Go and another to JavaScript.
var knownKeys = []string{"schemaVersion", "mediaType", "chunker", "created", "client", "labels", "sources",
	"entries", "name", "version", "kind", "path", "type", "mode", "mtime", "size", "blobs", "target", "digest"}

func checkKeys(v any, known []string) error {
	switch v := v.(type) {
	case map[string]any:
		for k, e := range v {
			for _, kk := range known {
				if k != kk && strings.EqualFold(k, kk) {
					return fmt.Errorf("key %q differs from %q only in case", k, kk)
				}
			}
			if err := checkKeys(e, known); err != nil {
				return err
			}
		}
	case []any:
		for _, e := range v {
			if err := checkKeys(e, known); err != nil {
				return err
			}
		}
	}
	return nil
}

// ValidPath says why p cannot be an entry's path, or nil (section 5.4).
func ValidPath(p string) error { return validPath(p) }

func validPath(p string) error {
	if p == "" || len(p) > PathMaxBytes || !utf8.ValidString(p) || strings.ContainsRune(p, 0) {
		return errors.New("path must be 1 to 4096 bytes of UTF-8 without NUL")
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == "" || seg == "." || seg == ".." || len(seg) > SegmentMaxBytes {
			return errors.New("path segments must be 1 to 255 bytes, not . or ..")
		}
	}
	return nil
}

func validEntry(e Entry) error {
	if e.Mode != nil && *e.Mode > 0o7777 {
		return fmt.Errorf("mode %o has bits beyond 07777", *e.Mode)
	}
	if e.Mtime != nil && !isCanonicalTime(*e.Mtime) {
		return fmt.Errorf("mtime %q is not a canonical UTC time", *e.Mtime)
	}
	switch e.Type {
	case "file":
		if e.Size == nil || e.Blobs == nil || e.Target != nil {
			return errors.New("a file has size and blobs, and no target")
		}
		var sum int64
		for _, b := range e.Blobs {
			if !ValidDigest(b.Digest) {
				return fmt.Errorf("bad digest %q", b.Digest)
			}
			if b.Size < 1 || b.Size > chunk.MaxSize {
				return fmt.Errorf("blob size %d outside 1..%d", b.Size, chunk.MaxSize)
			}
			sum += b.Size
		}
		if sum != *e.Size || sum > MaxSafeInt {
			return fmt.Errorf("blob sizes add up to %d, size says %d", sum, *e.Size)
		}
	case "dir":
		if e.Size != nil || e.Blobs != nil || e.Target != nil {
			return errors.New("a dir has no size, blobs or target")
		}
	case "symlink":
		if e.Size != nil || e.Blobs != nil {
			return errors.New("a symlink has no size or blobs")
		}
		if e.Target == nil || *e.Target == "" || len(*e.Target) > PathMaxBytes || !utf8.ValidString(*e.Target) ||
			strings.ContainsRune(*e.Target, 0) {
			return errors.New("a symlink target is 1 to 4096 bytes of UTF-8 without NUL")
		}
	default:
		return fmt.Errorf("unknown type %q", e.Type)
	}
	return nil
}

// Stats returns what a receipt counts: file entries, their total size, and
// the distinct blobs they use.
func (m *Manifest) Stats() (files int, bytes int64, blobs []string) {
	seen := map[string]bool{}
	for _, e := range m.Entries {
		if e.Type != "file" {
			continue
		}
		files++
		bytes += *e.Size
		for _, b := range e.Blobs {
			if !seen[b.Digest] {
				seen[b.Digest] = true
				blobs = append(blobs, b.Digest)
			}
		}
	}
	return files, bytes, blobs
}
