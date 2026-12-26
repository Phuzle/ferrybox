package docker

import (
	"bytes"
	"cmp"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/remotesh"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// sshTool runs the user's own ssh, with the user's own settings for the host.
type sshTool struct {
	prog string   // "" is ssh
	args []string // before ferrybox's own; tests pass -F
}

func (t sshTool) program() string { return cmp.Or(t.prog, "ssh") }

// options go before the host. The first value of an option wins, so these also
// undo what the user's settings may have for the host: the connection is
// ferrybox's own, asks nobody anything, and gives the server nothing.
func (t sshTool) options() []string {
	return append(append([]string{}, t.args...),
		"-T",
		"-o", "BatchMode=yes",
		"-o", "ControlMaster=no", "-o", "ControlPath=none",
		"-o", "ConnectTimeout=15",
		"-o", "ServerAliveInterval=15", "-o", "ServerAliveCountMax=3",
		"-o", "ForwardAgent=no", "-o", "ForwardX11=no", "-o", "Tunnel=no",
		"-o", "PermitLocalCommand=no", "-o", "RemoteCommand=none")
}

// env keeps ssh from asking in a window: there is nobody to answer.
func (t sshTool) env() []string { return append(os.Environ(), "SSH_ASKPASS_REQUIRE=never") }

// sshError is an ssh that did not do what it should.
type sshError struct {
	code int    // of the command; 255 and -1 are ssh's own
	said string // all it said
}

func (e *sshError) Error() string { return sshReason(e.said) }

// sshReason is what ssh said last. It says other things before.
func sshReason(said string) string {
	reason := ""
	for line := range strings.Lines(said) {
		line = strings.TrimSpace(line)
		if line != "" && !strings.HasPrefix(line, "debug") && !strings.HasPrefix(line, "Authenticat") && !strings.HasPrefix(line, "**") {
			reason = line
		}
	}
	return cmp.Or(cut(cleanText(reason), 200), "ssh ended without a reason")
}

// script runs a short POSIX script on host and gives back what it wrote. Its
// login shell can be any.
func (t sshTool) script(ctx context.Context, host, script string) (string, error) {
	line, err := remotesh.Command(script)
	if err != nil {
		return "", err
	}
	// Its own port forwards are for the user's own ssh.
	args := append(t.options(), "-o", "ClearAllForwardings=yes", "--", host, line)
	cmd := exec.Command(t.program(), args...)
	var out, said lockedBuffer
	cmd.Stdout, cmd.Stderr, cmd.Env = &out, &said, t.env()
	sshm.ProcessGroup(cmd)
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("ssh could not be started: %w", err)
	}
	ended := make(chan struct{})
	var failed error
	go func() { failed = cmd.Wait(); close(ended) }()
	select {
	case <-ended:
	case <-ctx.Done():
		sshm.StopGroup(cmd, ended)
		return "", ctx.Err()
	}
	var exit *exec.ExitError
	switch {
	case failed == nil, errors.Is(failed, exec.ErrWaitDelay):
		return out.String(), nil
	case errors.As(failed, &exit):
		return out.String(), &sshError{exit.ExitCode(), said.String()}
	}
	return "", failed
}

// lockedBuffer is written by a process that may outlive the wait for it. What
// is too much is dropped.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.b.Len() < 256<<10 {
		b.b.Write(p)
	}
	return len(p), nil
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// Why a server cannot be added: the codes of POST /v1/docker/places.
const (
	codeSSH          = "ssh"
	codePassword     = "needs_password"
	codeHostKey      = "host_key"
	codeNoDocker     = "no_docker"
	codeNoPermission = "no_permission"
	codeOldDocker    = "old_docker"
)

