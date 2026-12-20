package aws

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Phuzle/ferrybox/internal/fsperm"
	"github.com/Phuzle/ferrybox/internal/ns"
)

// Environment variables the AWS CLI reads for its two files.
const (
	ConfigFileEnv      = "AWS_CONFIG_FILE"
	CredentialsFileEnv = "AWS_SHARED_CREDENTIALS_FILE"
)

// Paths are the AWS files ferrybox reads and writes. Empty Config or
// Credentials mean ~/.aws/config and ~/.aws/credentials under Home.
type Paths struct {
	Home        string
	Config      string
	Credentials string
}

// DefaultPaths is the current user's: $HOME, and $AWS_CONFIG_FILE and
// $AWS_SHARED_CREDENTIALS_FILE when set, as the AWS CLI reads them.
func DefaultPaths() (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, fmt.Errorf("aws config: %w", err)
	}
	p := Paths{Home: home, Config: os.Getenv(ConfigFileEnv), Credentials: os.Getenv(CredentialsFileEnv)}
	p.Config, p.Credentials = expandHome(p.Config, home), expandHome(p.Credentials, home)
	return p, nil
}

func expandHome(path, home string) string {
	if path == "~" || strings.HasPrefix(path, "~/") {
		return filepath.Join(home, path[1:])
	}
	return path
}

// ConfigPath is the config file.
func (p Paths) ConfigPath() string {
	if p.Config != "" {
		return p.Config
	}
	return filepath.Join(p.Home, ".aws", "config")
}

// CredentialsPath is the credentials file.
func (p Paths) CredentialsPath() string {
	if p.Credentials != "" {
		return p.Credentials
	}
	return filepath.Join(p.Home, ".aws", "credentials")
}

// FerryboxDir is ~/.aws/<namespace> (0700): the edit lock, backups and
// settings. ~/.aws/ferrybox, or ~/.aws/ferrybox-dev for a development build.
func (p Paths) FerryboxDir() string { return filepath.Join(p.Home, ".aws", ns.Name()) }

// BackupDir is ~/.aws/ferrybox/backups: copies of the files from before
// ferrybox changed them (0600 each; the credentials file holds keys).
func (p Paths) BackupDir() string { return filepath.Join(p.FerryboxDir(), "backups") }

// ErrChanged means a file was edited on disk after it was read: nothing was
// written. Read again and redo the edit.
var ErrChanged = errors.New("changed on disk since it was read")

// Config is both AWS files as read at one moment. A missing file is an
// empty File.
type Config struct {
	Paths       Paths
	Config      *File
	Credentials *File

	stamps map[string]stamp
}

type stamp struct {
	exists  bool
	size    int64
	modTime time.Time
}

func stampOf(path string) stamp {
	fi, err := os.Stat(path)
	if err != nil {
		return stamp{}
	}
	return stamp{true, fi.Size(), fi.ModTime()}
}

// Load reads both files. Lines the AWS CLI would refuse are not an error:
// see Warnings.
func Load(p Paths) (*Config, error) {
	c := &Config{Paths: p, stamps: map[string]stamp{}}
	for _, f := range []struct {
		path string
		kind FileKind
		dst  **File
	}{{p.ConfigPath(), ConfigKind, &c.Config}, {p.CredentialsPath(), CredentialsKind, &c.Credentials}} {
		st := stampOf(f.path)
		data, err := readFile(f.path)
		if err != nil {
			return nil, fmt.Errorf("aws config: %w", err)
		}
		c.stamps[f.path] = st
		*f.dst = Parse(f.path, f.kind, data)
	}
	return c, nil
}

// Changed reports whether either file was edited, made or deleted since
// Load: its size or modification time differs.
func (c *Config) Changed() bool {
	for path, was := range c.stamps {
		if stampOf(path) != was {
			return true
		}
	}
	return false
}

