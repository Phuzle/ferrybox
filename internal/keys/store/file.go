package store

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// File stores each secret as a 0600 file named by its id in a 0700 folder.
// Secrets are NOT encrypted: anyone who can read the folder as this user, or
// as root, can read them. It is the fallback where there is no Keychain.
type File struct {
	dir string
}

// NewFile opens (and creates) a file store in dir. It makes dir 0700 and
// refuses a dir owned by someone else.
func NewFile(dir string) (*File, error) {
	if dir == "" {
		return nil, errors.New("file store: no folder given")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("file store: %w", err)
	}
	if err := checkOwner(dir); err != nil {
		return nil, err
	}
	if err := os.Chmod(dir, 0o700); err != nil {
		return nil, fmt.Errorf("file store: %w", err)
	}
	s := &File{dir: dir}
	s.removeStaleTemps()
	return s, nil
}

// tmpPrefix starts the names of files being written. It can never be an id.
const tmpPrefix = ".tmp-"

// removeStaleTemps deletes temporary files a crashed Put left behind. Only
// files over an hour old go, so a Put running in another process is safe.
func (s *File) removeStaleTemps() {
	des, err := os.ReadDir(s.dir)
	if err != nil {
		return
	}
	for _, de := range des {
		if !strings.HasPrefix(de.Name(), tmpPrefix) || !de.Type().IsRegular() {
			continue
		}
		if fi, err := de.Info(); err == nil && time.Since(fi.ModTime()) > time.Hour {
			os.Remove(filepath.Join(s.dir, de.Name()))
		}
	}
}

// Dir returns the folder the secrets are in.
func (s *File) Dir() string { return s.dir }

// Put implements Store. It writes a temporary file, syncs it, and hard-links
// it to the id's name, which fails if that name exists: the secret appears
// whole or not at all, and nothing existing is ever overwritten.
func (s *File) Put(id string, secret []byte) error {
	if err := checkPut(id, secret); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, tmpPrefix+"*") // 0600
	if err != nil {
		return fmt.Errorf("file store: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err = tmp.Write(secret); err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Link(tmp.Name(), s.path(id))
	}
	if errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("%w: %s", ErrExists, id)
	}
	if err != nil {
		return fmt.Errorf("file store: %w", err)
	}
	return syncDir(s.dir)
}

// Get implements Store.
func (s *File) Get(id string) ([]byte, error) {
	if err := checkID(id); err != nil {
		return nil, err
	}
	f, err := s.open(id, os.O_RDONLY)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	b, err := io.ReadAll(io.LimitReader(f, MaxSecretSize+1))
	if err != nil {
		return nil, fmt.Errorf("file store: %w", err)
	}
	if len(b) > MaxSecretSize {
		Wipe(b)
		return nil, fmt.Errorf("%w: %s holds more than %d bytes", ErrTooLarge, id, MaxSecretSize)
	}
	return b, nil
}

// Delete implements Store. It overwrites the file with zeros before removing
// it (a best effort: SSDs and copy-on-write file systems may keep old blocks).
func (s *File) Delete(id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	f, err := s.open(id, os.O_WRONLY)
	if err != nil {
		return err
	}
	if fi, err := f.Stat(); err == nil {
		_, _ = f.Write(make([]byte, fi.Size()))
		_ = f.Sync()
	}
	f.Close()
	err = os.Remove(s.path(id))
	if errors.Is(err, fs.ErrNotExist) {
		return fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if err != nil {
		return fmt.Errorf("file store: %w", err)
	}
	return syncDir(s.dir)
}

// List implements Store. Files whose names are not valid ids are skipped.
func (s *File) List() ([]string, error) {
	des, err := os.ReadDir(s.dir)
	if err != nil {
		return nil, fmt.Errorf("file store: %w", err)
	}
	var ids []string
	for _, de := range des {
		if de.Type().IsRegular() && ValidID(de.Name()) {
			ids = append(ids, de.Name())
		}
	}
	slices.Sort(ids)
	return ids, nil
}

// Backend implements Store.
func (s *File) Backend() string { return "file" }

// Encrypted implements Store: file secrets are plain bytes on disk.
func (s *File) Encrypted() bool { return false }

func (s *File) path(id string) string { return filepath.Join(s.dir, id) }

// open opens the id's file without following a symlink, and refuses anything
// but a regular file.
func (s *File) open(id string, flag int) (*os.File, error) {
	f, err := os.OpenFile(s.path(id), flag|oNoFollow, 0)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("file store: %s: %w (a symlink is refused)", id, err)
	}
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		f.Close()
		return nil, fmt.Errorf("file store: %s is not a regular file", id)
	}
	return f, nil
}

func syncDir(dir string) error {
	d, err := os.Open(dir)
	if err != nil {
		return fmt.Errorf("file store: %w", err)
	}
	defer d.Close()
	if err := d.Sync(); err != nil {
		return fmt.Errorf("file store: %w", err)
	}
	return nil
}
