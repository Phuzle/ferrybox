package docker

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Colima runs Docker in a Lima virtual machine. One ssh process on the Mac
// (its "master") carries Docker's socket and every published port there. When
// it dies, say because the app that started Colima was force-quit, Docker and
// the containers go on and nothing on the Mac reaches them. Lima does not
// start it again; it does go on using a new one at the same place.
//
// Reconnect starts a new one and puts the socket and ports back on it. No
// container notices.

// Lima is one virtual machine of Colima's.
type Lima struct {
	Dir      string // ~/.colima/_lima/colima
	Instance string // colima, or colima-<profile>

	run  func(ctx context.Context, name string, args ...string) (string, error)
	kill func(pid int) error
}

// NewLima is the machine whose files are in dir.
func NewLima(dir string) *Lima {
	return &Lima{Dir: dir, Instance: filepath.Base(dir), run: runCommand, kill: killProcess}
}

// Reconnected is what Reconnect did.
type Reconnected struct {
	// NewConnection: the ssh connection was gone or stuck, and is new.
	NewConnection bool     `json:"new_connection"`
	Sockets       []string `json:"sockets"`
	// Ports lead into the machine again; Lost could not be brought back, each
	// with the reason.
	Ports []string `json:"ports"`
	Lost  []string `json:"lost"`
}

// How long each step may take. A stuck master takes a command and never
// answers.
const (
	muxWait   = 5 * time.Second
	loginWait = 15 * time.Second
)

// Reconnect makes the way from this Mac to Docker work again. It restarts
// nothing in the machine. Run it only when Docker does not answer here and
// does in there.
func (l *Lima) Reconnect(ctx context.Context) (Reconnected, error) {
	did := Reconnected{Sockets: []string{}, Ports: []string{}, Lost: []string{}}
	sockets, err := l.sockets()
	if err != nil {
		return did, err
	}
	// Over a connection of its own: it says whether ssh gets in at all, before
	// anything is touched.
	listening, err := l.guest(ctx, "ss -H -ltn")
	if err != nil {
		return did, fmt.Errorf("the virtual machine cannot be reached over ssh: %w", err)
	}
	if _, err := l.master(ctx, "check"); err != nil {
		if err := l.newMaster(ctx); err != nil {
			return did, err
		}
		did.NewConnection = true
	}
	for _, s := range sockets {
		route := s.host + ":" + s.guest
		// The master may still have the route while its file is gone. It would
		// then say yes to a second one and do nothing.
		_, _ = l.master(ctx, "cancel", "-L", route)
		if err := os.Remove(s.host); err != nil && !errors.Is(err, os.ErrNotExist) {
			return did, err
		}
		if _, err := l.master(ctx, "forward", "-L", route); err != nil {
			return did, fmt.Errorf("could not bring %s back: %w", s.host, err)
		}
		did.Sockets = append(did.Sockets, s.host)
	}
	for _, addr := range guestPorts(listening) {
		if portTaken(ctx, addr) {
			// Lima, or a repair before this one, was first; else it is another
			// program's, and was before.
			continue
		}
		if _, err := l.master(ctx, "forward", "-L", addr+":"+addr); err != nil {
			did.Lost = append(did.Lost, addr+": "+err.Error())
			continue
		}
		did.Ports = append(did.Ports, addr)
	}
	return did, nil
}

func (l *Lima) config() string  { return filepath.Join(l.Dir, "ssh.config") }
func (l *Lima) control() string { return filepath.Join(l.Dir, "ssh.sock") }
func (l *Lima) host() string    { return "lima-" + l.Instance }

// guest runs a shell command in the machine, over a connection of its own:
// the shared one may be what is broken, and ferrybox must not come to own it
// by accident.
func (l *Lima) guest(ctx context.Context, command string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, loginWait)
	defer cancel()
	return l.run(ctx, "ssh", "-F", l.config(), "-o", "ControlMaster=no", "-o", "ControlPath=none", "-o", "BatchMode=yes",
		"-o", "ConnectTimeout=8", l.host(), command)
}

// master tells the shared connection to do something.
func (l *Lima) master(ctx context.Context, what string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, muxWait)
	defer cancel()
	return l.run(ctx, "ssh", append(append([]string{"-F", l.config(), "-O", what}, args...), l.host())...)
}

// newMaster starts the shared connection where Lima looks for it. It goes on
// when ferrybox ends: ssh -f is a process of its own.
func (l *Lima) newMaster(ctx context.Context) error {
	// One that is stuck keeps the ports it has.
	pids, err := l.masters(ctx)
	if err != nil {
		return err
	}
	for _, pid := range pids {
		if err := l.kill(pid); err != nil {
			return fmt.Errorf("could not end the stuck ssh connection (process %d): %w", pid, err)
		}
	}
	if err := os.Remove(l.control()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, loginWait)
	defer cancel()
	_, err = l.run(ctx, "ssh", append(l.masterArgs(), "-o", "ConnectTimeout=8", "-o", "ServerAliveInterval=15", "-fN", l.host())...)
	if err == nil {
		return nil
	}
	// Another command of Lima's may have started one in the meantime.
	if _, again := l.master(ctx, "check"); again == nil {
		return nil
	}
	return fmt.Errorf("could not open a new ssh connection to the virtual machine: %w", err)
}

