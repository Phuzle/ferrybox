package sshm

import (
	"errors"
	"fmt"
	"regexp"
	"strings"

	"github.com/Phuzle/ferrybox/internal/remotesh"
)

// Connect says how to connect to a host: what ssh gets on its command line,
// and what runs on the host after logging in.
type Connect struct {
	// Host is what ssh connects to: an alias, an address or user@address.
	Host string
	// Command is the command to run on the host (what follows the host on
	// ssh's command line). Empty: an interactive login shell.
	Command []string
	// Container is a Docker container on the host to go into after logging
	// in (docker exec), instead of staying on the host.
	Container string
	// Login runs on the host after logging in, before the shell or Command.
	Login Login
	// Options are -o options for ssh. They come first on the command line,
	// so they win over the config files.
	Options []Option
}

// Login is what to set up on a host after logging in: environment variables,
// then commands ("snippets"), then the shell (or the container).
type Login struct {
	Env []EnvVar `json:"env,omitempty"`
	Run []string `json:"run,omitempty"`
}

// EnvVar is one environment variable for the login.
type EnvVar struct {
	Name  string `json:"name"`
	Value string `json:"value"`
}

// Empty reports whether l does nothing.
func (l Login) Empty() bool { return len(l.Env) == 0 && len(l.Run) == 0 }

// Merge returns l with m after it: m's commands run after l's, and m's
// variables win over l's of the same name (a host's over its group's).
func (l Login) Merge(m Login) Login {
	out := Login{Run: append(append([]string(nil), l.Run...), m.Run...)}
	idx := map[string]int{}
	for _, e := range append(append([]EnvVar(nil), l.Env...), m.Env...) {
		if i, ok := idx[e.Name]; ok {
			out.Env[i] = e
			continue
		}
		idx[e.Name] = len(out.Env)
		out.Env = append(out.Env, e)
	}
	return out
}

