package setup

import (
	"bytes"
	"context"
	"encoding/xml"
	"html"
	"path/filepath"
	"regexp"
	"strconv"

	"github.com/Phuzle/ferrybox/internal/ns"
)

// namespace is the namespace the service belongs to (internal/ns).
var namespace = ns.Name()

// LaunchdLabel is the launchd agent's label, also its plist's name:
// dev.phuzle.<namespace> (dev.phuzle.ferrybox, or dev.phuzle.ferrybox-dev for
// a development build).
var LaunchdLabel = ns.Label(namespace)

type launchd struct{}

func (launchd) manager() string { return "launchd" }
func (launchd) name() string    { return LaunchdLabel }

func (launchd) path(s Spec) string {
	return filepath.Join(s.Home, "Library", "LaunchAgents", LaunchdLabel+".plist")
}

func (l launchd) domain(s Spec) string          { return "gui/" + strconv.Itoa(s.UID) }
func (l launchd) target(s Spec) string          { return l.domain(s) + "/" + LaunchdLabel }
func (l launchd) launchctl(args ...string) Step { return Step{Name: "launchctl", Args: args} }

// render writes the agent's plist. KeepAlive restarts the daemon if it
// crashes but not after a clean exit (launchctl bootout, SIGTERM), and
// ThrottleInterval spaces restarts 10 s apart.
func (launchd) render(s Spec) []byte {
	var b bytes.Buffer
	str := func(v string) {
		b.WriteString("<string>")
		xml.EscapeText(&b, []byte(v))
		b.WriteString("</string>")
	}
	b.WriteString(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>Label</key>
	`)
	str(LaunchdLabel)
	b.WriteString("\n\t<key>ProgramArguments</key>\n\t<array>\n")
	for _, a := range append([]string{s.Binary}, s.Args()...) {
		b.WriteString("\t\t")
		str(a)
		b.WriteString("\n")
	}
	b.WriteString("\t</array>\n")
	if s.Namespace != "" {
		b.WriteString("\t<key>EnvironmentVariables</key>\n\t<dict>\n\t\t<key>" + ns.Env + "</key>\n\t\t")
		str(s.Namespace)
		b.WriteString("\n\t</dict>\n")
	}
	b.WriteString("\t<key>WorkingDirectory</key>\n\t")
	str(s.Workspace)
	b.WriteString(`
	<key>RunAtLoad</key>
	<true/>
	<key>KeepAlive</key>
	<dict>
		<key>SuccessfulExit</key>
		<false/>
	</dict>
	<key>ThrottleInterval</key>
	<integer>10</integer>
	<key>ExitTimeOut</key>
	<integer>20</integer>
	<key>StandardOutPath</key>
	`)
	str(s.ServiceLogPath())
	b.WriteString("\n\t<key>StandardErrorPath</key>\n\t")
	str(s.ServiceLogPath())
	b.WriteString("\n</dict>\n</plist>\n")
	return b.Bytes()
}

// installSteps unload any running copy (so a changed plist is read again),
// clear a "disabled" mark, and load the agent, which starts it (RunAtLoad).
// bootstrap is retried: right after bootout, launchd can still be tearing the
// old job down and refuses with "Input/output error".
func (l launchd) installSteps(s Spec) []Step {
	boot := l.launchctl("bootout", l.target(s))
	boot.IgnoreError = true
	strap := l.launchctl("bootstrap", l.domain(s), l.path(s))
	strap.Retries = 5
	return []Step{boot, l.launchctl("enable", l.target(s)), strap}
}

func (l launchd) uninstallSteps(s Spec) []Step {
	boot := l.launchctl("bootout", l.target(s))
	boot.IgnoreError = true // not loaded is fine
	return []Step{boot}
}

func (launchd) afterUninstall(Spec) []Step { return nil }

var (
	launchdState = regexp.MustCompile(`(?m)^\s*state = (.+)$`)
	launchdPID   = regexp.MustCompile(`(?m)^\s*pid = (\d+)$`)
)

// status reads launchctl print, which fails when the agent is not loaded.
func (l launchd) status(ctx context.Context, s Spec, r Runner) (State, error) {
	out, err := r.Run(ctx, "launchctl", "print", l.target(s))
	if err != nil {
		return State{}, nil
	}
	st := State{Loaded: true}
	if m := launchdState.FindSubmatch(out); m != nil {
		st.Detail = string(bytes.TrimSpace(m[1]))
		st.Running = st.Detail == "running"
	}
	if m := launchdPID.FindSubmatch(out); m != nil {
		st.PID, _ = strconv.Atoi(string(m[1]))
	}
	if !st.Running {
		st.PID = 0
	}
	return st, nil
}

var plistWorkDir = regexp.MustCompile(`<key>WorkingDirectory</key>\s*<string>([^<]*)</string>`)

func (launchd) workspace(file []byte) string {
	if m := plistWorkDir.FindSubmatch(file); m != nil {
		return html.UnescapeString(string(m[1]))
	}
	return ""
}

var plistProgram = regexp.MustCompile(`<key>ProgramArguments</key>\s*<array>\s*<string>([^<]*)</string>`)

func (launchd) binary(file []byte) string {
	if m := plistProgram.FindSubmatch(file); m != nil {
		return html.UnescapeString(string(m[1]))
	}
	return ""
}
