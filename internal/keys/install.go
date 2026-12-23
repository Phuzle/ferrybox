package keys

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Remote says how to reach servers: the system ssh, with the user's own
// config, agent and prompts (a password prompt goes to the terminal, not to
// stdin, which carries the key).
type Remote struct {
	// SSH is the ssh binary; "" means "ssh" on PATH.
	SSH string
	// Args are extra ssh options placed before the destination (tests point
	// at their own known_hosts and identity). Never StrictHostKeyChecking=no.
	Args []string
	// Stderr also gets ssh's own messages; nil discards them.
	Stderr io.Writer
	// Env is added to ssh's environment, e.g. the daemon's askpass, so a
	// password or host-key question is held for the user (sshm.Askpass).
	Env []string
	// Started gets ssh's pid once it runs, Exited is called when it has
	// exited (the pid is free from then on). Both may be nil.
	Started func(pid int)
	Exited  func()
}

// InstallResult says what install or uninstall did on the server.
type InstallResult string

const (
	Added   InstallResult = "added"   // the key line was appended
	Present InstallResult = "present" // the key was already there; nothing changed
	Removed InstallResult = "removed" // the key's line was removed
	Absent  InstallResult = "absent"  // the key was not there; nothing changed
)

// Errors from Install and Uninstall.
var (
	// ErrLastKey: uninstall would leave authorized_keys with no key, which
	// can lock you out. Use force to remove it anyway.
	ErrLastKey = errors.New("keys: that is the last key in the server's authorized_keys")
	// ErrBadDestination: the host is empty or starts with "-".
	ErrBadDestination = errors.New("keys: invalid host")
)

// HostKeyChangedError: the server's host key differs from the one in
// known_hosts. Nothing was changed on the server.
type HostKeyChangedError struct {
	Host  string
	Known []string // fingerprints in known_hosts for the host, "SHA256:…"
	Now   string   // fingerprint the server sent; "" if ssh did not say
	Name  string   // the known_hosts name of the host, for ssh-keygen -R
}

func (e *HostKeyChangedError) Error() string {
	known := "unknown"
	if len(e.Known) > 0 {
		known = strings.Join(e.Known, ", ")
	}
	now := e.Now
	if now == "" {
		now = "unknown (see ssh's message above)"
	}
	msg := fmt.Sprintf("the host key of %s has CHANGED; ferrybox stopped and changed nothing.\n"+
		"  known:  %s\n  now:    %s\n"+
		"This can mean someone is intercepting the connection. If the server was rebuilt, check the new fingerprint "+
		"with its admin, then remove the old entry with: ssh-keygen -R %q", e.Host, known, now, firstNonEmpty(e.Name, e.Host))
	return msg
}

// Install appends k's public key to ~/.ssh/authorized_keys on host (a
// destination as ssh takes it: an alias, user@host, or ssh://user@host:port),
// creating ~/.ssh (0700) and the file (0600) if missing. Installing a key
// that is already there changes nothing. The host is recorded on the key.
func (m *Manager) Install(ctx context.Context, k Key, host string, r Remote) (InstallResult, error) {
	res, err := r.run(ctx, host, "install", k)
	if err != nil {
		return "", err
	}
	if res != Added && res != Present {
		return "", fmt.Errorf("keys: install on %s: unexpected answer %q", host, res)
	}
	// One host, not the whole key from before ssh ran: another install
	// of this key (or a rename) may have changed it meanwhile.
	if err := m.Repo.AddHost(k.ID, host); err != nil {
		return res, fmt.Errorf("keys: installed on %s, but recording the host failed: %w", host, err)
	}
	return res, nil
}

