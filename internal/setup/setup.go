// Package setup installs ferrybox serve as a background service: a launchd
// agent on macOS, a systemd user unit on Linux. The rest of ferrybox setup
// (address, HTTPS, SSH, keys) lands here in later tasks.
//
// Service files are rendered from a Spec and every launchctl or systemctl
// call goes through a Runner, so tests check the files byte for byte and the
// commands with a fake, without touching the real service manager.
package setup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/ns"
)

// Spec describes the service to install.
type Spec struct {
	// Binary is the absolute path of the ferrybox executable the service runs.
	Binary string
	// Workspace is the daemon's workspace folder.
	Workspace string
	// Home is the user's home folder; service files go under it.
	Home string
	// ConfigHome is $XDG_CONFIG_HOME (Linux); empty means Home/.config.
	ConfigHome string
	// UID is the user's id, for launchd's gui/<uid> domain.
	UID int
	// User is the login name, for loginctl (Linux).
	User string
	// Namespace, when set, is put in the service's environment as
	// $FERRYBOX_NAMESPACE: for a binary run in a namespace other than its
	// own default (internal/ns). Empty leaves the binary's default.
	Namespace string
}

// Validate refuses paths a service file cannot hold safely: they must be
// absolute and free of control characters (a newline would start a new line
// in the systemd unit, adding settings of its own).
func (s Spec) Validate() error {
	for _, f := range []struct{ name, v string }{{"binary", s.Binary}, {"workspace", s.Workspace}, {"home", s.Home}} {
		if !filepath.IsAbs(f.v) {
			return fmt.Errorf("setup: %s path %q is not absolute", f.name, f.v)
		}
	}
	if s.Namespace != "" {
		if err := ns.Valid(s.Namespace); err != nil {
			return fmt.Errorf("setup: %w", err)
		}
	}
	for _, f := range []struct{ name, v string }{{"binary", s.Binary}, {"workspace", s.Workspace}, {"home", s.Home}, {"XDG_CONFIG_HOME", s.ConfigHome}, {"user", s.User}} {
		for _, r := range f.v {
			if r < 0x20 || r == 0x7f {
				return fmt.Errorf("setup: %s %q contains a control character", f.name, f.v)
			}
		}
	}
	return nil
}

// Args are the arguments the service passes to Binary.
func (s Spec) Args() []string {
	return []string{"serve", "-workspace", s.Workspace, "-quiet"}
}

// ServiceLogPath gets what the daemon writes to stdout and stderr before its
// own log is open (bad config, workspace locked).
func (s Spec) ServiceLogPath() string {
	return filepath.Join(s.Workspace, "logs", "service.log")
}

// State is what the service manager says about the service.
type State struct {
	Manager string `json:"manager"` // "launchd" or "systemd"
	Name    string `json:"name"`    // label or unit name
	Path    string `json:"path"`    // the service file
	// Installed means the service file exists.
	Installed bool `json:"installed"`
	// UpToDate means the file matches what setup would write now (same
	// binary, workspace and options).
	UpToDate bool `json:"up_to_date"`
	// Loaded means the service manager knows the service.
	Loaded  bool `json:"loaded"`
	Running bool `json:"running"`
	PID     int  `json:"pid,omitempty"`
	// Detail is the manager's own word for the state ("running", "inactive (dead)" …).
	Detail string `json:"detail,omitempty"`
	// Workspace is the workspace the installed file runs.
	Workspace string `json:"workspace,omitempty"`
}

// Summary is one line for ferrybox status.
func (st State) Summary() string {
	switch {
	case !st.Installed && !st.Loaded:
		return "not installed (run: ferrybox setup --service-only)"
	case !st.Installed:
		return "loaded but its file is gone (run: ferrybox setup --service-only)"
	case !st.Loaded:
		return "installed, not loaded (run: ferrybox setup --service-only)"
	}
	s := "loaded, "
	if st.Running {
		s += "running"
		if st.PID > 0 {
			s += fmt.Sprintf(" (pid %d)", st.PID)
		}
	} else {
		s += "not running"
		if st.Detail != "" {
			s += " (" + st.Detail + ")"
		}
	}
	if !st.UpToDate {
		s += "; file out of date (run: ferrybox setup --service-only)"
	}
	return s
}

