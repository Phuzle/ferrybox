package restore

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// Options change how a snapshot is restored.
type Options struct {
	// KeepSetID keeps setuid and setgid bits; by default they are dropped
	// (section 13). Sticky and permission bits are always kept.
	KeepSetID bool
	// Plain restores the contents only, for a copy that is looked at and
	// deleted: symlinks are not made (they are counted), files are 0600 and
	// folders 0700 whatever their entries say.
	Plain bool
	// MaxDepth and MaxImplied, when not 0, limit how many names a path may
	// have, and how many folders are made that no entry names. What is over
	// them is a Problem with ErrTooDeep or ErrTooManyFolders.
	MaxDepth, MaxImplied int
	// Now is the time for entries without an mtime; zero means time.Now.
	Now time.Time
}

// Reasons of Problems, from Options' limits.
var (
	ErrTooDeep        = errors.New("it is in too many folders")
	ErrTooManyFolders = errors.New("the snapshot has too many folders")
)

func (o Options) now() time.Time {
	if o.Now.IsZero() {
		return time.Now()
	}
	return o.Now
}

// mode returns an entry's mode bits (protocol: mode & 0o7777), or def, and
// whether setuid or setgid was dropped.
func (o Options) mode(e protocol.Entry, def uint32) (uint32, bool) {
	m := def
	if e.Mode != nil {
		m = *e.Mode & 0o7777
	}
	if !o.KeepSetID && m&0o6000 != 0 {
		return m &^ 0o6000, true
	}
	return m, false
}

// fileMode turns unix mode bits into an os.FileMode for Chmod.
func fileMode(m uint32) os.FileMode {
	fm := os.FileMode(m & 0o777)
	if m&0o4000 != 0 {
		fm |= os.ModeSetuid
	}
	if m&0o2000 != 0 {
		fm |= os.ModeSetgid
	}
	if m&0o1000 != 0 {
		fm |= os.ModeSticky
	}
	return fm
}

// ToDir restores the snapshot into dir, which is made if it does not exist.
// As section 13 orders:
//   - every file and folder is created exclusively (O_CREAT|O_EXCL, a
//     mkdir that fails on an existing path), so nothing is overwritten,
//     merged, or written through a symlink;
//   - every folder an entry goes into is one this restore created, and all
//     access goes through an os.Root on dir, so nothing lands outside it;
//   - symlinks are made last, folder modes and times after that;
//   - setuid and setgid are dropped unless opt.KeepSetID.
//
// An entry that cannot be created (an existing name, a case or Unicode
// normalization collision on APFS, a name the file system cannot hold) is
// reported in Result.Problems and skipped with everything under it. A blob
// that cannot be read or does not verify skips its file. The error is for
// failures that stop the whole restore.
func (s *Snapshot) ToDir(ctx context.Context, dir string, opt Options) (*Result, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	w := &dirWriter{s: s, root: root, opt: opt, res: &Result{},
		made: map[string]bool{}, failed: map[string]int{}}
	now := opt.now()
	var links []protocol.Entry
	for _, e := range s.Manifest.Entries {
		if err := ctx.Err(); err != nil {
			return w.res, err
		}
		if opt.MaxDepth > 0 && strings.Count(e.Path, "/") >= opt.MaxDepth {
			w.problem(e.Path, ErrTooDeep)
			if e.Type == "dir" {
				w.failed[e.Path] = 0
			}
			continue
		}
		if ok, err := w.parents(ctx, e.Path); err != nil {
			return w.res, err
		} else if !ok {
			continue
		}
		switch e.Type {
		case "dir":
			w.mkdir(e.Path, &e)
		case "file":
			if err := w.file(ctx, e, now); err != nil {
				return w.res, err
			}
		case "symlink":
			links = append(links, e)
		}
	}
	if opt.Plain {
		w.res.Symlinks = len(links)
		w.flushSkips()
		return w.res, nil
	}
	for _, e := range links {
		if ok, err := w.parents(ctx, e.Path); err != nil {
			return w.res, err
		} else if !ok {
			continue
		}
		if err := root.Symlink(*e.Target, e.Path); err != nil {
			w.problem(e.Path, err)
			continue
		}
		w.res.Symlinks++
	}
	// Folders last, deepest first: their mode may forbid writing into them,
	// and writing into them changes their mtime.
	for i := len(w.dirs) - 1; i >= 0; i-- {
		d := w.dirs[i]
		m := uint32(0o755)
		if d.e != nil {
			var dropped bool
			if m, dropped = opt.mode(*d.e, 0o755); dropped {
				w.res.SetIDs++
			}
		}
		if err := root.Chmod(d.path, fileMode(m)); err != nil {
			w.problem(d.path, err)
			continue
		}
		mt := now
		if d.e != nil && d.e.Mtime != nil {
			mt, _ = time.Parse(time.RFC3339Nano, *d.e.Mtime)
		}
		if err := root.Chtimes(d.path, mt, mt); err != nil {
			w.problem(d.path, err)
		}
	}
	w.flushSkips()
	return w.res, nil
}