// Warnings are both files' warnings.
func (c *Config) Warnings() []string {
	return append(append([]string(nil), c.Config.Warnings...), c.Credentials.Warnings...)
}

// maxFileSize caps one file; AWS files are small.
const maxFileSize = 1 << 20

// readFile reads a regular file of at most maxFileSize, following symlinks
// (dotfiles). A missing file is (nil, nil). It never blocks on a FIFO.
func readFile(path string) ([]byte, error) {
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a plain file", path)
	}
	if fi.Size() > maxFileSize {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, maxFileSize)
	}
	fd, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer fd.Close()
	data, err := io.ReadAll(io.LimitReader(fd, maxFileSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFileSize {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, maxFileSize)
	}
	return data, nil
}

// Save writes f, an edited Clone of c.Config or c.Credentials, over that
// file. Ask the user first (show Diff). It refuses with ErrChanged if the
// file on disk is no longer what c read; otherwise it copies the old file
// into BackupDir (returned; "" when there was no file), writes the new one
// to a temp file (0600) and renames it into place. A symlinked file is
// written where the link points, so the link stays. Other ferrybox
// processes wait for a lock while it checks and writes. On success c is
// read again. The change goes in the history (an "edit" summarised from
// what changed); SaveChange says more about it.
func (c *Config) Save(f *File, now time.Time) (backup string, err error) {
	s, err := c.SaveChange(f, now, Change{})
	return s.Backup, err
}

// Saved is what SaveChange did: the backup and the history entry (nil if it
// could not be written: the file is saved all the same; HistoryErr says
// why).
type Saved struct {
	Backup     string
	Entry      *HistoryEntry
	HistoryErr error
}

// SaveChange is Save, with ch for the history entry.
func (c *Config) SaveChange(f *File, now time.Time, ch Change) (Saved, error) {
	var out Saved
	backup, err := c.save(f, now, func(before []byte, backup string) {
		out.Entry, out.HistoryErr = c.record(f, before, backup, now, ch)
	})
	out.Backup = backup
	return out, err
}

// record writes the history entry of a save that just replaced before with
// f (the lock is held).
func (c *Config) record(f *File, before []byte, backup string, now time.Time, ch Change) (*HistoryEntry, error) {
	old := Parse(f.Path, f.Kind, before)
	changes := SemanticDiff(old, f)
	e := &HistoryEntry{
		Time: now.UTC(), File: f.Path, FileKind: HistoryKind,
		Action: ch.Action, Summary: ch.Summary,
		Backup: backup, Before: hashOf(before), After: hashOf(f.Bytes()),
		Tunnels: ch.Tunnels, RemovedProfiles: ch.RemovedProfiles, SignedOut: ch.SignedOut,
		RevertOf: ch.RevertOf, KeysProfile: ch.KeysProfile, Changes: changes,
	}
	if f.Kind == CredentialsKind {
		e.FileKind = "aws-credentials"
	}
	if e.Action == "" {
		e.Action = "edit"
	}
	if e.Summary == "" {
		e.Summary = Summarize(changes)
	}
	if err := c.Paths.recordHistory(e, now); err != nil {
		return nil, err
	}
	return e, nil
}

