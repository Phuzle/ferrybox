package monitor

import (
	"cmp"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	keystore "github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/remotesh"
	"github.com/Phuzle/ferrybox/internal/selfupdate"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// Scripts are what ferrybox runs on a server to put the probe there. The
// probe's own package has them (internal/probe/unit).
type Scripts interface {
	// Check is run by the ssh user and only looks. ParseCheck reads its
	// answer, which can have other things before.
	Check() string
	ParseCheck(out string) (Found, error)
	// Install is run by root: it takes the program from the folder in.Dir,
	// where it is called Upload and has that SHA-256, and starts it.
	// Afterwards in.User may leave a Config for it in the seat. It also
	// updates one that is there, and switches the part for health checks on
	// or off.
	Install(in Install) string
	// Remove is run by root, and takes everything away again.
	Remove() string
	// Leave is run by root, and takes a seat away, or everything if there are
	// no others. shared: it had none, and its Config is in the folder for
	// those.
	Leave(seat string, shared bool) string
	// PutConfig is run by the ssh user: it takes a sealed Config from its
	// input, for a seat, or without one for a probe that has none. It exits
	// with NoPlace if that user cannot leave one there.
	PutConfig(seat string) string
	// Step says which step a line of the first two begins.
	Step(line string) (string, bool)
	// Files is what Install puts on a server.
	Files(health bool) []File
}

// NoPlace is an exit code of Scripts.PutConfig.
const NoPlace = 3

// Install is what Scripts.Install is told.
type Install struct {
	Dir, SHA256 string
	User        string // that ferrybox logs in as
	Health      bool
	Seat        string
	// Keep leaves the program there as it is: Dir and SHA256 are empty.
	Keep bool
	// Shared: the Config in the folder for those without a seat is our own.
	Shared bool
}

// Found is what Check saw.
type Found struct {
	OS, Kernel string
	Arch       string // as Go names it
	Systemd    int    // its version, 0 for none
	Root       string // Check.Root
	Docker     bool
	// Reason is why the probe cannot run there: a Code, "" when it can.
	Reason string
}

// Upload is the program's name in the upload folder.
const Upload = "ferrybox-probe.gz"

// Steps of a Job. Scripts.Step tells those between check and read.
const (
	stepCheck  = "check"
	stepCopy   = "copy"
	stepUser   = "user"
	stepStart  = "start"
	stepRead   = "read"
	stepLast   = "last"
	stepStop   = "stop"
	stepRemove = "remove"
	stepStays  = "stays" // others use it
)

const lookFor = 45 * time.Second

// lookScript goes before Scripts.Check: what only ferrybox wants to know. It
// changes nothing.
func lookScript(seat string) string {
	return probe.SeatEnv + "=" + seat + "; export " + probe.SeatEnv + "\n" + lookText
}

var lookText = `n=no
if command -v docker >/dev/null 2>&1; then
	t=; command -v timeout >/dev/null 2>&1 && t='timeout 10'
	$t docker ps -q >/dev/null 2>&1 </dev/null && n=yes
fi
printf '\nferrybox-look\nkind=%s\nuser=%s\nnames=%s\n' "$(uname -s)" "$(id -un)" "$n"
if [ -x ` + probe.Program + ` ]; then printf 'probe=%s\n' "$(` + probe.Program + ` read -since 99999999999 2>/dev/null </dev/null | head -n 1)"; fi
printf 'looked=yes\n'
`

// seen is what a look says beside the Check.
type seen struct {
	Check
	kind   string
	reason string
	head   *probe.Head // of a probe that is there already
}

func parseLook(out string, parse func(string) (Found, error)) (seen, error) {
	var l seen
	_, out, ok := strings.Cut(out, "\nferrybox-look\n")
	if !ok {
		return l, errGarbage
	}
	mine, theirs, ok := strings.Cut(out, "looked=yes\n")
	if !ok {
		return l, errCut
	}
	for line := range strings.Lines(mine) {
		k, v, _ := strings.Cut(strings.TrimRight(line, "\r\n"), "=")
		switch k {
		case "kind":
			l.kind = clean(v, 40)
		case "user":
			l.User = clean(v, 64)
		case "names":
			l.Names = v == "yes"
		case "probe":
			var x probe.Line
			if json.Unmarshal([]byte(v), &x) == nil && x.Head != nil && checkHead(x.Head) == nil {
				l.head, l.Installed, l.Check.Health = x.Head, x.Head.Version, x.Head.Health
				l.Others = othersOf(x.Head.Others, 0)
			}
		}
	}
	f, err := parse(theirs)
	if err != nil {
		if l.kind != "Linux" {
			return l, nil // that is answer enough
		}
		return l, errGarbage
	}
	l.OS, l.Kernel, l.Arch = clean(f.OS, 80), clean(f.Kernel, 80), clean(f.Arch, 20)
	l.Systemd, l.Root, l.Docker, l.reason = f.Systemd, f.Root, f.Docker, f.Reason
	return l, nil
}

// judge says whether the probe can run there, and why not.
func (l *seen) judge(host string, build bool) {
	no := func(code, format string, a ...any) { l.Code, l.Reason = code, fmt.Sprintf(format, a...) }
	what := cmp.Or(l.OS, l.kind, "another system")
	switch {
	case l.kind != "Linux":
		no(CodeOS, "%s does not run Linux. Monitoring works on Linux only.", host)
	case l.reason == CodeNoSystemd:
		no(CodeNoSystemd, "%s runs %s without systemd. ferrybox uses systemd to start the program and to hold it to its limits, and does not install it without them.", host, what)
	case l.reason == CodeOS:
		no(CodeOS, "%s runs %s. ferrybox puts its program only on systems that it was tested on: Ubuntu 22.04 and newer, and Debian 12 and newer.", host, what)
	case l.reason == CodeArch:
		no(CodeArch, "%s has a processor of the kind %s. The program is made for x86-64 and ARM64 only.", host, l.Arch)
	case l.reason == CodeOldKernel:
		no(CodeOldKernel, "%s runs %s with the kernel %s, set up in a way that is too old: the program could not be held to its limits there.", host, what, l.Kernel)
	case l.reason != "":
		no(clean(l.reason, 40), "ferrybox cannot put its program on %s, which runs %s.", host, what)
	case !plainUser.MatchString(l.User):
		no(CodeNoRoot, "The user you log in as on %s has a name that ferrybox cannot use.", host)
	case l.Root != "root" && l.Root != "free" && l.Root != "password":
		no(CodeNoRoot, "%s may not become root on %s. Switching on needs that once, to install the program: log in as root, or as a user who can use sudo.", l.User, host)
	case !build:
		no(CodeNoProbe, "This build of ferrybox has no probe in it for %s. Releases have it.", l.Arch)
	default:
		l.Can = true
	}
}

// keeps says whether the program that is there stays as it is, because others
// may use it: it is newer than ours, or the same and it runs. An older one in
// its place would take away what theirs can do.
func (s *Service) keeps(l seen) bool {
	h := l.head
	switch {
	case h == nil || !h.Seats || h.Protocol < probe.Protocol:
		return false
	case selfupdate.Newer(h.Version, s.Version):
		return true
	}
	return selfupdate.Same(h.Version, s.Version) && h.Now.Sub(h.Alive) <= deadAfter
}

// programSize is how large a program is that is packed with gzip: its last
// four bytes say so.
func programSize(packed []byte) int64 {
	if len(packed) < 18 {
		return int64(len(packed))
	}
	return int64(binary.LittleEndian.Uint32(packed[len(packed)-4:]))
}

// lookAt logs in to host and looks.
func (s *Service) lookAt(ctx context.Context, host string) (seen, error) {
	ctx, cancel := context.WithTimeout(ctx, lookFor)
	defer cancel()
	if s.Scripts == nil {
		return seen{}, refuse(http.StatusConflict, CodeNoProbe, "This build of ferrybox has no probe in it. Releases have it.")
	}
	out, err := s.ssh().text(ctx, host, lookScript(s.seat)+s.Scripts.Check(), nil)
	if err != nil {
		return seen{}, err
	}
	l, err := parseLook(out, s.Scripts.ParseCheck)
	if err != nil {
		return l, err
	}
	data, _, ok := s.binary(l.Arch)
	l.Size, l.Files = programSize(data), s.Scripts.Files(l.Docker)
	l.judge(host, ok)
	l.Joins = l.Can && s.keeps(l)
	return l, nil
}

// Errors of becoming root.
var (
	errWrongPassword = errors.New("sudo did not take the password")
	errNotAllowed    = errors.New("sudo does not let this user become root")
)

const rootMark = "ferrybox-root"

// asRoot has root run a script on host. how is Check.Root, password what sudo
// is told; it is only sent when sudo asks. The script gets no input.
func (s *Service) asRoot(ctx context.Context, host, how string, password []byte, script string, out *limited) error {
	script = "exec </dev/null; echo; echo " + rootMark + "\n" + script
	var in io.Reader
	switch how {
	case "root":
	case "free":
		script = "exec sudo -n sh -c " + remotesh.Quote(script) + " ferrybox"
	case "password":
		// -k: always ask, whatever sudo remembers. The password goes in as
		// the only line of its input, never on a command line.
		script = "exec sudo -k -S sh -c " + remotesh.Quote(script) + " ferrybox"
		line := append(append([]byte{}, password...), '\n')
		defer keystore.Wipe(line)
		in = &once{b: line}
	default:
		return errNotAllowed
	}
	err := s.ssh().run(ctx, host, script, in, out)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if strings.Contains(out.String(), "\n"+rootMark+"\n") {
		return err
	}
	var e *sshError
	if how == "root" || !errors.As(err, &e) || e.code == 255 || e.code < 0 {
		if err == nil {
			err = errGarbage
		}
		return err
	}
	said := strings.ToLower(e.said)
	if how == "password" && !strings.Contains(said, "sudoers") && !strings.Contains(said, "not allowed") && !strings.Contains(said, "may not run") {
		return errWrongPassword
	}
	return errNotAllowed
}

// once is a reader of b that does not copy it anywhere.
type once struct{ b []byte }

func (o *once) Read(p []byte) (int, error) {
	if len(o.b) == 0 {
		return 0, io.EOF
	}
	n := copy(p, o.b)
	o.b = o.b[n:]
	return n, nil
}

const (
	passwordFor   = 10 * time.Minute
	passwordTries = 3
)

// Asker asks the user for a password that a job needs. *sshm.Askpass is one.
type Asker interface {
	Hold(ctx context.Context, host, job, text string, wait time.Duration, shown func(sshm.PromptView)) ([]byte, error)
}

// password asks for the sudo password and tries it, so that a wrong one is
// known before anything is changed. The caller wipes it.
func (s *Service) password(ctx context.Context, host, user string, shown func(*Prompt)) ([]byte, error) {
	if s.Askpass == nil {
		return nil, errNotAllowed
	}
	text := fmt.Sprintf("The password of %s on %s, for sudo.", user, host)
	for try := 1; ; try++ {
		pw, err := s.Askpass.Hold(ctx, host, "monitoring", text, passwordFor, func(p sshm.PromptView) { shown(&Prompt{ID: p.ID, Text: p.Text, Expires: p.Expires}) })
		shown(nil)
		if err != nil {
			return nil, err
		}
		tctx, cancel := context.WithTimeout(ctx, lookFor)
		err = s.asRoot(tctx, host, "password", pw, "true", &limited{most: mostText})
		cancel()
		if err == nil {
			return pw, nil
		}
		keystore.Wipe(pw)
		if !errors.Is(err, errWrongPassword) || try == passwordTries {
			return nil, err
		}
		text = fmt.Sprintf("That was not it. The password of %s on %s, for sudo.", user, host)
	}
}
