// Package restore reads a committed snapshot back: it verifies the receipt
// and the manifest, then writes the files into a folder or a tar stream,
// treating the manifest as hostile (docs/protocol.md, section 13). It also
// verifies snapshots and compares two of them.
package restore

import (
	"context"
	"crypto/ed25519"
	"errors"
	"fmt"
	"strings"

	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// A Source serves snapshots and blobs: the daemon's store on this machine,
// or (later) a push URL.
type Source interface {
	// Snapshot returns a snapshot's signed receipt body (section 7.11).
	// tag may be "latest".
	Snapshot(ctx context.Context, tenant, job, tag string) ([]byte, error)
	// Blob returns a blob's content. The caller checks it.
	Blob(ctx context.Context, tenant, digest string) ([]byte, error)
}

// Ref names a snapshot: tenant/job@tag, where the tag may be "latest".
type Ref struct {
	Tenant, Job, Tag string
}

func (r Ref) String() string { return r.Tenant + "/" + r.Job + "@" + r.Tag }

// ParseRef reads "tenant/job@tag" or "tenant/job" (the latest snapshot).
func ParseRef(s string) (Ref, error) {
	tj, tag, hasTag := strings.Cut(s, "@")
	tenant, job, ok := strings.Cut(tj, "/")
	if !hasTag {
		tag = "latest"
	}
	switch {
	case !ok || !protocol.ValidName(tenant) || !protocol.ValidName(job):
		return Ref{}, fmt.Errorf("%q: a snapshot is <tenant>/<job>@<tag> or <tenant>/<job> for the latest", s)
	case tag != "latest" && !protocol.ValidTag(tag):
		return Ref{}, fmt.Errorf("%q: %q is not a tag", s, tag)
	}
	return Ref{tenant, job, tag}, nil
}

// A Snapshot is an opened snapshot: its receipt verified, its manifest
// checked.
type Snapshot struct {
	Ref      Ref // Tag is the real tag, also when "latest" was asked for
	Receipt  *protocol.Receipt
	Manifest *protocol.Manifest
	src      Source
}

// Open fetches a snapshot and checks it as section 7.11 orders a client to:
// the receipt is verified for the tenant and job (and the tag, unless
// "latest") with the trusted keys; the manifest blob must hash to the id the
// receipt names, be valid (section 5.4), and give the receipt's counts.
func Open(ctx context.Context, src Source, ref Ref, trusted []ed25519.PublicKey) (*Snapshot, error) {
	if len(trusted) == 0 {
		return nil, errors.New("no trusted receipt keys")
	}
	body, err := src.Snapshot(ctx, ref.Tenant, ref.Job, ref.Tag)
	if err != nil {
		return nil, err
	}
	want := protocol.Expect{Tenant: ref.Tenant, Job: ref.Job}
	if ref.Tag != "latest" {
		want.Tag = ref.Tag
	}
	r, err := protocol.VerifyReceipt(body, want, trusted...)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ref, err)
	}
	mb, err := src.Blob(ctx, ref.Tenant, r.Manifest)
	if err != nil {
		return nil, fmt.Errorf("%s: manifest: %w", ref, err)
	}
	if protocol.Digest(mb) != r.Manifest {
		return nil, fmt.Errorf("%s: the manifest does not hash to %s", ref, r.Manifest)
	}
	m, err := protocol.ParseManifest(mb)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", ref, err)
	}
	files, bytes, blobs := m.Stats()
	if int64(files) != r.Files || bytes != r.Bytes || int64(len(blobs)) != r.Blobs {
		return nil, fmt.Errorf("%s: the manifest has %d files, %d bytes and %d blobs; the receipt says %d, %d and %d",
			ref, files, bytes, len(blobs), r.Files, r.Bytes, r.Blobs)
	}
	return &Snapshot{Ref: Ref{ref.Tenant, ref.Job, r.Tag}, Receipt: r, Manifest: m, src: src}, nil
}

// ErrDamaged: a blob is not what the manifest says.
var ErrDamaged = errors.New("damaged")

// blob fetches one blob and checks its size and id (section 2.3).
func (s *Snapshot) blob(ctx context.Context, b protocol.BlobRef) ([]byte, error) {
	data, err := s.src.Blob(ctx, s.Ref.Tenant, b.Digest)
	if err != nil {
		return nil, err
	}
	if int64(len(data)) != b.Size || protocol.Digest(data) != b.Digest {
		return nil, fmt.Errorf("blob %s is %w: it does not hash to its id or has the wrong size", b.Digest, ErrDamaged)
	}
	return data, nil
}

// A Problem is an entry that was not restored or a blob that did not verify.
type Problem struct {
	Path   string `json:"path,omitempty"`
	Blob   string `json:"blob,omitempty"`
	Reason string `json:"reason"`
	// Err is what Reason puts in words.
	Err error `json:"-"`
	// Skipped counts the entries under Path that were skipped with it.
	Skipped int `json:"skipped,omitempty"`
}

func (p Problem) String() string {
	what := p.Path
	if what == "" {
		what = p.Blob
	}
	s := what + ": " + p.Reason
	if p.Skipped > 0 {
		s += fmt.Sprintf(" (%d entries under it skipped)", p.Skipped)
	}
	return s
}

// Result says what a restore or verify did.
type Result struct {
	Files    int       `json:"files"`
	Dirs     int       `json:"dirs"`
	Symlinks int       `json:"symlinks"`
	Bytes    int64     `json:"bytes"`
	Blobs    int       `json:"blobs,omitempty"` // verify: blobs checked
	SetIDs   int       `json:"setids,omitempty"`
	Problems []Problem `json:"problems,omitempty"`
}

// Verify fetches every blob the snapshot uses and checks it.
func (s *Snapshot) Verify(ctx context.Context) (*Result, error) {
	res := &Result{}
	seen := map[string]bool{}
	for _, e := range s.Manifest.Entries {
		switch e.Type {
		case "dir":
			res.Dirs++
			continue
		case "symlink":
			res.Symlinks++
			continue
		}
		res.Files++
		res.Bytes += *e.Size
		for _, b := range e.Blobs {
			if seen[b.Digest] {
				continue
			}
			seen[b.Digest] = true
			if err := ctx.Err(); err != nil {
				return res, err
			}
			res.Blobs++
			if _, err := s.blob(ctx, b); err != nil {
				res.Problems = append(res.Problems, Problem{Path: e.Path, Blob: b.Digest, Reason: err.Error(), Err: err})
			}
		}
	}
	return res, nil
}