func (c *Config) save(f *File, now time.Time, done func(before []byte, backup string)) (backup string, err error) {
	var was *File
	switch f.Path {
	case c.Config.Path:
		was = c.Config
	case c.Credentials.Path:
		was = c.Credentials
	default:
		return "", fmt.Errorf("aws config: %s is not one of the files read", f.Path)
	}
	if err := c.ensureDir(); err != nil {
		return "", err
	}
	unlock, err := lockFile(filepath.Join(c.Paths.FerryboxDir(), ".lock"))
	if err != nil {
		return "", err
	}
	defer unlock()

	real := f.Path
	if li, err := os.Lstat(f.Path); err == nil && li.Mode()&fs.ModeSymlink != 0 {
		if real, err = filepath.EvalSymlinks(f.Path); err != nil {
			return "", fmt.Errorf("aws config: %w", err)
		}
	}
	data, err := readFile(real)
	if err != nil {
		return "", fmt.Errorf("aws config: %w", err)
	}
	if !bytes.Equal(data, was.Bytes()) {
		return "", fmt.Errorf("%s: %w", f.Path, ErrChanged)
	}
	if data != nil {
		if backup, err = c.backup(f, data, now); err != nil {
			return "", err
		}
	} else if err := os.MkdirAll(filepath.Dir(real), 0o700); err != nil {
		return "", fmt.Errorf("aws config: %w", err)
	}
	if err := writeAtomic(real, f.Bytes(), 0o600); err != nil {
		return backup, err
	}
	if done != nil {
		done(data, backup)
	}
	n, err := Load(c.Paths)
	if err != nil {
		return backup, err
	}
	*c = *n
	return backup, nil
}

// ensureDir makes ~/.aws (0700, if missing) and ~/.aws/ferrybox (0700).
func (c *Config) ensureDir() error {
	awsDir := filepath.Dir(c.Paths.FerryboxDir())
	if _, err := os.Lstat(awsDir); errors.Is(err, fs.ErrNotExist) {
		if err := os.MkdirAll(awsDir, 0o700); err != nil {
			return fmt.Errorf("aws config: %w", err)
		}
	}
	if err := os.Mkdir(c.Paths.FerryboxDir(), 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("aws config: %w", err)
	}
	if _, err := fsperm.PrivateDir(c.Paths.FerryboxDir()); err != nil {
		return fmt.Errorf("aws config: %w", err)
	}
	return nil
}

// backup copies data into BackupDir as <config|credentials>-<UTC time>.
func (c *Config) backup(f *File, data []byte, now time.Time) (string, error) {
	dir := c.Paths.BackupDir()
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return "", fmt.Errorf("aws config: backup: %w", err)
	}
	if _, err := fsperm.PrivateDir(dir); err != nil {
		return "", fmt.Errorf("aws config: backup: %w", err)
	}
	label := "config"
	if f.Kind == CredentialsKind {
		label = "credentials"
	}
	base := filepath.Join(dir, label+"-"+now.UTC().Format("20060102T150405Z"))
	for i := 1; ; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		out, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) && i < 100 {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("aws config: backup: %w", err)
		}
		_, err = out.Write(data)
		if err == nil {
			err = out.Sync()
		}
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(name)
			return "", fmt.Errorf("aws config: backup: %w", err)
		}
		return name, nil
	}
}

