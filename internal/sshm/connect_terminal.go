package sshm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/remotesh"
	"os"
	"path/filepath"
	"strings"
)

// Terminal is the app a connection opens in.
type Terminal string

const (
	// TerminalApp is macOS Terminal (the default).
	TerminalApp Terminal = "terminal"
	ITerm2      Terminal = "iterm2"
	Ghostty     Terminal = "ghostty"
	Warp        Terminal = "warp"
	// PrintOnly prints the command instead of opening an app.
	PrintOnly Terminal = "print"
)

// Terminals lists the choices, in the order help shows them.
var Terminals = []Terminal{TerminalApp, ITerm2, Ghostty, Warp, PrintOnly}

// ParseTerminal reads a terminal setting; "" is TerminalApp.
func ParseTerminal(s string) (Terminal, error) {
	if s == "" {
		return TerminalApp, nil
	}
	for _, t := range Terminals {
		if strings.EqualFold(s, string(t)) {
			return t, nil
		}
	}
	names := make([]string, len(Terminals))
	for i, t := range Terminals {
		names[i] = string(t)
	}
	return "", fmt.Errorf("terminal %q: use one of %s", s, strings.Join(names, ", "))
}

// CommandLine writes argv as a line for an interactive shell (zsh, bash,
// fish, sh), each word quoted by ShellQuote. A word with ! (history
// expansion in an interactive bash or csh), \ (fish reads \\ and \' inside
// single quotes), a control character, or a line starting with - is
// refused.
func CommandLine(argv []string) (string, error) {
	if len(argv) == 0 || strings.HasPrefix(argv[0], "-") {
		return "", fmt.Errorf("bad command %q", argv)
	}
	words := make([]string, len(argv))
	for i, a := range argv {
		if strings.ContainsAny(a, `!\`) || hasControl(a) {
			return "", fmt.Errorf(`%q cannot be typed into a terminal safely (it has !, \ or a control character)`, a)
		}
		words[i] = ShellQuote(a)
	}
	return strings.Join(words, " "), nil
}

// Launch is how to open a command in a terminal app: write File (if set),
// then run Argv. Nothing here runs anything.
type Launch struct {
	Argv []string
	// File and Data: a file to write first, 0600 (Warp's launch
	// configuration), or 0700 when it is a script that the app runs.
	File   string
	Data   []byte
	Script bool
}

// Script lines for osascript. The command goes in as an argument (item 1 of
// argv), never inside the AppleScript text, so it needs no AppleScript
// quoting.
var (
	terminalScript = []string{
		"on run argv",
		`tell application "Terminal"`,
		"activate",
		"do script (item 1 of argv)",
		"end tell",
		"end run",
	}
	itermScript = []string{
		"on run argv",
		`tell application "iTerm"`,
		"activate",
		"set w to (create window with default profile)",
		"tell current session of w to write text (item 1 of argv)",
		"end tell",
		"end run",
	}
)

func osascript(lines []string, arg string) []string {
	argv := []string{"osascript"}
	for _, l := range lines {
		argv = append(argv, "-e", l)
	}
	return append(argv, arg)
}

// OpenIn returns how to open argv (a ferrybox ssh command) in t. home is the
// user's home folder (for Warp's launch configurations); name is a label
// for the window (the host). Terminal and iTerm2 type the command into a new
// window's shell, so the window stays open after ssh ends; Ghostty runs it
// (from a script file ferrybox writes in ~/.ssh/<namespace>/launch) and waits
// for a key after it ends; Warp opens a launch
// configuration that ferrybox writes in ~/.warp/launch_configurations.
func OpenIn(t Terminal, argv []string, home, name string) (Launch, error) {
	line, err := CommandLine(argv)
	if err != nil {
		return Launch{}, err
	}
	switch t {
	case TerminalApp:
		return Launch{Argv: osascript(terminalScript, line)}, nil
	case ITerm2:
		return Launch{Argv: osascript(itermScript, line)}, nil
	case Ghostty:
		// Ghostty before 1.2 joins -e's words with spaces and hands them
		// to a shell, later ones run them as they are: a script file that
		// /bin/sh reads runs the same in both.
		path := filepath.Join(Paths{Home: home}.FerryboxDir(), "launch", "ghostty-"+safeFileName(name)+".sh")
		if remotesh.Quote(path) != path {
			return Launch{}, fmt.Errorf("%s has characters Ghostty's -e cannot take; use -in terminal", path)
		}
		return Launch{
			Argv: []string{"open", "-na", "Ghostty", "--args", "--wait-after-command=true", "-e", "/bin/sh", path},
			File: path, Data: []byte("# ferrybox: run by Ghostty\nexec " + line + "\n"),
		}, nil
	case Warp:
		file := ns.Name() + "-" + safeFileName(name) + ".yaml"
		path := filepath.Join(home, ".warp", "launch_configurations", file)
		return Launch{Argv: []string{"open", "warp://launch/" + file}, File: path, Data: warpConfig(name, line)}, nil
	case PrintOnly:
		return Launch{}, nil
	}
	return Launch{}, fmt.Errorf("terminal %q is not supported", t)
}

// OpenFileIn is OpenIn for the daemon. Terminal and iTerm2 are given a script
// to open instead of AppleScript: macOS asks before a program may control
// another app, and would ask again after every update of a ferrybox that is
// signed ad hoc. The script ends with ssh, so the window says that it is over
// and keeps what ssh printed.
func OpenFileIn(t Terminal, argv []string, home, name string) (Launch, error) {
	app := map[Terminal]string{TerminalApp: "Terminal", ITerm2: "iTerm"}[t]
	if app == "" {
		return OpenIn(t, argv, home, name)
	}
	line, err := CommandLine(argv)
	if err != nil {
		return Launch{}, err
	}
	path := filepath.Join(Paths{Home: home}.FerryboxDir(), "launch", safeFileName(name)+".command")
	return Launch{
		Argv: []string{"open", "-a", app, path},
		File: path, Script: true,
		Data: []byte("#!/bin/sh\n# Written by ferrybox to open ssh in a terminal. Safe to delete.\nexec " + line + "\n"),
	}, nil
}

// safeFileName keeps letters, digits, . _ and -, and replaces the rest.
func safeFileName(s string) string {
	b := []byte(s)
	for i, c := range b {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '.' || c == '_' || c == '-') {
			b[i] = '_'
		}
	}
	out := strings.TrimLeft(string(b), ".")
	if out == "" {
		out = "host"
	}
	if len(out) > 64 {
		out = out[:64]
	}
	return out
}

// yamlString writes s as a YAML double-quoted scalar (JSON's string syntax
// is valid YAML).
func yamlString(s string) string {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.Encode(s)
	return strings.TrimSuffix(b.String(), "\n")
}

// warpConfig is a Warp launch configuration: one window, one tab, running
// line.
func warpConfig(name, line string) []byte {
	return []byte(strings.Join([]string{
		"# Written by ferrybox to open ssh in Warp (ferrybox ssh -open). Safe to delete.",
		"---",
		"name: " + yamlString("ferrybox: "+name),
		"windows:",
		"  - tabs:",
		"      - title: " + yamlString(name),
		"        layout:",
		"          commands:",
		"            - exec: " + yamlString(line),
		"",
	}, "\n"))
}

// WriteLaunchFile writes l.File (if any): its folder made 0700 if missing,
// the file 0600 (a script 0700), replaced in one rename.
func WriteLaunchFile(l Launch) error {
	if l.File == "" {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(l.File), 0o700); err != nil {
		return err
	}
	perm := os.FileMode(0o600)
	if l.Script {
		perm = 0o700
	}
	return writeAtomic(l.File, l.Data, perm)
}