// Step is one service-manager command.
type Step struct {
	Name string
	Args []string
	// IgnoreError is set for steps that fail harmlessly, such as unloading
	// a service that is not loaded.
	IgnoreError bool
	// Retries is how many more times to try a failing step, RetryDelay apart.
	Retries int
}

// RetryDelay is the pause between tries of a Step (tests set it to 0).
var RetryDelay = 500 * time.Millisecond

func (s Step) String() string {
	parts := []string{s.Name}
	for _, a := range s.Args {
		if a == "" || strings.ContainsAny(a, " \t\"'\\$") {
			a = fmt.Sprintf("%q", a)
		}
		parts = append(parts, a)
	}
	return strings.Join(parts, " ")
}

// backend is one service manager.
type backend interface {
	manager() string // "launchd" or "systemd"
	name() string    // label or unit name
	path(Spec) string
	render(Spec) []byte
	installSteps(Spec) []Step
	uninstallSteps(Spec) []Step
	afterUninstall(Spec) []Step
	status(ctx context.Context, s Spec, r Runner) (State, error)
	// workspace reads the workspace back from an installed service file.
	workspace(file []byte) string
}

// Service is ferrybox serve as a background service of this OS.
type Service struct {
	Spec Spec
	run  Runner
	b    backend
}

// Runner runs a command and returns its combined output.
type Runner interface {
	Run(ctx context.Context, name string, args ...string) ([]byte, error)
}

// ExecRunner runs real commands.
type ExecRunner struct{}

func (ExecRunner) Run(ctx context.Context, name string, args ...string) ([]byte, error) {
	out, err := exec.CommandContext(ctx, name, args...).CombinedOutput()
	if err != nil {
		msg := strings.TrimSpace(string(out))
		if msg == "" {
			return out, fmt.Errorf("%s: %w", name, err)
		}
		return out, fmt.Errorf("%s: %w: %s", name, err, msg)
	}
	return out, nil
}

// ErrUnsupported means there is no service manager support for this OS.
var ErrUnsupported = errors.New("setup: the background service is supported on macOS (launchd) and Linux (systemd)")

// New returns the service for goos ("darwin" or "linux"); r runs the
// service manager's commands.
func New(goos string, spec Spec, r Runner) (*Service, error) {
	var b backend
	switch goos {
	case "darwin":
		b = launchd{}
	case "linux":
		b = systemd{}
	default:
		return nil, ErrUnsupported
	}
	if err := spec.Validate(); err != nil {
		return nil, err
	}
	return &Service{Spec: spec, run: r, b: b}, nil
}

func (s *Service) Manager() string { return s.b.manager() }
func (s *Service) Name() string    { return s.b.name() }

// Path is where the service file goes.
func (s *Service) Path() string { return s.b.path(s.Spec) }

// Render returns the service file.
func (s *Service) Render() []byte { return s.b.render(s.Spec) }

// InstallSteps run after Install writes the file.
func (s *Service) InstallSteps() []Step { return s.b.installSteps(s.Spec) }

// UninstallSteps run before Uninstall removes the file, AfterUninstall after.
func (s *Service) UninstallSteps() []Step { return s.b.uninstallSteps(s.Spec) }
func (s *Service) AfterUninstall() []Step { return s.b.afterUninstall(s.Spec) }

// Status asks the service manager.
func (s *Service) Status(ctx context.Context) (State, error) {
	st, err := s.b.status(ctx, s.Spec, s.run)
	st.Manager, st.Name, st.Path = s.Manager(), s.Name(), s.Path()
	if ferr := s.fileState(&st); err == nil {
		err = ferr
	}
	return st, err
}

func (s *Service) fileState(st *State) error {
	got, err := os.ReadFile(s.Path())
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	st.Installed = true
	st.UpToDate = bytes.Equal(got, s.Render())
	st.Workspace = s.b.workspace(got)
	return nil
}