// writeAtomic replaces path with data: a temp file in the same folder,
// synced, then renamed over it.
func writeAtomic(path string, data []byte, perm fs.FileMode) error {
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, "."+filepath.Base(path)+".tmp-*")
	if err != nil {
		return fmt.Errorf("aws config: %w", err)
	}
	ok := false
	defer func() {
		if !ok {
			tmp.Close()
			os.Remove(tmp.Name())
		}
	}()
	if err := tmp.Chmod(perm); err != nil {
		return fmt.Errorf("aws config: %w", err)
	}
	if _, err := tmp.Write(data); err != nil {
		return fmt.Errorf("aws config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		return fmt.Errorf("aws config: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("aws config: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("aws config: %w", err)
	}
	ok = true
	if d, err := os.Open(dir); err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

// secretKeys are settings whose values ferrybox never prints.
var secretKeys = map[string]bool{
	"aws_secret_access_key": true,
	"aws_session_token":     true,
	"aws_security_token":    true,
}

// Secret reports whether key's value is a secret, never to be shown.
func Secret(key string) bool { return secretKeys[strings.ToLower(key)] }

// Hidden is what ferrybox shows in place of a secret value.
const Hidden = "(hidden)"

// shownValue is a setting's value as ferrybox shows it: a secret Hidden,
// an access key id masked (AKIA…WXYZ).
func shownValue(key, value string) string {
	switch k := strings.ToLower(key); {
	case Secret(k):
		return Hidden
	case k == "aws_access_key_id" && value != "":
		return MaskKeyID(value)
	}
	return value
}

// Diff shows what saving edited over old changes, for the question before
// Save: removed lines with "- ", added ones with "+ ", two lines of context
// around each change ("  "), "..." between distant changes, secrets hidden.
// Empty when nothing changes.
func Diff(old, edited *File) string {
	ops := diffLines(old.lines, edited.lines)
	var sb strings.Builder
	show := func(op diffOp) {
		line := strings.TrimRight(op.line, "\r\n")
		if t := strings.TrimSpace(line); strings.ContainsAny(t, "=:") {
			// "key = value" or "key: value", as configparser reads either
			d := strings.IndexAny(t, "=:")
			if k := strings.TrimSpace(t[:d]); Secret(k) {
				line = k + " = " + Hidden
			} else if strings.EqualFold(k, "aws_access_key_id") {
				line = k + " = " + shownValue(k, strings.TrimSpace(t[d+1:]))
			}
		}
		sb.WriteString(string(op.mark) + " " + line + "\n")
	}
	const context = 2
	keep := make([]bool, len(ops))
	for i, op := range ops {
		if op.mark != ' ' {
			for j := max(0, i-context); j <= min(len(ops)-1, i+context); j++ {
				keep[j] = true
			}
		}
	}
	last := -1
	for i, op := range ops {
		if !keep[i] {
			continue
		}
		if last >= 0 && i > last+1 {
			sb.WriteString("...\n")
		}
		show(op)
		last = i
	}
	return sb.String()
}

type diffOp struct {
	mark byte // ' ', '-', '+'
	line string
}

// maxDiffCells bounds the LCS table; past it, Diff shows the changed middle
// (common head and tail trimmed) as one change.
const maxDiffCells = 4 << 20

// diffLines is a longest-common-subsequence line diff.
func diffLines(a, b []string) []diffOp {
	pre := 0
	for pre < len(a) && pre < len(b) && a[pre] == b[pre] {
		pre++
	}
	suf := 0
	for suf < len(a)-pre && suf < len(b)-pre && a[len(a)-1-suf] == b[len(b)-1-suf] {
		suf++
	}
	var ops []diffOp
	for _, l := range a[:pre] {
		ops = append(ops, diffOp{' ', l})
	}
	ma, mb := a[pre:len(a)-suf], b[pre:len(b)-suf]
	if (len(ma)+1)*(len(mb)+1) > maxDiffCells {
		for _, l := range ma {
			ops = append(ops, diffOp{'-', l})
		}
		for _, l := range mb {
			ops = append(ops, diffOp{'+', l})
		}
	} else {
		n, m := len(ma), len(mb)
		lcs := make([][]int32, n+1)
		for i := range lcs {
			lcs[i] = make([]int32, m+1)
		}
		for i := n - 1; i >= 0; i-- {
			for j := m - 1; j >= 0; j-- {
				if ma[i] == mb[j] {
					lcs[i][j] = lcs[i+1][j+1] + 1
				} else {
					lcs[i][j] = max(lcs[i+1][j], lcs[i][j+1])
				}
			}
		}
		i, j := 0, 0
		for i < n || j < m {
			switch {
			case i < n && j < m && ma[i] == mb[j]:
				ops = append(ops, diffOp{' ', ma[i]})
				i, j = i+1, j+1
			case i < n && (j == m || lcs[i+1][j] >= lcs[i][j+1]):
				ops = append(ops, diffOp{'-', ma[i]})
				i++
			default:
				ops = append(ops, diffOp{'+', mb[j]})
				j++
			}
		}
	}
	for _, l := range a[len(a)-suf:] {
		ops = append(ops, diffOp{' ', l})
	}
	return ops
}