var (
	envNameRE   = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	containerRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]*$`)
)

// MaxLoginScript caps the script ferrybox sends to run on login.
const MaxLoginScript = 16 << 10

// Validate checks l's names and values.
func (l Login) Validate() error {
	for _, e := range l.Env {
		if !envNameRE.MatchString(e.Name) {
			return fmt.Errorf("environment variable %q: use letters, digits and _, not starting with a digit", e.Name)
		}
		if strings.ContainsRune(e.Value, 0) {
			return fmt.Errorf("environment variable %s: the value has a NUL byte", e.Name)
		}
	}
	for _, r := range l.Run {
		if strings.TrimSpace(r) == "" {
			return errors.New("an empty login command")
		}
		if strings.ContainsRune(r, 0) {
			return fmt.Errorf("login command %q has a NUL byte", r)
		}
	}
	return nil
}

// ValidContainer checks a Docker container name or ID.
func ValidContainer(name string) error {
	if !containerRE.MatchString(name) || len(name) > 255 {
		return fmt.Errorf("container %q: use a Docker container name or ID (letters, digits, _ . -)", name)
	}
	return nil
}

// validHost checks what ssh is asked to connect to.
func validHost(h string) error {
	switch {
	case h == "":
		return errors.New("which host?")
	case strings.HasPrefix(h, "-"):
		return fmt.Errorf("host %q starts with -", h)
	case strings.ContainsAny(h, " \t") || hasControl(h):
		return fmt.Errorf("host %q has a space or a control character", h)
	}
	return nil
}

// SSHArgs returns the arguments for ssh (without "ssh" itself).
//
// With no container and no login, they are the options, "--", the host and
// the command: what plain ssh gets. Otherwise ferrybox sends one fixed
// command that every login shell (sh, bash, zsh, fish, csh...) reads the
// same way, with the real script as digits after it; see LoginScript. An
// interactive login then asks for a terminal (-t), since there is a remote
// command.
func (c Connect) SSHArgs() ([]string, error) {
	if err := validHost(c.Host); err != nil {
		return nil, err
	}
	var args []string
	for _, o := range c.Options {
		if err := o.validate(); err != nil {
			return nil, err
		}
		args = append(args, "-o", o.String())
	}
	if c.Container == "" && c.Login.Empty() {
		return append(append(args, "--", c.Host), c.Command...), nil
	}
	script, err := c.LoginScript()
	if err != nil {
		return nil, err
	}
	if len(c.Command) == 0 {
		args = append(args, "-t")
	}
	remote, err := remotesh.Command(script)
	if err != nil {
		return nil, err
	}
	return append(args, "--", c.Host, remote), nil
}

// LoginScript is the POSIX sh script that runs on the host: export the
// variables, run the login commands (a failing one does not stop the
// login), then exec the user's login shell, the command, or docker exec
// into the container.
func (c Connect) LoginScript() (string, error) {
	if err := c.Login.Validate(); err != nil {
		return "", err
	}
	var b strings.Builder
	for _, e := range c.Login.Env {
		fmt.Fprintf(&b, "export %s=%s\n", e.Name, ShellQuote(e.Value))
	}
	for _, r := range c.Login.Run {
		b.WriteString(r)
		if !strings.HasSuffix(r, "\n") {
			b.WriteString("\n")
		}
	}
	// Login commands may leave $? or set -e behind; the last line always runs.
	cmd := strings.Join(c.Command, " ") // as ssh joins them
	switch {
	case c.Container != "":
		if err := ValidContainer(c.Container); err != nil {
			return "", err
		}
		b.WriteString("exec docker exec")
		for _, e := range c.Login.Env {
			b.WriteString(" -e " + e.Name)
		}
		if len(c.Command) == 0 {
			b.WriteString(" -it " + ShellQuote(c.Container) + " sh -c " +
				ShellQuote(`if command -v bash >/dev/null 2>&1; then exec bash -l; fi; exec sh -l`) + "\n")
		} else {
			b.WriteString(" -i " + ShellQuote(c.Container) + " sh -c " + ShellQuote(cmd) + "\n")
		}
	case len(c.Command) == 0:
		b.WriteString(`exec "${SHELL:-/bin/sh}" -l` + "\n")
	default:
		b.WriteString(`exec "${SHELL:-/bin/sh}" -c ` + ShellQuote(cmd) + "\n")
	}
	if b.Len() > MaxLoginScript {
		return "", fmt.Errorf("the login commands and variables come to %d bytes; the most is %d", b.Len(), MaxLoginScript)
	}
	return b.String(), nil
}

// ShellQuote writes s as one word for a POSIX shell (and for bash, zsh,
// fish and csh, which read '…' and \' the same way): bare when it is only
// safe characters, else in single quotes.
func ShellQuote(s string) string { return remotesh.Quote(s) }

// KeepAliveOptions are what the keep-alive switch writes to a host: a
// keep-alive message every 60 seconds, and give up after 3 go unanswered.
var KeepAliveOptions = []Option{
	{Keyword: "ServerAliveInterval", Args: []string{"60"}},
	{Keyword: "ServerAliveCountMax", Args: []string{"3"}},
}

// SetKeepAlive returns a copy of f with keep-alive switched on or off for
// name, which must be in f.
func (f *File) SetKeepAlive(name string, on bool) (*File, error) {
	if _, err := f.hostBlock(name); err != nil {
		return nil, err
	}
	if on {
		return f.SetHost(name, KeepAliveOptions, nil)
	}
	return f.SetHost(name, nil, []string{"ServerAliveInterval", "ServerAliveCountMax"})
}

// KeepAlive reports whether name's block in f has keep-alive on (both
// lines, as the switch writes them).
func (f *File) KeepAlive(name string) bool {
	opts, err := f.HostOptions(name)
	if err != nil {
		return false
	}
	got := map[string]string{}
	for _, o := range opts {
		got[strings.ToLower(o.Keyword)] = strings.Join(o.Args, " ")
	}
	return got["serveraliveinterval"] == "60" && got["serveralivecountmax"] == "3"
}

// IdentityOptions make ssh offer identityFile's key (a public key file is
// enough when the agent holds the private half) from the agent at
// agentSock, and with IdentitiesOnly no other key the agent holds. ssh adds
// IdentityFile up, so on the command line (first) these come before, but do
// not remove, IdentityFile lines the user's config has for the host; ssh
// offers those after this key. Unlike IdentityAgent, IdentityFile is
// expanded by ssh for % tokens too, so both are escaped.
func IdentityOptions(identityFile, agentSock string) ([]Option, error) {
	if hasControl(identityFile) || strings.Contains(identityFile, "${") {
		return nil, fmt.Errorf("identity file %q cannot be written in ssh_config (a control character or ${)", identityFile)
	}
	opts := []Option{
		{Keyword: "IdentityFile", Args: []string{EscapePercent(identityFile)}},
		{Keyword: "IdentitiesOnly", Args: []string{"yes"}},
	}
	if agentSock != "" {
		a, err := AgentOption(agentSock)
		if err != nil {
			return nil, err
		}
		opts = append(opts, a)
	}
	return opts, nil
}
