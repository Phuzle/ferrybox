package pull

import (
	"archive/tar"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"

	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// A server's tar archive is hostile input: it is only ever read as a list of
// names and contents for a manifest. Nothing is written under its names, a
// link is kept as text, and what it can make this process hold is limited.

// listing collects a snapshot's entries.
type listing struct {
	entries []protocol.Entry
	at      map[string]int // path to index in entries
	size    int64          // the least the manifest will take
	warn    func(string)
}

var errTooMany = failure(CodeConfig, "there are too many files for one backup (at most %d); split them over jobs", protocol.ManifestMaxEntries)

// add takes one entry whose path has been checked.
func (l *listing) add(e protocol.Entry) error {
	if l.at == nil {
		l.at = map[string]int{}
	}
	if _, ok := l.at[e.Path]; ok {
		l.warn(fmt.Sprintf("%s: it came twice; the first one is kept", e.Path))
		return nil
	}
	l.size += int64(len(e.Path)) + 30
	if l.size > protocol.ManifestMaxBytes || len(l.entries) >= protocol.ManifestMaxEntries {
		return errTooMany
	}
	l.at[e.Path] = len(l.entries)
	l.entries = append(l.entries, e)
	return nil
}

// blob counts one more blob of a file against the manifest's size.
func (l *listing) blob() error {
	if l.size += 95; l.size > protocol.ManifestMaxBytes {
		return failure(CodeConfig, "the files are too large for one backup's list of blobs; split them over jobs")
	}
	return nil
}

// tarName is an archive member's name within its source: "" for the folder
// itself.
func tarName(name string) (string, error) {
	if strings.HasPrefix(name, "/") {
		return "", errors.New("its name is not in the folder")
	}
	var segs []string
	for _, s := range strings.Split(name, "/") {
		switch s {
		case "", ".":
		case "..":
			return "", errors.New("its name is not in the folder")
		default:
			segs = append(segs, s)
		}
	}
	return strings.Join(segs, "/"), nil
}

// A storeFunc keeps a stream's content and says of which blobs it is made.
type storeFunc func(io.Reader, *listing) ([]protocol.BlobRef, int64, error)

func tarMeta(h *tar.Header, e *protocol.Entry) {
	mode := uint32(h.Mode & 0o7777)
	e.Mode = &mode
	if y := h.ModTime.UTC().Year(); !h.ModTime.IsZero() && y >= 1 && y <= 9999 {
		t := protocol.FormatTime(h.ModTime)
		e.Mtime = &t
	}
}

func isSparse(h *tar.Header) bool {
	if h.Typeflag == tar.TypeGNUSparse {
		return true
	}
	for k := range h.PAXRecords {
		if strings.HasPrefix(k, "GNU.sparse.") {
			return true
		}
	}
	return false
}

// readFolder adds the tar archive of a folder as source name.
func readFolder(r io.Reader, name string, l *listing, store storeFunc) error {
	tr := tar.NewReader(r)
	root := false
	for n := 0; ; n++ {
		h, err := tr.Next()
		if err == io.EOF {
			if !root {
				return failure(CodeConfig, "source %s: the folder could not be read", name)
			}
			return nil
		}
		if err != nil {
			return fmt.Errorf("source %s: the archive of the folder is damaged: %w", name, err)
		}
		if n > protocol.ManifestMaxEntries {
			return errTooMany // skipped ones count too
		}
		skip := func(why string) {
			l.warn(fmt.Sprintf("%s: %s: not backed up: %s", name, h.Name, why))
		}
		rel, err := tarName(h.Name)
		if err != nil {
			skip(err.Error())
			continue
		}
		e := protocol.Entry{Path: name}
		if rel != "" {
			e.Path += "/" + rel
		}
		if err := protocol.ValidPath(e.Path); err != nil {
			skip(err.Error())
			continue
		}
		if rel == "" {
			if h.Typeflag != tar.TypeDir {
				return failure(CodeConfig, "source %s: it is not a folder", name)
			}
			root = true
		}
		tarMeta(h, &e)
		switch h.Typeflag {
		case tar.TypeDir:
			e.Type = "dir"
		case tar.TypeSymlink:
			e.Type = "symlink"
			target := h.Linkname
			e.Target = &target
			if target == "" || len(target) > protocol.PathMaxBytes || !utf8.ValidString(target) || strings.ContainsRune(target, 0) {
				skip("its target is not text a backup can hold")
				continue
			}
			l.size += int64(len(target))
		case tar.TypeLink: // another name of a file that came before
			first, err := tarName(h.Linkname)
			i, ok := l.at[name+"/"+first]
			if err != nil || !ok || l.entries[i].Type != "file" {
				skip("it is another name of a file that is not in the folder")
				continue
			}
			e.Type, e.Size, e.Blobs = "file", l.entries[i].Size, l.entries[i].Blobs
			for range e.Blobs {
				if err := l.blob(); err != nil {
					return err
				}
			}
		case tar.TypeReg, tar.TypeGNUSparse:
			// A few bytes can claim a hole of exabytes. The tar programs
			// ferrybox runs are told to write files out in full.
			if isSparse(h) {
				return failure(CodeClient, "source %s: the server sent a sparse file, which is not taken", name)
			}
			if _, ok := l.at[e.Path]; ok {
				skip("it came twice; the first one is kept")
				continue
			}
			e.Type = "file"
			blobs, size, err := store(tr, l)
			if err != nil {
				return err
			}
			e.Blobs, e.Size = blobs, &size
		default:
			skip("it is not a file, folder or symbolic link")
			continue
		}
		if err := l.add(e); err != nil {
			return err
		}
	}
}

// readFile adds the tar archive of one file as source name. The file is
// called what the job calls it, whatever the archive says.
func readFile(r io.Reader, name, file string, l *listing, store storeFunc) error {
	tr := tar.NewReader(r)
	h, err := tr.Next()
	if err == io.EOF {
		return failure(CodeConfig, "source %s: the file could not be read", name)
	}
	if err != nil {
		return fmt.Errorf("source %s: the archive of the file is damaged: %w", name, err)
	}
	if h.Typeflag != tar.TypeReg || isSparse(h) {
		return failure(CodeConfig, "source %s: it is not a plain file", name)
	}
	e := protocol.Entry{Path: name + "/" + file, Type: "file"}
	tarMeta(h, &e)
	blobs, size, err := store(tr, l)
	if err != nil {
		return err
	}
	e.Blobs, e.Size = blobs, &size
	if err := l.add(e); err != nil {
		return err
	}
	if _, err := tr.Next(); err != io.EOF {
		if err == nil {
			err = errors.New("it holds more than the file")
		}
		return fmt.Errorf("source %s: the archive of the file is damaged: %w", name, err)
	}
	return nil
}

// readStream adds a source that is one stream.
func readStream(r io.Reader, name, file string, l *listing, store storeFunc) error {
	blobs, size, err := store(r, l)
	if err != nil {
		return err
	}
	return l.add(protocol.Entry{Path: name + "/" + file, Type: "file", Size: &size, Blobs: blobs})
}

// checkArchive looks at the start of a source's archive.
func checkArchive(r io.Reader, kind string) error {
	h, err := tar.NewReader(r).Next()
	if err == io.EOF {
		return failure(CodeConfig, "it could not be read")
	}
	if err != nil {
		return err
	}
	if kind == "folder" && h.Typeflag != tar.TypeDir {
		return failure(CodeConfig, "it is not a folder")
	}
	if kind == "file" && h.Typeflag != tar.TypeReg {
		return failure(CodeConfig, "it is not a plain file")
	}
	return errEnough
}