func (l *Lima) masterArgs() []string { return []string{"-F", l.config(), "-o", "ControlMaster=yes"} }

// masters are the processes that hold the shared connection: ssh calls itself
// "ssh: <control path> [mux]" when it went to the background by itself, and
// one of ours keeps its command line.
func (l *Lima) masters(ctx context.Context) ([]int, error) {
	out, err := l.run(ctx, "ps", "-x", "-ww", "-o", "pid=,command=")
	if err != nil {
		return nil, fmt.Errorf("could not list the processes: %w", err)
	}
	theirs, ours := "ssh: "+l.control()+" ", "ssh "+strings.Join(l.masterArgs(), " ")+" "
	var pids []int
	for line := range strings.Lines(out) {
		pid, command, ok := strings.Cut(strings.TrimSpace(line), " ")
		if command = strings.TrimSpace(command) + " "; !ok || !strings.HasPrefix(command, theirs) && !strings.HasPrefix(command, ours) {
			continue
		}
		if n, err := strconv.Atoi(pid); err == nil && n > 1 {
			pids = append(pids, n)
		}
	}
	return pids, nil
}

type socketRoute struct{ host, guest string }

// sockets are the ones Lima forwards, by its own file: Docker's, and
// containerd's. The file is Colima's to write and always looks the same, so
// its lines are enough.
func (l *Lima) sockets() ([]socketRoute, error) {
	b, err := os.ReadFile(filepath.Join(l.Dir, "lima.yaml"))
	if err != nil {
		return nil, err
	}
	var routes []socketRoute
	var guest string
	docker := false
	for s := bufio.NewScanner(bytes.NewReader(b)); s.Scan(); {
		line := strings.TrimPrefix(strings.TrimSpace(s.Text()), "- ")
		key, value, _ := strings.Cut(line, ":")
		value = strings.Trim(strings.TrimSpace(value), `"'`)
		switch key {
		case "guestSocket":
			guest = value
		case "hostSocket":
			if filepath.IsAbs(guest) && filepath.IsAbs(value) {
				routes = append(routes, socketRoute{host: value, guest: guest})
				docker = docker || strings.HasSuffix(guest, "/docker.sock")
			}
			guest = ""
		}
	}
	if !docker {
		return nil, errors.New("Lima's settings do not say where Docker's socket goes")
	}
	return routes, nil
}

// guestPorts are the addresses Lima forwards, out of what `ss -H -ltn` says is
// listened to in there: as Colima sets it, a port for all addresses is one for
// all here too, and a local one is local.
func guestPorts(ss string) []string {
	var addrs []string
	seen := map[string]bool{}
	for line := range strings.Lines(ss) {
		f := strings.Fields(line)
		if len(f) < 4 {
			continue
		}
		i := strings.LastIndexByte(f[3], ':')
		if i < 0 {
			continue
		}
		ip, port := strings.Trim(f[3][:i], "[]"), f[3][i+1:]
		switch ip {
		case "127.0.0.1":
		case "0.0.0.0", "*", "::":
			ip = "0.0.0.0"
		default: // the resolver at 127.0.0.53, or the machine's own networks
			continue
		}
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 || n == 22 {
			continue // 22 is the machine's own ssh
		}
		if addr := net.JoinHostPort(ip, port); !seen[addr] {
			seen[addr] = true
			addrs = append(addrs, addr)
		}
	}
	return addrs
}

// portTaken says whether something on this computer listens there. It asks for
// the local address only, as portBusy does, and not for IPv6: the way in is
// IPv4, and a program on ::1 is not in its way.
func portTaken(ctx context.Context, addr string) bool {
	_, port, _ := net.SplitHostPort(addr)
	addr = net.JoinHostPort("127.0.0.1", port)
	if ln, err := net.Listen("tcp4", addr); err == nil {
		ln.Close()
	} else if errors.Is(err, syscall.EADDRINUSE) {
		return true
	}
	conn, err := (&net.Dialer{Timeout: 300 * time.Millisecond}).DialContext(ctx, "tcp4", addr)
	if err != nil {
		return false
	}
	conn.Close()
	return true
}

// runCommand runs a program without a terminal or input. The error has what
// it said.
func runCommand(ctx context.Context, name string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, name, args...)
	// ssh -f keeps the output open in the background: do not wait for that.
	cmd.WaitDelay = time.Second
	var out, said bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &said
	err := cmd.Run()
	if ctx.Err() != nil {
		return "", fmt.Errorf("%s did not answer in time", name)
	}
	if err != nil && !errors.Is(err, exec.ErrWaitDelay) {
		if line := lastLine(said.String()); line != "" {
			return "", errors.New(line)
		}
		return "", err
	}
	return out.String(), nil
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	return strings.TrimSpace(s[strings.LastIndexByte(s, '\n')+1:])
}

func killProcess(pid int) error {
	p, err := os.FindProcess(pid)
	if err != nil {
		return err
	}
	if err := p.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
		return err
	}
	return nil
}
