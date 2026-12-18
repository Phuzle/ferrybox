package restore

import (
	"archive/tar"
	"context"
	"fmt"
	"io"
	"os"
	"time"

	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// ToTar writes the snapshot as a tar stream (PAX format) to w. A tar keeps
// every name, so nothing collides: this is the way to restore names the
// destination's file system cannot hold (section 13). Folders the manifest
// leaves out get an entry of their own (0755). setuid and setgid are
// dropped unless opt.KeepSetID. A blob that cannot be had stops the stream
// with an error, since a tar cannot skip part of a file.
func (s *Snapshot) ToTar(ctx context.Context, w io.Writer, opt Options) (*Result, error) {
	tw := tar.NewWriter(w)
	res := &Result{}
	now := opt.now().UTC().Truncate(time.Second)
	have := map[string]bool{}
	// Entries are owned by whoever restores, as ToDir's files are: never
	// root (uid 0), which `tar -x` run as root would keep.
	uid, gid := max(os.Getuid(), 0), max(os.Getgid(), 0)
	header := func(e protocol.Entry, typ byte, def uint32) *tar.Header {
		m, dropped := opt.mode(e, def)
		if dropped {
			res.SetIDs++
		}
		h := &tar.Header{Typeflag: typ, Name: e.Path, Mode: int64(m), Uid: uid, Gid: gid, ModTime: now, Format: tar.FormatPAX}
		if e.Mtime != nil {
			h.ModTime, _ = time.Parse(time.RFC3339Nano, *e.Mtime)
		}
		return h
	}
	for _, e := range s.Manifest.Entries {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		for _, d := range parentsOf(e.Path) {
			if have[d] {
				continue
			}
			have[d] = true
			h := header(protocol.Entry{Path: d}, tar.TypeDir, 0o755)
			h.Name += "/"
			if err := tw.WriteHeader(h); err != nil {
				return res, err
			}
			res.Dirs++
		}
		switch e.Type {
		case "dir":
			have[e.Path] = true
			h := header(e, tar.TypeDir, 0o755)
			h.Name += "/"
			if err := tw.WriteHeader(h); err != nil {
				return res, err
			}
			res.Dirs++
		case "symlink":
			h := header(e, tar.TypeSymlink, 0o777)
			h.Linkname = *e.Target
			if err := tw.WriteHeader(h); err != nil {
				return res, err
			}
			res.Symlinks++
		case "file":
			h := header(e, tar.TypeReg, 0o644)
			h.Size = *e.Size
			if err := tw.WriteHeader(h); err != nil {
				return res, err
			}
			for _, b := range e.Blobs {
				data, err := s.blob(ctx, b)
				if err != nil {
					return res, fmt.Errorf("%s: %w", e.Path, err)
				}
				if _, err := tw.Write(data); err != nil {
					return res, err
				}
			}
			res.Files++
			res.Bytes += *e.Size
		}
	}
	return res, tw.Close()
}
