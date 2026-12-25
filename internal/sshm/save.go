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
// Other ferrybox processes wait (a lock in ~/.ssh/ferrybox) while it checks
// and writes. On success c is reloaded.
func (c *Config) SaveFerrybox(f *File) error {
	err := c.locked(func() error { return c.saveFerryboxLocked(f) })
	if err != nil {
		return err
	}
	return c.reload()
}

// SaveFerryboxBackup is SaveFerrybox after copying the file as it was into
// ~/.ssh/ferrybox/backups: for a change that the user did not write out
// themselves. It returns the copy's path ("" if there was no file).
func (c *Config) SaveFerryboxBackup(f *File, now time.Time) (backup string, err error) {
	err = c.locked(func() error {
		u, err := c.openUserFile(c.Paths.FerryboxConfig(), c.Ferrybox)
		if err != nil {
			return err
		}
		if backup, err = u.backup(now); err != nil {
			return err
		}
		return c.saveFerryboxLocked(f)
	})
	if err != nil {
		return backup, err
	}
	return backup, c.reload()
}

// lockWait is how long a writer waits for another ferrybox process (the
// daemon, another CLI) to finish its edit.
var lockWait = 10 * time.Second

// locked runs fn holding ~/.ssh/ferrybox/.lock, making the folder (0700,
// and ~/.ssh if missing) first.
func (c *Config) locked(fn func() error) error {
	if err := c.ensureFerryboxDir(); err != nil {
		return err
	}
	unlock, err := lockFile(filepath.Join(c.Paths.FerryboxDir(), ".lock"))
	if err != nil {
		return err
	}
	defer unlock()
	return fn()
}

func (c *Config) ensureFerryboxDir() error {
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
	return nil
}

func (c *Config) saveFerryboxLocked(f *File) error {
	path := c.Paths.FerryboxConfig()
	if fi, err := os.Lstat(path); err == nil && !fi.Mode().IsRegular() {
		return fmt.Errorf("ssh config: %s is not a plain file; ferrybox will not replace it", path)
	}
	if err := c.unchanged(path, c.Ferrybox); err != nil {
		return err
	}
	return writeAtomic(path, f.Bytes(), 0o600)
}

// unchanged checks that path on disk still reads as was (nil: missing).
func (c *Config) unchanged(path string, was *File) error {
	data, err := readConfigFile(path)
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

	home, backups string
}

// openUserFile reads path for an edit, once, and checks that what it read
// is still what was came from (the edit is applied to these same bytes).
// Call it holding the lock.
func (c *Config) openUserFile(path string, was *File) (*userFile, error) {
	u := &userFile{path: path, real: path, mode: 0o600, home: c.Paths.Home, backups: c.Paths.BackupDir()}
	li, err := os.Lstat(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		if was != nil && len(was.Lines) > 0 {
			return nil, fmt.Errorf("%s: %w", path, ErrChanged)
		}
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
	u.mode = fi.Mode().Perm()
	if u.data, err = readConfigFile(u.real); err != nil {
		return nil, fmt.Errorf("ssh config: %w", err)
	}
	now, err := Parse(path, u.data)
	if err != nil {
		return nil, err
	}
	var lines []string
	if was != nil {
		lines = was.Lines
	}
	if !slices.Equal(now.Lines, lines) {
		return nil, fmt.Errorf("%s: %w", path, ErrChanged)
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

// backup copies the file into ~/.ssh/ferrybox/backups (0700) as
// <path from home, / as _>-<time> (0600) and returns that path. Backups do
// not go next to the file: that may be a symlink into a dotfiles repo. A
// missing file has no backup ("").
func (u *userFile) backup(now time.Time) (string, error) {
	if u.data == nil {
		return "", nil
	}
	if err := os.Mkdir(u.backups, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("ssh config: backup: %w", err)
	}
	if _, err := fsperm.PrivateDir(u.backups); err != nil {
		return "", fmt.Errorf("ssh config: backup: %w", err)
	}
	rel, err := filepath.Rel(u.home, u.path)
	if err != nil || strings.HasPrefix(rel, "..") {
		rel = u.path
	}
	label := strings.TrimLeft(strings.ReplaceAll(filepath.ToSlash(rel), "/", "_"), "._")
	base := filepath.Join(u.backups, label+"-"+now.UTC().Format("20060102T150405Z"))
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