// Uninstall removes exactly k's line (lines with k's type and key) from
// ~/.ssh/authorized_keys on host and nothing else. It refuses with
// ErrLastKey when no key would be left, unless force. The host is removed
// from the key's hosts.
func (m *Manager) Uninstall(ctx context.Context, k Key, host string, force bool, r Remote) (InstallResult, error) {
	mode := "uninstall"
	if force {
		mode = "uninstall-force"
	}
	res, err := r.run(ctx, host, mode, k)
	if err != nil {
		return "", err
	}
	if res != Removed && res != Absent {
		return "", fmt.Errorf("keys: uninstall on %s: unexpected answer %q", host, res)
	}
	if err := m.Repo.RemoveHost(k.ID, host); err != nil {
		return res, fmt.Errorf("keys: removed from %s, but updating the key's hosts failed: %w", host, err)
	}
	return res, nil
}

var resultRe = regexp.MustCompile(`(?m)^ferrybox:([a-z]+)\s*$`)

// run runs the remote script for mode on host with k's public key on stdin
// and returns the script's answer.
func (r Remote) run(ctx context.Context, host, mode string, k Key) (InstallResult, error) {
	if err := checkDestination(host); err != nil {
		return "", err
	}
	line := strings.TrimSpace(k.PublicKey)
	if line == "" || strings.ContainsAny(line, "\r\n") {
		return "", fmt.Errorf("keys: %q has no usable public key", k.Name)
	}
	stdout, stderr, runErr := r.ssh(ctx, host, remoteCommand(mode), line+"\n")
	answer := ""
	if all := resultRe.FindAllStringSubmatch(stdout, -1); len(all) > 0 {
		answer = all[len(all)-1][1]
	}
	switch answer {
	case "added", "present", "removed", "absent":
		if runErr == nil {
			return InstallResult(answer), nil
		}
	case "last":
		return "", fmt.Errorf("%w on %s: removing %q would leave no key, which can lock you out (use -force to remove it anyway)", ErrLastKey, host, k.Name)
	case "link":
		return "", fmt.Errorf("keys: on %s, ~/.ssh/authorized_keys is a symlink; ferrybox will not replace it, so remove %q's line by hand", host, k.Name)
	case "badkey":
		return "", fmt.Errorf("keys: the server did not accept %q's public key line", k.Name)
	}
	if hk := r.hostKeyChanged(ctx, host, stderr); hk != nil {
		return "", hk
	}
	msg := lastLines(stderr, 3)
	if runErr == nil {
		return "", fmt.Errorf("keys: %s: no answer from the server's script (is sh there?)%s", host, msg)
	}
	return "", fmt.Errorf("keys: ssh %s: %v%s", host, runErr, msg)
}

func checkDestination(host string) error {
	if host == "" || strings.HasPrefix(host, "-") || strings.ContainsAny(host, " \t\r\n") {
		return fmt.Errorf("%w: %q", ErrBadDestination, host)
	}
	return nil
}

// command is the ssh that runs remote on host, with r's options, prompts
// and a host key check at least as strict as the user's.
func (r Remote) command(ctx context.Context, host, remote string) *exec.Cmd {
	args := []string{"-T", "-o", "RequestTTY=no", "-o", "LogLevel=ERROR"}
	if looseHostKeys(r.sshConfig(ctx, host)["stricthostkeychecking"]) {
		// Only ever tighten: a user's "yes" stays yes.
		args = append(args, "-o", "StrictHostKeyChecking=ask")
	}
	args = append(append(args, r.Args...), "--", host, remote)
	cmd := exec.CommandContext(ctx, firstNonEmpty(r.SSH, "ssh"), args...)
	if len(r.Env) > 0 {
		cmd.Env = append(os.Environ(), r.Env...)
	}
	return cmd
}

// start starts cmd and tells r.Started; the func it returns waits for it
// and tells r.Exited.
func (r Remote) start(cmd *exec.Cmd) (wait func() error, err error) {
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	if r.Started != nil {
		r.Started(cmd.Process.Pid)
	}
	return func() error {
		err := cmd.Wait()
		if r.Exited != nil {
			r.Exited()
		}
		return err
	}, nil
}

