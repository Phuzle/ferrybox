// Package cli writes the commands that ferrybox's messages tell the user to
// run, so that they reach the ferrybox that wrote the message. "ferrybox" on
// the PATH is the installed release: a development build names its own
// program instead, and a workspace or namespace that the program would not
// pick by itself is named too.
package cli

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"

	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/remotesh"
)

// Installed is how the installed ferrybox is called in a terminal.
const Installed = "ferrybox"

var program atomic.Pointer[string]

// Use makes self, this program's path, and workspace ("" for the usual one)
// what Program names. main and serve call it; without it, as in tests,
// Program is Installed.
func Use(self, workspace string) {
	home, _ := os.UserHomeDir()
	p := programFor(self, home, workspace, ns.Default(), ns.Name())
	program.Store(&p)
}

// Program is the start of a command line for sh that runs this ferrybox,
// such as ferrybox, or ~/ferrybox-dev/bin/ferrybox. It is quoted already.
func Program() string {
	if p := program.Load(); p != nil {
		return *p
	}
	return Installed
}

// Command is the command line for sh that runs words with this ferrybox.
func Command(words ...string) string {
	line := Program()
	for _, w := range words {
		line += " " + remotesh.Quote(w)
	}
	return line
}

func programFor(self, home, workspace, build, name string) string {
	word := func(path string) string {
		if rest, ok := strings.CutPrefix(path, home+"/"); ok && home != "" && remotesh.Quote(rest) == rest {
			return "~/" + rest
		}
		return remotesh.Quote(path)
	}
	line := Installed
	if build != ns.Release && self != "" {
		line = word(self)
	}
	// Variables, as each command takes its flags in a place of its own.
	if workspace != "" && workspace != filepath.Join(home, name) {
		line = "FERRYBOX_WORKSPACE=" + word(workspace) + " " + line
	}
	if name != build { // the terminal may not have the daemon's environment
		line = ns.Env + "=" + name + " " + line
	}
	return line
}

type cliError struct{ format string }

func (e *cliError) Error() string { return fmt.Sprintf(e.format, Program()) }

// Error is an error whose text names Program, at each %[1]s in format, when
// it is read: package variables are made before Use is called.
func Error(format string) error { return &cliError{format} }
