package sshm

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Paths are the ssh files ferrybox reads and writes, under a home folder
// (the real one, or a temp folder in tests).
type Paths struct {
	Home string
}

// UserConfig is ~/.ssh/config, the user's file.
func (p Paths) UserConfig() string { return filepath.Join(p.Home, ".ssh", "config") }

// FerryboxDir is ~/.ssh/ferrybox (0700).
func (p Paths) FerryboxDir() string { return filepath.Join(p.Home, ".ssh", "ferrybox") }

// FerryboxConfig is ~/.ssh/ferrybox/config (0600): the hosts ferrybox manages.
func (p Paths) FerryboxConfig() string { return filepath.Join(p.FerryboxDir(), "config") }

// IncludeLine is what ferrybox adds at the top of the user's file.
const IncludeLine = "Include ~/.ssh/ferrybox/config"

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
	// ModTimes are the files' modification times when read (missing files
	// and globbed folders included), to notice edits.
	ModTimes map[string]time.Time
	// Warnings are things ferrybox could not follow exactly.
	Warnings []string

	includes map[string]map[int][]string // file -> line -> resolved paths
}

// Load reads the user's ssh configuration under p.Home. Missing files are
// empty; a file ssh could not parse is an error.
func Load(p Paths) (*Config, error) {
	c := &Config{Paths: p, Files: map[string]*File{}, ModTimes: map[string]time.Time{}, includes: map[string]map[int][]string{}}
	root, err := c.read(p.UserConfig(), 0)
	if err != nil {
		return nil, err
	}
	c.Root = root
	if f, ok := c.Files[p.FerryboxConfig()]; ok {
		c.Ferrybox, c.Linked = f, true
	} else if c.Ferrybox, err = c.read(p.FerryboxConfig(), 0); err != nil {
		return nil, err
	}
	return c, nil
}

// read parses path (once) and, recursively, the files it Includes.
func (c *Config) read(path string, depth int) (*File, error) {
	if f, ok := c.Files[path]; ok {
		return f, nil
	}
	if depth > maxDepth {
		return nil, fmt.Errorf("ssh config: Includes nested more than %d deep at %s", maxDepth, path)
	}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		c.ModTimes[path] = time.Time{}
		f := &File{Path: path}
		c.Files[path] = f
		return f, nil
	}
	if err != nil {
		return nil, fmt.Errorf("ssh config: %w", err)
	}
	if fi, err := os.Stat(path); err == nil {
		c.ModTimes[path] = fi.ModTime()
	}
	f, err := Parse(path, data)
	if err != nil {
		return nil, err
	}
	c.Files[path] = f
	for _, e := range f.Entries {
		if e.Key != "include" {
			continue
		}
		var targets []string
		for _, arg := range e.Args {
			pattern := c.expandIncludePath(arg)
			// A new file matching the glob is an edit too: watch its folder.
			if dir := filepath.Dir(pattern); !strings.ContainsAny(dir, "*?[") {
				if fi, err := os.Stat(dir); err == nil {
					c.ModTimes[dir] = fi.ModTime()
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
				if fi, err := os.Stat(m); err == nil && fi.IsDir() {
					continue
				}
				if _, err := c.read(m, depth+1); err != nil {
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
