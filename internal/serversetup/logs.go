package serversetup

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"unicode/utf8"

	"github.com/Phuzle/ferrybox/internal/fsperm"
)

const (
	// maxRunLog is what ferrybox keeps of a run's output. The server keeps
	// all of it.
	maxRunLog = 5 << 20
	// maxLogPart is the most the API answers at once.
	maxLogPart = 64 << 10
)

// logs are the runs' logs in the workspace: setup/<run>/<step>.log.
type logs struct{ dir string }

func (l logs) runDir(run string) string { return filepath.Join(l.dir, run) }
func (l logs) path(run, step string) string {
	return filepath.Join(l.runDir(run), step+".log")
}

func (l logs) prepare(run string) error {
	for _, d := range []string{l.dir, l.runDir(run)} {
		if err := os.Mkdir(d, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return err
		}
		if _, err := fsperm.PrivateDir(d); err != nil {
			return err
		}
	}
	return nil
}

func (l logs) size(run, step string) int64 {
	fi, err := os.Stat(l.path(run, step))
	if err != nil {
		return 0
	}
	return fi.Size()
}

// total is the size of all of a run's logs.
func (l logs) total(run string) int64 {
	var n int64
	entries, _ := os.ReadDir(l.runDir(run))
	for _, e := range entries {
		if fi, err := e.Info(); err == nil {
			n += fi.Size()
		}
	}
	return n
}

// write puts text at offset at of a step's log and returns the new size.
// What was after at (written, but not noted before ferrybox was killed) goes.
func (l logs) write(run, step string, at int64, text string) (int64, error) {
	if err := l.prepare(run); err != nil {
		return at, err
	}
	f, err := os.OpenFile(l.path(run, step), os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return at, err
	}
	defer f.Close()
	at = min(at, l.size(run, step))
	if err := f.Truncate(at); err != nil {
		return at, err
	}
	n, err := f.WriteAt([]byte(text), at)
	return at + int64(n), err
}

// read is a part of a step's log from after on, whole characters only.
func (l logs) read(run, step string, after int64) (text string, next int64, err error) {
	f, err := os.Open(l.path(run, step))
	if errors.Is(err, fs.ErrNotExist) {
		return "", 0, nil
	}
	if err != nil {
		return "", after, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return "", after, err
	}
	if after < 0 || after > fi.Size() {
		return "", after, fmt.Errorf("%w: the log has no byte %d", errBad, after)
	}
	b := make([]byte, min(maxLogPart, fi.Size()-after))
	n, err := f.ReadAt(b, after)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", after, err
	}
	b = b[:n]
	// Not in the middle of a character.
	for i := 1; i < utf8.UTFMax && i <= len(b); i++ {
		if utf8.RuneStart(b[len(b)-i]) {
			if !utf8.FullRune(b[len(b)-i:]) {
				b = b[:len(b)-i]
			}
			break
		}
	}
	t, _ := cleanLog(b, true) // clean already; the file is only a file
	return t, after + int64(len(b)), nil
}

func (l logs) remove(run string) error { return os.RemoveAll(l.runDir(run)) }
