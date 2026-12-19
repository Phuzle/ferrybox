package sshm

import (
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/Phuzle/ferrybox/internal/ns"
)

// Paths are the ssh files ferrybox reads and writes, under a home folder
// (the real one, or a temp folder in tests).
type Paths struct {
	Home string
}

// UserConfig is ~/.ssh/config, the user's file.
func (p Paths) UserConfig() string { return filepath.Join(p.Home, ".ssh", "config") }

// FerryboxDir is ~/.ssh/<namespace> (0700): ~/.ssh/ferrybox, or
// ~/.ssh/ferrybox-dev for a development build (internal/ns).
func (p Paths) FerryboxDir() string { return filepath.Join(p.Home, ".ssh", ns.Name()) }

// FerryboxConfig is ~/.ssh/ferrybox/config (0600): the hosts ferrybox manages.
func (p Paths) FerryboxConfig() string { return filepath.Join(p.FerryboxDir(), "config") }

// BackupDir is ~/.ssh/ferrybox/backups: copies of the user's files from
// before ferrybox changed them.
func (p Paths) BackupDir() string { return filepath.Join(p.FerryboxDir(), "backups") }

// IncludeLine is what ferrybox adds at the top of the user's file:
// "Include ~/.ssh/ferrybox/config", the namespace's own file.
var IncludeLine = "Include ~/.ssh/" + ns.Name() + "/config"

// maxDepth is OpenSSH's limit on nested Includes (READCONF_MAX_DEPTH).
const maxDepth = 16

// Config is the user's ssh configuration as ssh sees it: ~/.ssh/config and
// every file it Includes, plus ferrybox's own file.
type Config struct {
	Paths Paths
	// Root is ~/.ssh/config (empty if it does not exist).
	Root *File
	// Files holds every file read, by path, including Root and Ferrybox.
	Files map[string]*File
	// Ferrybox is ~/.ssh/ferrybox/config (empty if it does not exist).
	Ferrybox *File
	// Linked reports whether ~/.ssh/config Includes ferrybox's file, so
	// plain ssh sees ferrybox's hosts.
	Linked bool
	// Stamps are the files' sizes and modification times when read
	// (missing files and globbed folders included), to notice edits.
	Stamps map[string]Stamp
	// Warnings are things ferrybox could not follow exactly.
	Warnings []string

	includes map[string]map[int][]string // file -> line -> resolved paths
}

// Load reads the user's ssh configuration under p.Home. Missing files are
// empty; a file ssh could not parse is an error.
func Load(p Paths) (*Config, error) {
	c := &Config{Paths: p, Files: map[string]*File{}, Stamps: map[string]Stamp{}, includes: map[string]map[int][]string{}}
	root, err := c.read(p.UserConfig(), nil)
	if err != nil {
		return nil, err
	}
	c.Root = root
	if f, ok := c.Files[p.FerryboxConfig()]; ok {
		c.Ferrybox, c.Linked = f, true
	} else if c.Ferrybox, err = c.read(p.FerryboxConfig(), nil); err != nil {
		return nil, err
	}
	return c, nil
}

// Stamp is what Changed compares: a file's size and modification time.
type Stamp struct {
	Exists  bool
	Size    int64
	ModTime time.Time
}

func stampOf(path string) Stamp {
	fi, err := os.Stat(path)
	if err != nil {
		return Stamp{}
	}
	return Stamp{Exists: true, Size: fi.Size(), ModTime: fi.ModTime()}
}

// maxFileSize caps one config file. ssh_config files are small; this stops
// an Include of /dev/zero or a huge file from eating memory.
const maxFileSize = 1 << 20

// readConfigFile reads a regular file of at most maxFileSize. A missing
// file is (nil, nil). It never blocks on a FIFO or device.
func readConfigFile(path string) ([]byte, error) {
	fi, err := os.Stat(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	f, err := os.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() { // swapped since the Stat
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	data, err := io.ReadAll(io.LimitReader(f, maxFileSize+1))
	if err != nil {
		return nil, err
	}
	if len(data) > maxFileSize {
		return nil, fmt.Errorf("%s is bigger than %d bytes", path, maxFileSize)
	}
	if data == nil {
		data = []byte{}
	}
	return data, nil
}

// read parses path (once) and, recursively, the files it Includes. stack
// is the chain of files that led here: an Include of one of them is a loop,
// which ssh refuses ("too many recursive configuration includes"), so it
// is skipped with a warning.
func (c *Config) read(path string, stack []string) (*File, error) {
	if f, ok := c.Files[path]; ok {
		return f, nil
	}
	if len(stack) > maxDepth {
		return nil, fmt.Errorf("ssh config: Includes nested more than %d deep at %s", maxDepth, path)
	}
	stamp := stampOf(path)
	data, err := readConfigFile(path)
	if err != nil {
		return nil, fmt.Errorf("ssh config: %w", err)
	}
	c.Stamps[path] = stamp
	f, err := Parse(path, data)
	if err != nil {
		return nil, err
	}
	c.Files[path] = f
	stack = append(stack, path)
	for _, e := range f.Entries {
		if e.Key != "include" {
			continue
		}
		var targets []string
		for _, arg := range e.Args {
			pattern := c.expandIncludePath(arg)
			// A new file matching the glob is an edit too: watch its folder.
			if dir := filepath.Dir(pattern); !hasGlob(dir) {
				if st := stampOf(dir); st.Exists {
					c.Stamps[dir] = st
				}
			}
			matches, err := filepath.Glob(pattern)
			if err != nil {
				c.Warnings = append(c.Warnings, fmt.Sprintf("%s:%d: bad Include pattern %q", path, e.Line, arg))
				continue
			}
			if !hasGlob(pattern) && len(matches) == 0 {
				matches = []string{pattern} // a missing file: read as empty, watched
			}
			sort.Strings(matches)
			for _, m := range matches {
				if hasGlob(filepath.Base(pattern)) && strings.HasPrefix(filepath.Base(m), ".") && !strings.HasPrefix(filepath.Base(pattern), ".") {
					continue // glob(3), which ssh uses, skips dotfiles unless the pattern starts with a dot
				}
				if fi, err := os.Stat(m); err == nil && fi.IsDir() {
					continue
				}
				if slices.Contains(stack, m) {
					c.Warnings = append(c.Warnings, fmt.Sprintf("%s:%d: Include loop back to %s; ssh refuses this config", path, e.Line, m))
					continue
				}
				if _, err := c.read(m, stack); err != nil {
					return nil, err
				}
				targets = append(targets, m)
			}
		}
		if c.includes[path] == nil {
			c.includes[path] = map[int][]string{}
		}
		c.includes[path][e.Line] = targets
	}
	return f, nil
}

// expandIncludePath turns an Include argument into a path: ~ is the home
// folder, and a relative path is relative to ~/.ssh (for the user's file).
func (c *Config) expandIncludePath(arg string) string {
	switch {
	case arg == "~":
		return c.Paths.Home
	case strings.HasPrefix(arg, "~/"):
		return filepath.Join(c.Paths.Home, arg[2:])
	case filepath.IsAbs(arg):
		return filepath.Clean(arg)
	}
	return filepath.Join(c.Paths.Home, ".ssh", arg)
}

func hasGlob(s string) bool { return strings.ContainsAny(s, "*?[") }

// IncludesOf returns the files an Include line pulled in.
func (c *Config) IncludesOf(path string, line int) []string { return c.includes[path][line] }
