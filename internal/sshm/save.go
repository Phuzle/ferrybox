package sshm

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/fsperm"
)

// SaveFerrybox writes f as ferrybox's file, ~/.ssh/ferrybox/config: the
// folder 0700, the file 0600, replaced in one rename. If the file on disk is
// no longer what c read, nothing is written and the error is ErrChanged.
// On success c is reloaded.
func (c *Config) SaveFerrybox(f *File) error {
	path := c.Paths.FerryboxConfig()
	if err := c.unchanged(path, c.Ferrybox); err != nil {
		return err
	}
	sshDir := filepath.Dir(c.Paths.FerryboxDir())
	if _, err := os.Lstat(sshDir); errors.Is(err, fs.ErrNotExist) {
		if err := os.Mkdir(sshDir, 0o700); err != nil {
			return fmt.Errorf("ssh config: %w", err)
		}
	}
	if err := os.Mkdir(c.Paths.FerryboxDir(), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("ssh config: %w", err)
	}
	if _, err := fsperm.PrivateDir(c.Paths.FerryboxDir()); err != nil {
		return fmt.Errorf("ssh config: %w", err)
	}
	if fi, err := os.Lstat(path); err == nil && !fi.Mode().IsRegular() {
		return fmt.Errorf("ssh config: %s is not a plain file; ferrybox will not replace it", path)
	}
	if err := writeAtomic(path, f.Bytes(), 0o600); err != nil {
		return err
	}
	return c.reload()
}

// unchanged checks that path on disk still reads as was (nil: missing).
func (c *Config) unchanged(path string, was *File) error {
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		data, err = nil, nil
	}
	if err != nil {
		return fmt.Errorf("ssh config: %w", err)
	}
	now, err := Parse(path, data)
	if err != nil {
		return err
	}
	var lines []string
	if was != nil {
		lines = was.Lines
	}
	if !slices.Equal(now.Lines, lines) {
		return fmt.Errorf("%s: %w", path, ErrChanged)
	}
	return nil
}

// reload reads everything again into c.
func (c *Config) reload() error {
	n, err := Load(c.Paths)
	if err != nil {
		return err
	}
	*c = *n
	return nil
}

// writeAtomic replaces path with data: a temp file in the same folder,
// synced, then renamed over it.
func writeAtomic(path string, data []byte, perm fs.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("ssh config: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		return fmt.Errorf("ssh config: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("ssh config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("ssh config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("ssh config: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("ssh config: %w", err)
	}
	ok = true
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

// userFile is one of the user's files, about to be edited.
type userFile struct {
	path string // as ssh reads it (may be a symlink)
	real string // the file to write: symlinks followed, so a dotfiles link stays a link
	data []byte // nil: the file does not exist
	mode fs.FileMode
}

// openUserFile reads path for an edit, checking that it still reads as was.
func (c *Config) openUserFile(path string, was *File) (*userFile, error) {
	if err := c.unchanged(path, was); err != nil {
		return nil, err
	}
	u := &userFile{path: path, real: path, mode: 0o600}
	li, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return u, nil
	case err != nil:
		return nil, fmt.Errorf("ssh config: %w", err)
	}
	if li.Mode()&fs.ModeSymlink != 0 {
		if u.real, err = filepath.EvalSymlinks(path); err != nil {
			return nil, fmt.Errorf("ssh config: %w", err)
		}
	}
	fi, err := os.Stat(u.real)
	if err != nil {
		return nil, fmt.Errorf("ssh config: %w", err)
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("ssh config: %s is not a plain file", path)
	}
	u.mode = fi.Mode().Perm()
	if u.data, err = os.ReadFile(u.real); err != nil {
		return nil, fmt.Errorf("ssh config: %w", err)
	}
	return u, nil
}

// newline is the file's line ending.
func (u *userFile) newline() string {
	if bytes.Contains(u.data, []byte("\r\n")) {
		return "\r\n"
	}
	return "\n"
}

// backup copies the file next to itself as <name>.ferrybox-backup-<time>
// (0600) and returns that path. A missing file has no backup ("").
func (u *userFile) backup(now time.Time) (string, error) {
	if u.data == nil {
		return "", nil
	}
	base := u.real + ".ferrybox-backup-" + now.UTC().Format("20060102T150405Z")
	for i := 1; ; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		f, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) && i < 100 {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("ssh config: backup: %w", err)
		}
		_, err = f.Write(u.data)
		if err == nil {
			err = f.Sync()
		}
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(name)
			return "", fmt.Errorf("ssh config: backup: %w", err)
		}
		return name, nil
	}
}

// write replaces the file with data, keeping its permissions. A new file is
// 0600, in ~/.ssh (made 0700 if missing).
func (u *userFile) write(data []byte) error {
	if u.data == nil {
		if err := os.MkdirAll(filepath.Dir(u.real), 0o700); err != nil {
			return fmt.Errorf("ssh config: %w", err)
		}
	}
	return writeAtomic(u.real, data, u.mode)
}

// splitKeepEnds splits data into lines without their endings, the way Parse
// numbers them.
func splitKeepEnds(data []byte) []string {
	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	text = strings.TrimSuffix(text, "\n")
	if text == "" {
		return nil
	}
	return strings.Split(text, "\n")
}