// ssh runs remote on host with stdin and returns what it wrote.
func (r Remote) ssh(ctx context.Context, host, remote, stdin string) (stdout, stderr string, err error) {
	var outb, errb bytes.Buffer
	cmd := r.command(ctx, host, remote)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = strings.NewReader(stdin), &outb, &errb
	if r.Stderr != nil {
		cmd.Stderr = io.MultiWriter(&errb, r.Stderr)
	}
	wait, err := r.start(cmd)
	if err == nil {
		err = wait()
	}
	return outb.String(), errb.String(), err
}

func lastLines(s string, n int) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	if len(lines) == 1 && lines[0] == "" {
		return ""
	}
	if len(lines) > n {
		lines = lines[len(lines)-n:]
	}
	return "\n  " + strings.Join(lines, "\n  ")
}

var fingerprintRe = regexp.MustCompile(`SHA256:[A-Za-z0-9+/]{43}`)

// hostKeyChanged reads ssh's stderr for OpenSSH's changed host key warning
// and, if found, looks up the known fingerprints for host.
func (r Remote) hostKeyChanged(ctx context.Context, host, stderr string) *HostKeyChangedError {
	if !strings.Contains(stderr, "REMOTE HOST IDENTIFICATION HAS CHANGED") &&
		!strings.Contains(stderr, "HOST KEY HAS CHANGED") {
		return nil
	}
	e := &HostKeyChangedError{Host: host}
	if i := strings.Index(stderr, "sent by the remote host is"); i >= 0 {
		e.Now = fingerprintRe.FindString(stderr[i:])
	}
	e.Name, e.Known = r.knownFingerprints(ctx, host)
	return e
}

// sshConfig is `ssh -G` for host with r.Args: what ssh will use, keywords
// in lower case, first value of each (nil if ssh -G fails).
func (r Remote) sshConfig(ctx context.Context, host string) map[string]string {
	bin := firstNonEmpty(r.SSH, "ssh")
	args := append(append([]string{"-G"}, r.Args...), "--", host)
	out, err := exec.CommandContext(ctx, bin, args...).Output()
	if err != nil {
		return nil
	}
	cfg := map[string]string{}
	for _, l := range strings.Split(string(out), "\n") {
		if key, val, ok := strings.Cut(strings.TrimSpace(l), " "); ok {
			if _, seen := cfg[key]; !seen {
				cfg[key] = val
			}
		}
	}
	return cfg
}

// looseHostKeys reports whether a StrictHostKeyChecking value (as ssh -G
// prints it) would accept a new or changed host key without asking, or is
// unknown: then ferrybox asks for "ask".
func looseHostKeys(v string) bool {
	switch strings.ToLower(v) {
	case "true", "yes", "ask":
		return false
	}
	return true
}

// knownFingerprints asks `ssh -G` how host is named in known_hosts and
// which files those are, then `ssh-keygen -F -l` for the fingerprints.
func (r Remote) knownFingerprints(ctx context.Context, host string) (string, []string) {
	cfg := r.sshConfig(ctx, host)
	name := firstNonEmpty(cfg["hostkeyalias"], cfg["hostname"])
	if name == "" {
		return "", nil
	}
	if p := cfg["port"]; p != "" && p != "22" {
		name = "[" + name + "]:" + p
	}
	home, _ := os.UserHomeDir()
	var fps []string
	for _, f := range strings.Fields(cfg["userknownhostsfile"]) {
		if strings.HasPrefix(f, "~/") && home != "" {
			f = filepath.Join(home, f[2:])
		}
		out, err := exec.CommandContext(ctx, "ssh-keygen", "-F", name, "-l", "-f", f).Output()
		if err != nil {
			continue
		}
		for _, fp := range fingerprintRe.FindAllString(string(out), -1) {
			if !slices.Contains(fps, fp) {
				fps = append(fps, fp)
			}
		}
	}
	return name, fps
}