// sshProblem says in plain words why ssh did not get in to host.
func sshProblem(host string, err error) (code, why string) {
	var e *sshError
	if !errors.As(err, &e) {
		if errors.Is(err, context.DeadlineExceeded) {
			return codeSSH, host + " did not answer in time"
		}
		return codeSSH, "ssh to " + host + " failed: " + err.Error()
	}
	switch sshm.LoginError(e.said) {
	case "host_key":
		if strings.Contains(e.said, "IDENTIFICATION HAS CHANGED") {
			return codeHostKey, host + " shows another host key than before. If nobody set it up anew, somebody may be in between. Check it before you connect again"
		}
		return codeHostKey, "ssh does not know the host key of " + host + " yet. Connect once with `ssh " + host + "`, compare the key, and say yes"
	case "auth_failed":
		if said := strings.ToLower(e.said); strings.Contains(said, "password") || strings.Contains(said, "keyboard-interactive") {
			return codePassword, host + " asks for a password, and ferrybox cannot type one here. Put your key on the server first"
		}
		return codeSSH, host + " did not accept your key: " + e.Error()
	case "unreachable":
		return codeSSH, host + " cannot be reached: " + e.Error()
	}
	return codeSSH, "ssh to " + host + " failed: " + e.Error()
}

// serverLook is what a login on the server sees of its Docker, without asking
// Docker anything.
type serverLook struct {
	socket string // "" when there is none
	usable bool   // this user may use it
	client bool   // the docker program is there
	// answers: Docker answered the docker program there. Without the program
	// it is not known.
	answers bool
	user    string
}

// lookScript finds the socket: where the user's settings say, then where it is
// for everyone, then the user's own (rootless). One that this user may use
// goes first. If the docker program is there, it asks Docker for its version.
// It changes nothing.
const lookScript = `s=; use=no
for p in "${DOCKER_HOST#unix://}" /var/run/docker.sock "${XDG_RUNTIME_DIR:-/run/user/$(id -u)}/docker.sock"; do
  case $p in /*) ;; *) continue ;; esac
  [ -S "$p" ] || continue
  if [ -r "$p" ] && [ -w "$p" ]; then s=$p; use=yes; break; fi
  [ -n "$s" ] || s=$p
done
c=no; command -v docker >/dev/null 2>&1 && c=yes
a=no; if [ $use$c = yesyes ]; then
  t=; command -v timeout >/dev/null 2>&1 && t='timeout 10'
  [ -n "$($t docker -H "unix://$s" version -f '{{.Server.APIVersion}}' 2>/dev/null </dev/null)" ] && a=yes
fi
printf 'ferrybox-look\nsocket=%s\nuse=%s\nclient=%s\nanswers=%s\nuser=%s\n' "$s" "$use" "$c" "$a" "$(id -un)"`

const sshLookLimit = 40 * time.Second

func (t sshTool) look(ctx context.Context, host string) (serverLook, error) {
	ctx, cancel := context.WithTimeout(ctx, sshLookLimit)
	defer cancel()
	out, err := t.script(ctx, host, lookScript)
	if err != nil {
		return serverLook{}, err
	}
	// A login shell can say something of its own first.
	_, out, ok := strings.Cut(out, "ferrybox-look\n")
	if !ok {
		return serverLook{}, errors.New("its shell gave no answer")
	}
	var l serverLook
	for line := range strings.Lines(out) {
		name, value, _ := strings.Cut(strings.TrimRight(line, "\r\n"), "=")
		switch name {
		case "socket":
			l.socket = value
		case "use":
			l.usable = value == "yes"
		case "client":
			l.client = value == "yes"
		case "answers":
			l.answers = value == "yes"
		case "user":
			l.user = value
		}
	}
	if l.socket != "" && !plainPath.MatchString(l.socket) {
		return serverLook{}, errors.New("Docker's socket is at a path that ferrybox cannot use")
	}
	return l, nil
}

// plainUser is a login name that needs no quotes in a shell.
var plainUser = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9._-]*$`)

// permissionFix is the command that lets user use Docker.
func permissionFix(user string) string {
	if !plainUser.MatchString(user) {
		user = "$USER"
	}
	return "sudo usermod -aG docker " + user
}

// problem is what a look says is wrong; code is "" when nothing is.
func (l serverLook) problem(host string) (code, why string) {
	switch {
	case l.socket == "" && l.client:
		return codeNoDocker, "Docker is installed on " + host + ", but it does not run"
	case l.socket == "":
		return codeNoDocker, "There is no Docker on " + host
	case !l.usable:
		return codeNoPermission, "The user " + cmp.Or(cleanText(l.user), "you log in as") + " may not use Docker on " + host + ". Run this there, then try again: " + permissionFix(l.user)
	}
	return "", ""
}