// InstalledWorkspace returns the workspace the installed service file runs,
// or "" when none is installed. There is one service per user, so
// installing for another workspace replaces it.
func (s *Service) InstalledWorkspace() (string, error) {
	got, err := os.ReadFile(s.Path())
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	return s.b.workspace(got), nil
}

// Install writes the service file (0644, creating its folder), creates the
// workspace's logs folder, and loads and starts the service. Running it again
// replaces the file and restarts the service, e.g. after an upgrade.
func (s *Service) Install(ctx context.Context) error {
	if err := os.MkdirAll(filepath.Dir(s.Spec.ServiceLogPath()), 0o700); err != nil {
		return fmt.Errorf("setup: %w", err)
	}
	if err := os.MkdirAll(filepath.Dir(s.Path()), 0o755); err != nil {
		return fmt.Errorf("setup: %w", err)
	}
	if err := writeFileAtomic(s.Path(), s.Render(), 0o644); err != nil {
		return fmt.Errorf("setup: %w", err)
	}
	return runSteps(ctx, s.run, s.InstallSteps())
}

// Uninstall stops and unloads the service and removes its file. It succeeds
// if the service was not installed.
func (s *Service) Uninstall(ctx context.Context) error {
	if err := runSteps(ctx, s.run, s.UninstallSteps()); err != nil {
		return err
	}
	if err := os.Remove(s.Path()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("setup: %w", err)
	}
	return runSteps(ctx, s.run, s.AfterUninstall())
}

func runSteps(ctx context.Context, r Runner, steps []Step) error {
	for _, s := range steps {
		_, err := r.Run(ctx, s.Name, s.Args...)
		for try := 0; err != nil && try < s.Retries; try++ {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(RetryDelay):
			}
			_, err = r.Run(ctx, s.Name, s.Args...)
		}
		if err != nil && !s.IgnoreError {
			return fmt.Errorf("setup: %s: %w", s, err)
		}
	}
	return nil
}

func writeFileAtomic(path string, data []byte, perm os.FileMode) error {
	tmp, err := os.CreateTemp(filepath.Dir(path), "."+filepath.Base(path)+".*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(data); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(perm); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// StableBinary picks the path the service should run. A Homebrew install
// resolves to a versioned Cellar path that disappears on upgrade, so it is
// mapped to the prefix's bin/ link when that exists. A binary from go run or
// go test (in the build cache) is refused.
func StableBinary(path string, exists func(string) bool) (string, error) {
	if !filepath.IsAbs(path) {
		return "", fmt.Errorf("setup: binary path %q is not absolute", path)
	}
	if strings.Contains(path, string(filepath.Separator)+"go-build") {
		return "", fmt.Errorf("setup: %s is a temporary go run binary; install ferrybox first (or pass -binary)", path)
	}
	return homebrewLink(path, exists), nil
}

// homebrewLink maps a binary in a versioned Homebrew Cellar folder to the
// prefix's bin/ link, when that exists.
func homebrewLink(path string, exists func(string) bool) string {
	if i := strings.Index(path, "/Cellar/ferrybox/"); i >= 0 {
		link := filepath.Join(path[:i], "bin", filepath.Base(path))
		if exists(link) {
			return link
		}
	}
	return path
}

// Self is the path ferrybox runs itself by: in a service unit, as ssh's
// askpass helper, in a terminal window it opens. It is this executable with
// symlinks resolved, so a short-name link such as fbx is never what gets
// written down (the link may go, or point elsewhere), then mapped off a
// versioned Homebrew path like StableBinary.
func Self() (string, error) {
	exe, err := executable()
	if err != nil {
		return "", err
	}
	return selfPath(exe, filepath.EvalSymlinks, func(p string) bool { _, err := os.Stat(p); return err == nil }), nil
}

// executable is os.Executable; tests replace it.
var executable = os.Executable

func selfPath(exe string, eval func(string) (string, error), exists func(string) bool) string {
	if real, err := eval(exe); err == nil {
		exe = real
	}
	return homebrewLink(exe, exists)
}
