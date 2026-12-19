package setup

import (
	"bufio"
	"bytes"
	"context"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Phuzle/ferrybox/internal/ns"
)

// SystemdUnit is the systemd user unit's name: <namespace>.service
// (ferrybox.service, or ferrybox-dev.service for a development build).
var SystemdUnit = namespace + ".service"

type systemd struct{}

func (systemd) manager() string { return "systemd" }
func (systemd) name() string    { return SystemdUnit }

func (systemd) path(s Spec) string {
	// XDG: a relative $XDG_CONFIG_HOME is invalid and ignored.
	dir := s.ConfigHome
	if dir == "" || !filepath.IsAbs(dir) {
		dir = filepath.Join(s.Home, ".config")
	}
	return filepath.Join(dir, "systemd", "user", SystemdUnit)
}

func systemctl(args ...string) Step {
	return Step{Name: "systemctl", Args: append([]string{"--user"}, args...)}
}

// render writes the user unit. Restart=on-failure matches launchd's
// KeepAlive: crashes restart, a clean stop does not. TimeoutStopSec leaves
// room for the daemon's 10 s graceful shutdown.
func (systemd) render(s Spec) []byte {
	var exec []string
	for _, a := range append([]string{s.Binary}, s.Args()...) {
		exec = append(exec, systemdQuote(a))
	}
	env := ""
	if s.Namespace != "" {
		env = "Environment=" + systemdQuote(ns.Env+"="+s.Namespace) + "\n"
	}
	return []byte(`[Unit]
Description=` + ns.Title(namespace) + `: keys, SSH hosts and backups
Documentation=https://github.com/Phuzle/ferrybox

[Service]
Type=exec
ExecStart=` + strings.Join(exec, " ") + `
` + env + `WorkingDirectory=` + systemdPath(s.Workspace) + `
Restart=on-failure
RestartSec=10
TimeoutStopSec=20
StandardOutput=append:` + systemdPath(s.ServiceLogPath()) + `
StandardError=append:` + systemdPath(s.ServiceLogPath()) + `

[Install]
WantedBy=default.target
`)
}

// systemdPath escapes a path for settings that take one path as is
// (WorkingDirectory, StandardOutput=append:): only % specifiers expand there.
func systemdPath(v string) string {
	return strings.ReplaceAll(v, "%", "%%")
}

// systemdQuote makes v one double-quoted word for ExecStart, where systemd
// also expands $VARIABLES and C-style backslash escapes.
func systemdQuote(v string) string {
	v = strings.ReplaceAll(v, "%", "%%")
	v = strings.ReplaceAll(v, "$", "$$")
	v = strings.ReplaceAll(v, `\`, `\\`)
	v = strings.ReplaceAll(v, `"`, `\"`)
	return `"` + v + `"`
}

// installSteps load the new file, enable the unit for future logins and
// (re)start it so an upgrade takes effect.
func (systemd) installSteps(Spec) []Step {
	return []Step{
		systemctl("daemon-reload"),
		systemctl("enable", SystemdUnit),
		systemctl("restart", SystemdUnit),
	}
}

func (systemd) uninstallSteps(Spec) []Step {
	s := systemctl("disable", "--now", SystemdUnit)
	s.IgnoreError = true // not installed is fine
	return []Step{s}
}

func (systemd) afterUninstall(Spec) []Step {
	s := systemctl("daemon-reload")
	s.IgnoreError = true
	return []Step{s}
}

// status reads systemctl show, which succeeds even for unknown units
// (LoadState=not-found).
func (systemd) status(ctx context.Context, s Spec, r Runner) (State, error) {
	out, err := r.Run(ctx, "systemctl", "--user", "show", SystemdUnit, "--property=LoadState,ActiveState,SubState,MainPID")
	if err != nil {
		return State{}, nil
	}
	props := map[string]string{}
	sc := bufio.NewScanner(bytes.NewReader(out))
	for sc.Scan() {
		if k, v, ok := strings.Cut(sc.Text(), "="); ok {
			props[k] = v
		}
	}
	st := State{
		Loaded:  props["LoadState"] == "loaded",
		Running: props["ActiveState"] == "active",
		Detail:  strings.TrimSpace(props["ActiveState"] + " (" + props["SubState"] + ")"),
	}
	if st.Running {
		st.PID, _ = strconv.Atoi(props["MainPID"])
	}
	return st, nil
}

// LingerHint is the command a user runs so their user services keep running
// after they log out (on a server). setup does not run it: it changes a
// system setting.
func LingerHint(user string) string {
	return "loginctl enable-linger " + user
}

// Linger reports whether user services outlive the user's sessions.
func Linger(ctx context.Context, r Runner, user string) (bool, error) {
	out, err := r.Run(ctx, "loginctl", "show-user", user, "--property=Linger")
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(out)) == "Linger=yes", nil
}

func (systemd) workspace(file []byte) string {
	for _, line := range strings.Split(string(file), "\n") {
		if v, ok := strings.CutPrefix(line, "WorkingDirectory="); ok {
			return strings.ReplaceAll(v, "%%", "%")
		}
	}
	return ""
}

// binary reads ExecStart's first word back, undoing systemdQuote.
func (systemd) binary(file []byte) string {
	for _, line := range strings.Split(string(file), "\n") {
		v, ok := strings.CutPrefix(line, "ExecStart=")
		if !ok || !strings.HasPrefix(v, `"`) {
			continue
		}
		var b strings.Builder
		for i := 1; i < len(v); i++ {
			switch c := v[i]; {
			case c == '"':
				return b.String()
			case c == '\\' && i+1 < len(v):
				i++
				b.WriteByte(v[i])
			case (c == '%' || c == '$') && i+1 < len(v) && v[i+1] == c:
				i++
				b.WriteByte(c)
			default:
				b.WriteByte(c)
			}
		}
		return ""
	}
	return ""
}