type madeDir struct {
	path string
	e    *protocol.Entry // nil for a folder the manifest leaves out
}

type dirWriter struct {
	s    *Snapshot
	root *os.Root
	opt  Options
	res  *Result
	// made holds the folders this restore created; failed the ones it
	// could not, with how many entries under them were skipped.
	made   map[string]bool
	failed map[string]int
	dirs   []madeDir
	// implied counts the folders made that no entry names.
	implied int
}

func (w *dirWriter) problem(p string, err error) {
	w.res.Problems = append(w.res.Problems, Problem{Path: p, Reason: reason(err), Err: err})
}

// reason says why an entry could not be created, in a user's words.
func reason(err error) string {
	switch {
	case errors.Is(err, fs.ErrExist):
		return "something with this name is already there (or a name that differs only in case or Unicode form); not overwritten"
	case errors.Is(err, os.ErrInvalid):
		return "the destination cannot hold this name"
	}
	var pe *fs.PathError
	if errors.As(err, &pe) {
		return pe.Op + ": " + pe.Err.Error()
	}
	var le *os.LinkError
	if errors.As(err, &le) {
		return le.Op + ": " + le.Err.Error()
	}
	return err.Error()
}

// parents makes sure every folder above p was created by this restore,
// creating the ones the manifest leaves out. It reports false, counting a
// skip, when one of them could not be. The error is for a context cancelled:
// a path can name thousands of folders.
func (w *dirWriter) parents(ctx context.Context, p string) (bool, error) {
	if i := strings.LastIndexByte(p, '/'); i < 0 || w.made[p[:i]] {
		return true, nil
	}
	for i := 0; i < len(p); i++ {
		if p[i] != '/' {
			continue
		}
		a := p[:i]
		if w.made[a] {
			continue
		}
		if _, bad := w.failed[a]; bad {
			w.failed[a]++
			return false, nil
		}
		if err := ctx.Err(); err != nil {
			return false, err
		}
		if w.implied++; w.opt.MaxImplied > 0 && w.implied > w.opt.MaxImplied {
			w.problem(a, ErrTooManyFolders)
			w.failed[a] = 1
			return false, nil
		}
		if !w.mkdir(a, nil) {
			w.failed[a]++
			return false, nil
		}
	}
	return true, nil
}

func (w *dirWriter) mkdir(p string, e *protocol.Entry) bool {
	if err := w.root.Mkdir(p, 0o700); err != nil {
		w.problem(p, err)
		w.failed[p] = 0
		return false
	}
	w.made[p] = true
	w.dirs = append(w.dirs, madeDir{p, e})
	w.res.Dirs++
	return true
}

// flushSkips adds the counts of skipped entries to the folders' problems.
func (w *dirWriter) flushSkips() {
	for i, p := range w.res.Problems {
		if n := w.failed[p.Path]; n > 0 {
			w.res.Problems[i].Skipped = n
		}
	}
}

// file writes one file entry. A file whose blobs cannot be had is removed
// (it was created by this restore) and reported; the error is for a context
// cancelled.
func (w *dirWriter) file(ctx context.Context, e protocol.Entry, now time.Time) error {
	f, err := w.root.OpenFile(e.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		w.problem(e.Path, err)
		return nil
	}
	fail := func(err error) error {
		f.Close()
		w.root.Remove(e.Path)
		w.problem(e.Path, err)
		return ctx.Err()
	}
	for _, b := range e.Blobs {
		data, err := w.s.blob(ctx, b)
		if err != nil {
			return fail(err)
		}
		if _, err := f.Write(data); err != nil {
			return fail(err)
		}
	}
	if err := f.Close(); err != nil {
		return fail(err)
	}
	if w.opt.Plain {
		w.res.Files++
		w.res.Bytes += *e.Size
		return nil
	}
	m, dropped := w.opt.mode(e, 0o644)
	if dropped {
		w.res.SetIDs++
	}
	if err := w.root.Chmod(e.Path, fileMode(m)); err != nil {
		w.problem(e.Path, err)
	}
	mt := now
	if e.Mtime != nil {
		mt, _ = time.Parse(time.RFC3339Nano, *e.Mtime)
	}
	if err := w.root.Chtimes(e.Path, mt, mt); err != nil {
		w.problem(e.Path, err)
	}
	w.res.Files++
	w.res.Bytes += *e.Size
	return nil
}

// parentsOf returns the folders above p, top first: "a/b/c" gives a, a/b.
func parentsOf(p string) []string {
	var out []string
	for d := path.Dir(p); d != "." && d != "/"; d = path.Dir(d) {
		out = append(out, d)
	}
	for i, j := 0, len(out)-1; i < j; i, j = i+1, j-1 {
		out[i], out[j] = out[j], out[i]
	}
	return out
}
