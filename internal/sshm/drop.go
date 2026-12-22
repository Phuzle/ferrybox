package sshm

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/remotesh"
)

// DefaultDropFolder is where quick drops go unless a host says otherwise.
const DefaultDropFolder = "~/uploads"

// dropFolderRE: a path on the host, ~/... or absolute or relative to home,
// with no character that scp's legacy mode (a remote shell) would read.
var dropFolderRE = regexp.MustCompile(`^(~|~/[A-Za-z0-9._@+/-]*|/[A-Za-z0-9._@+/-]*|[A-Za-z0-9._@+][A-Za-z0-9._@+/-]*)$`)

// ValidDropFolder checks a drop folder.
func ValidDropFolder(folder string) error {
	if !dropFolderRE.MatchString(folder) || len(folder) > 1024 {
		return fmt.Errorf("drop folder %q: use ~/folder, /path or folder (letters, digits, . _ @ + - /)", folder)
	}
	for _, part := range strings.Split(folder, "/") {
		if part == ".." {
			return fmt.Errorf("drop folder %q: no .. in it", folder)
		}
	}
	return nil
}

// Drop is a quick drop: files copied to a folder on a host with the
// system scp.
type Drop struct {
	Host   string
	Folder string // "" is DefaultDropFolder
	Files  []string
}

func (d Drop) folder() string {
	if d.Folder == "" {
		return DefaultDropFolder
	}
	return d.Folder
}

// remotePath is the folder as scp and sh name it on the host: relative to
// home instead of ~/.
func (d Drop) remotePath() string {
	f := d.folder()
	switch {
	case f == "~":
		return "."
	case strings.HasPrefix(f, "~/"):
		if r := strings.TrimRight(f[2:], "/"); r != "" {
			return r
		}
		return "."
	}
	return f
}

// Check validates the drop and returns the local files as absolute paths
// (so a name with a colon is never read as host:path) and whether any is a
// folder (scp -r).
func (d Drop) Check() (files []string, recursive bool, err error) {
	if err := validHost(d.Host); err != nil {
		return nil, false, err
	}
	if err := ValidDropFolder(d.folder()); err != nil {
		return nil, false, err
	}
	if len(d.Files) == 0 {
		return nil, false, errors.New("which files?")
	}
	for _, f := range d.Files {
		abs, err := filepath.Abs(f)
		if err != nil {
			return nil, false, err
		}
		fi, err := os.Stat(abs)
		if err != nil {
			return nil, false, err
		}
		switch {
		case fi.IsDir():
			recursive = true
		case !fi.Mode().IsRegular():
			return nil, false, fmt.Errorf("%s is not a file or a folder", f)
		}
		files = append(files, abs)
	}
	return files, recursive, nil
}

// MkdirArgs are the ssh arguments (after "ssh") that make the drop folder
// on the host, as a remotesh script (any login shell).
func (d Drop) MkdirArgs() ([]string, error) {
	cmd, err := remotesh.Command("mkdir -p -- " + remotesh.Quote(d.remotePath()) + "\n")
	if err != nil {
		return nil, err
	}
	return []string{"-o", "RequestTTY no", "--", d.Host, cmd}, nil
}

// SCPArgs are the scp arguments (after "scp") that copy the files into the
// folder.
func (d Drop) SCPArgs() ([]string, error) {
	files, recursive, err := d.Check()
	if err != nil {
		return nil, err
	}
	host := d.Host
	if strings.Contains(host, ":") && !strings.Contains(host, "[") {
		// An IPv6 address: scp wants it in brackets.
		if at := strings.LastIndex(host, "@"); at >= 0 {
			host = host[:at+1] + "[" + host[at+1:] + "]"
		} else {
			host = "[" + host + "]"
		}
	}
	args := []string{}
	if recursive {
		args = append(args, "-r")
	}
	args = append(args, "--")
	args = append(args, files...)
	return append(args, host+":"+d.remotePath()+"/"), nil
}

// Where is the drop's destination as shown to the user: host:folder.
func (d Drop) Where() string { return d.Host + ":" + d.folder() }

// What is what a drop of n files holds, in words: "1 file", "3 files".
func (d Drop) What() string {
	if len(d.Files) == 1 {
		return "1 file"
	}
	return fmt.Sprintf("%d files", len(d.Files))
}

// DropCopyError is a failure of the copy itself (Copy), once the folder is
// there.
type DropCopyError struct {
	Where string
	Err   error
}

func (e *DropCopyError) Error() string { return "copying to " + e.Where + ": " + e.Err.Error() }
func (e *DropCopyError) Unwrap() error { return e.Err }

// Copy makes the folder on the host and copies the files there with the
// system scp: the CLI's drop of files on this machine. run runs ssh, then
// scp, in the user's terminal. The dashboard's drops, which have no
// terminal, go through dropSend.
func (d Drop) Copy(run func(name string, args []string) error) error {
	mkdir, err := d.MkdirArgs()
	if err != nil {
		return err
	}
	scp, err := d.SCPArgs()
	if err != nil {
		return err
	}
	if err := run("ssh", mkdir); err != nil {
		return fmt.Errorf("making %s: %w", d.Where(), err)
	}
	if err := run("scp", scp); err != nil {
		return &DropCopyError{Where: d.Where(), Err: err}
	}
	return nil
}

// DropDomain is the migration domain of per-host drop folders.
const DropDomain = "sshm_drop"

var dropMigrations = []db.Migration{
	{Version: 1, Name: "create drop folders per host", SQL: `
		CREATE TABLE ssh_host_drop (
			host       TEXT NOT NULL PRIMARY KEY,
			folder     TEXT NOT NULL,
			updated_at TEXT NOT NULL
		) STRICT`},
}

func init() { db.Register(DropDomain, dropMigrations...) }

// RegisterDropMigrations adds the drop migrations to r (tests).
func RegisterDropMigrations(r *db.Registry) { r.Register(DropDomain, dropMigrations...) }

// DropFolder returns host's saved drop folder, or DefaultDropFolder.
func DropFolder(ctx context.Context, d *sql.DB, host string) (string, error) {
	var f string
	err := d.QueryRowContext(ctx, `SELECT folder FROM ssh_host_drop WHERE host = ?`, host).Scan(&f)
	if errors.Is(err, sql.ErrNoRows) {
		return DefaultDropFolder, nil
	}
	return f, err
}

// SetDropFolder saves host's drop folder ("" goes back to the default).
func SetDropFolder(ctx context.Context, d *sql.DB, host, folder string) error {
	if err := validName(host); err != nil {
		return err
	}
	if folder == "" || folder == DefaultDropFolder {
		_, err := d.ExecContext(ctx, `DELETE FROM ssh_host_drop WHERE host = ?`, host)
		return err
	}
	if err := ValidDropFolder(folder); err != nil {
		return err
	}
	_, err := d.ExecContext(ctx, `INSERT INTO ssh_host_drop (host, folder, updated_at) VALUES (?, ?, ?)
		ON CONFLICT (host) DO UPDATE SET folder = excluded.folder, updated_at = excluded.updated_at`,
		host, folder, time.Now().UTC().Format(time.RFC3339Nano))
	return err
}
