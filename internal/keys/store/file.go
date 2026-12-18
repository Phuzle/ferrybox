package store

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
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
	return &File{dir: dir}, nil
}

// Dir returns the folder the secrets are in.
func (s *File) Dir() string { return s.dir }

// Put implements Store. It writes a temporary file, syncs it and renames it
// into place, so a crash leaves the old secret or the new one, never half.
func (s *File) Put(id string, secret []byte) (err error) {
	if err := checkPut(id, secret); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(s.dir, ".tmp-*") // 0600; never a valid id
	if err != nil {
		return fmt.Errorf("file store: %w", err)
	}
	defer func() {
		if err != nil {
			os.Remove(tmp.Name())
		}
	}()
	if _, err = tmp.Write(secret); err == nil {
		err = tmp.Sync()
	}
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err == nil {
		err = os.Rename(tmp.Name(), s.path(id))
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
	b, err := os.ReadFile(s.path(id))
	if errors.Is(err, fs.ErrNotExist) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, id)
	}
	if err != nil {
		return nil, fmt.Errorf("file store: %w", err)
	}
	if b == nil {
		b = []byte{}
	}
	return b, nil
}

// Delete implements Store. It overwrites the file with zeros before removing
// it (a best effort: SSDs and copy-on-write file systems may keep old blocks).
func (s *File) Delete(id string) error {
	if err := checkID(id); err != nil {
		return err
	}
	p := s.path(id)
	if f, err := os.OpenFile(p, os.O_WRONLY, 0); err == nil {
		if fi, err := f.Stat(); err == nil {
			_, _ = f.Write(make([]byte, fi.Size()))
			_ = f.Sync()
		}
		f.Close()
	}
	err := os.Remove(p)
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
