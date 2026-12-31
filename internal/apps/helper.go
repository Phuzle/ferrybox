package apps

import (
	"bytes"
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/remotesh"
)

// HelperScript is the helper that does a deployment on the host, as a
// transient systemd unit (apps-api section 3). It is written to HelperPath
// by each launch whose copy there differs.
//
//go:embed ferrybox-apps-helper.sh
var HelperScript string

// HelperPath is where the helper lives on a host.
const HelperPath = ServerRoot + "/bin/ferrybox-apps-helper"

// HelperSum is "sha256:" over HelperScript: HostState.Helper names it.
var HelperSum = func() string {
	s := sha256.Sum256([]byte(HelperScript))
	return "sha256:" + hex.EncodeToString(s[:])
}()

// Runner runs a POSIX sh script on a host as root, with stdin, and gives
// what it printed. Tests use a fake; the daemon uses SSHRunner.
type Runner interface {
	Run(ctx context.Context, host, script string, stdin []byte) (string, error)
}

// SSHRunner runs scripts over the system ssh (keys.Remote), whatever the
// login shell: one login per script.
type SSHRunner struct{ Remote keys.Remote }

// maxAnswer is the most a script may print.
const maxAnswer = 1 << 20

// ErrLost is a script whose login ended before its answer was whole: what it
// did on the host is not known.
var ErrLost = errors.New("the connection to the host was lost")

func (r SSHRunner) Run(ctx context.Context, host, script string, stdin []byte) (string, error) {
	// The script runs in a subshell, then its exit code is printed: a login
	// that ends without that line was lost, whatever ssh says.
	s, err := r.Remote.Open(ctx, host, "(\n"+script+"\n)\nprintf '\\n"+endMark+"%s\\n' \"$?\"\n")
	if err != nil {
		return "", fmt.Errorf("%w: %w", ErrLost, err)
	}
	defer s.Close()
	go func() {
		_, _ = s.In.Write(stdin)
		s.In.Close()
	}()
	b, err := io.ReadAll(io.LimitReader(s.Out, maxAnswer+1))
	if err == nil && len(b) > maxAnswer {
		err = errors.New("the host's answer is too long")
	}
	if err != nil {
		return "", err
	}
	out := string(b)
	i := strings.LastIndex(out, "\n"+endMark)
	if i < 0 {
		return out, fmt.Errorf("%w: %w", ErrLost, s.Failure())
	}
	code := strings.TrimSpace(out[i+1+len(endMark):])
	out = out[:i]
	if code != "0" {
		return out, &ScriptError{Code: code, Out: lastLine(out)}
	}
	return out, nil
}

const endMark = "ferrybox-script-end "

// ScriptError is a script that ended with another code than 0.
type ScriptError struct {
	Code string
	Out  string // its last line
}

func (e *ScriptError) Error() string {
	if e.Out != "" {
		return e.Out
	}
	return "the script on the host ended with code " + e.Code
}

func lastLine(s string) string {
	s = strings.TrimSpace(s)
	if i := strings.LastIndex(s, "\n"); i >= 0 {
		s = s[i+1:]
	}
	if len(s) > 300 {
		s = s[:300]
	}
	return s
}

// Launch is one start of the helper for a deployment.
type Launch struct {
	App, Environment string
	Deployment       int64
	Run              string
	// Back starts the helper that brings From back, instead of a deployment.
	Back     bool
	From, To int
	Owner    Owner
	// Version is the new version's folder: written when the host has no
	// folder of that number, refused when it has one with another Sum.
	Version *VersionFiles
	// Data is the data project: written only when the host has none yet. A
	// deployment never changes data services.
	Data *DataFiles
	// Images are the pinned images to pull (PinnedRef).
	Images  []string
	Volumes []string
	Jobs    []string
	// DiskNeeded and MemNeeded are bytes the host must have free.
	DiskNeeded, MemNeeded int64
	// HealthSeconds is how long a new copy may take to be healthy;
	// StopSeconds how long a container has to stop.
	HealthSeconds, StopSeconds int
	// Until is when the launch is too late: one that arrives after it (a
	// login that hung, delivered hours later) starts nothing. Start sets it.
	Until time.Time
	// Site is Caddy's site file for this deployment, if any; Plan the plan
	// as JSON (no secrets), kept beside the log.
	Site []byte
	Plan []byte
	// Login is docker's config file with the image logins the pulls need, on
	// one line; empty when none is needed. It is on the host only in memory
	// (loginDir), and only until the images are there.
	Login []byte
}

// loginDir is the folder in /run (memory) with the image logins of a
// deployment. Its unit has it as RuntimeDirectory: systemd removes it when
// the unit ends, however it ends.
func loginDir(id int64, run string) string { return fmt.Sprintf("ferrybox-login-%d-%s", id, run) }

// VersionFiles are a version's folder.
type VersionFiles struct {
	Sum     string // Version.Sum
	Compose string
	Env     string // WriteEnv's text
}

// DataFiles are the data project's folder.
type DataFiles struct {
	Compose string
	Env     string
}

// LaunchResult is what a launch said.
type LaunchResult struct {
	// Started: the helper runs, or ran (a launch asked twice starts it once).
	Started bool
	// Code and Error say why not (Code* or ""), for a person.
	Code, Error string
}

var (
	runPattern   = regexp.MustCompile(`^[a-z0-9]{6,20}$`)
	nameRegexp   = regexp.MustCompile(NamePattern)
	ownerPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{8,64}$`)
	sumPattern   = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	imagePattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9._/:-]{0,250}@sha256:[0-9a-f]{64}$`)
)

// scriptNames checks an app's and an environment's names before they go in
// a script that runs as root on the host, and gives them in sh quotes.
func scriptNames(app, env string) (string, string, error) {
	if !nameRegexp.MatchString(app) || !nameRegexp.MatchString(env) {
		return "", "", errors.New("bad app or environment name")
	}
	return remotesh.Quote(app), remotesh.Quote(env), nil
}

func (l Launch) check() error {
	if _, _, err := scriptNames(l.App, l.Environment); err != nil {
		return err
	}
	switch {
	case l.Deployment <= 0 || !runPattern.MatchString(l.Run):
		return fmt.Errorf("bad deployment or run")
	case l.From < 0 || l.To <= 0:
		return fmt.Errorf("bad versions")
	case !ownerPattern.MatchString(l.Owner.ID):
		return fmt.Errorf("bad owner id")
	case l.Version != nil && !sumPattern.MatchString(l.Version.Sum):
		return fmt.Errorf("bad version sum")
	case len(l.Login) > 0 && (l.Back || bytes.ContainsAny(l.Login, "\n\x00")):
		return fmt.Errorf("bad image login")
	}
	for _, i := range l.Images {
		if !imagePattern.MatchString(i) {
			return fmt.Errorf("bad image %q", i)
		}
	}
	for _, s := range append(append([]string{}, l.Volumes...), l.Jobs...) {
		if !serviceNamePattern.MatchString(s) {
			return fmt.Errorf("bad name %q", s)
		}
	}
	return nil
}

// unitNamePattern is what Unit makes.
var unitNamePattern = regexp.MustCompile(`^ferrybox-app-[0-9]+-[a-z0-9]+(-back)?$`)

// Unit is the helper's systemd unit for a deployment; the helper that brings
// the old version back has "-back" after it.
func Unit(id int64, run string, back bool) string {
	u := fmt.Sprintf(UnitName, id, run)
	if back {
		u += "-back"
	}
	return u
}

// PlanEnv is deployments/<id>/plan.env: what the helper reads, in sh quotes.
func (l Launch) PlanEnv() string {
	var b strings.Builder
	w := func(k, v string) { fmt.Fprintf(&b, "%s=%s\n", k, remotesh.Quote(v)) }
	w("FROM", strconv.Itoa(l.From))
	w("TO", strconv.Itoa(l.To))
	w("OWNER", l.Owner.ID)
	w("IMAGES", strings.Join(l.Images, " "))
	w("VOLUMES", strings.Join(l.Volumes, " "))
	w("JOBS", strings.Join(l.Jobs, " "))
	w("DISK_NEEDED", strconv.FormatInt(l.DiskNeeded, 10))
	w("MEM_NEEDED", strconv.FormatInt(l.MemNeeded, 10))
	w("HEALTH_SECONDS", strconv.Itoa(cmpOr(l.HealthSeconds, 120)))
	w("STOP_SECONDS", strconv.Itoa(cmpOr(l.StopSeconds, 30)))
	w("KEEP_VERSIONS", strconv.Itoa(KeepVersions))
	w("KEEP_DEPLOYMENTS", strconv.Itoa(KeepDeployments))
	if len(l.Login) > 0 {
		w("LOGIN", "1") // wait for it before the pulls
	}
	return b.String()
}

func cmpOr(v, d int) int {
	if v > 0 {
		return v
	}
	return d
}

// Readme is README.txt in an environment's folder: how to run it by hand.
func Readme(app, env string) string {
	e := EnvDir(app, env)
	return fmt.Sprintf(`%s, environment %s: put on this host by ferrybox.

It runs with plain Docker and needs no ferrybox. By hand, as root, data first:

  docker compose -f %s/data/compose.yaml up -d
  docker compose -f %s/current/compose.yaml up -d

(The first line only when there is a data folder.) Each compose file reads
the .env beside it; "current" is a link to the version that is live, in
versions/. state.json says how the last deployment went; deployments/ keeps
the log of each.
`, app, env, e, e)
}

// launchScript writes the files and starts the helper. Its answer is one
// "ferrybox:" line. Files come on stdin, one after another, and are only used
// once they are whole.
const launchScript = `set -u
umask 077
ans() { printf 'ferrybox:%s\n' "$*"; exit 0; }
[ "$(date +%s)" -le @UNTIL@ ] || ans late
[ "$(id -u)" = 0 ] || ans noroot
[ -d /run/systemd/system ] && command -v systemd-run >/dev/null 2>&1 && command -v flock >/dev/null 2>&1 || ans nosystemd
command -v docker >/dev/null 2>&1 || ans nodocker
top=` + ServerRoot + `
[ -f $top/owner ] || ans noowner
if ! grep -q '"id" *: *"@OWNER@"' $top/owner; then
	ans owner "$(sed -n 's/.*"name" *: *"\([^"]*\)".*/\1/p' $top/owner | head -n 1 | tr -cd 'A-Za-z0-9 ._@()-' | cut -c 1-80)"
fi
e=$top/apps/@APP@/@ENV@
d=$e/deployments/@ID@
case $(systemctl is-active @UNIT@ 2>/dev/null) in active|activating|deactivating) ans started ;; esac
[ ! -e "$d/@LAUNCHED@" ] || ans started
mkdir -p $top/bin $top/apps "$d" "$e/versions" || ans nowrite
chmod 700 $top/apps "$d" || ans nowrite
in=$d/.in
@LOGIN@
cat > "$in" || ans nowrite
[ "$(($(wc -c < "$in")))" -eq @TOTAL@ ] || { rm -f "$in"; ans nowrite; }
take() { # OFFSET SIZE FILE MODE
	tail -c "+$(($1 + 1))" "$in" | head -c "$2" > "$3.tmp" && [ "$(($(wc -c < "$3.tmp")))" -eq "$2" ] && chmod "$4" "$3.tmp" && mv -f "$3.tmp" "$3" || { rm -f "$in" "$3.tmp"; ans nowrite; }
}
@FILES@
rm -f "$in"
: > "$d/@LAUNCHED@"
sync 2>/dev/null
@GIVELOGIN@
systemd-run --quiet --collect --unit=@UNIT@@LOGINDIR@ --description="ferrybox app @APP@ @ENV@, deployment @ID@" --property=Type=exec /bin/sh ` + HelperPath + ` @MODE@ @APP@ @ENV@ @ID@ @RUN@ >/dev/null 2>&1 || {
	case $(systemctl is-active @UNIT@ 2>/dev/null) in active|activating|deactivating) @LOGIN2@ans started ;; esac
	rm -f "$d/@LAUNCHED@"
	ans nostart
}
@LOGIN2@ans started
`

// The image logins come first on stdin, on a line of their own: read is the
// shell's, and takes that line and no more. printf is the shell's too, so
// they are in no command line; and /run is memory, so on no disk. The folder
// is the unit's before anything is in it, and the launch does not make it:
// however this script ends, systemd removes the logins with the unit.
const (
	loginRead = `IFS= read -r login || ans nowrite`
	loginGive = `give_login() {
	l=/run/@DIR@
	[ ! -d "$l" ] || (umask 077 && printf '%s\n' "$login" > "$l/.new" && mv -f "$l/.new" "$l/config.json") 2>/dev/null
	login=
}`
	loginProps = ` --property=RuntimeDirectory=@DIR@ --property=RuntimeDirectoryMode=0700`
)

// Script is the launch script and its stdin.
func (l Launch) Script() (script string, stdin []byte, err error) {
	if err := l.check(); err != nil {
		return "", nil, err
	}
	var in bytes.Buffer
	var files strings.Builder
	add := func(text string) (off, size int) {
		off = in.Len()
		in.WriteString(text)
		return off, len(text)
	}
	take := func(text, file, mode string) {
		o, n := add(text)
		fmt.Fprintf(&files, "take %d %d %s %s\n", o, n, file, mode)
	}
	o, n := add(HelperScript)
	fmt.Fprintf(&files, "if [ \"sha256:$(sha256sum %s 2>/dev/null | cut -d ' ' -f 1)\" != %s ]; then take %d %d %s 755; fi\n", HelperPath, HelperSum, o, n, HelperPath)
	if v := l.Version; v != nil {
		vd := fmt.Sprintf(`"$e/versions/%d"`, l.To)
		fmt.Fprintf(&files, "if [ -f %s/.sum ]; then [ \"$(cat %s/.sum)\" = %s ] || { rm -f \"$in\"; ans differs; }; else\nrm -rf %s.new; mkdir %s.new || ans nowrite\n", vd, vd, v.Sum, vd, vd)
		take(v.Env, vd+".new/"+EnvFile, "600")
		take(v.Compose, vd+".new/compose.yaml", "600")
		take(v.Sum, vd+".new/.sum", "600")
		fmt.Fprintf(&files, "mv %s.new %s || ans nowrite\nfi\n", vd, vd)
	}
	if dt := l.Data; dt != nil {
		// Written when there is none; for a first deployment while nothing
		// was ever live (a database that exits at once can be put right);
		// else only while no data container exists. Never on a doubt: when
		// Docker does not answer, nothing is launched.
		first := ""
		if l.From == 0 {
			first = ` || [ ! -e "$e/current" ]`
		}
		files.WriteString("w=\nif [ ! -f \"$e/data/compose.yaml\" ]" + first + "; then w=1\nelse c=$(docker ps -aq --filter label=com.docker.compose.project=" + remotesh.Quote(fmt.Sprintf(DataProject, l.App, l.Environment)) + ") || { rm -f \"$in\"; ans dockerdown; }\n[ -n \"$c\" ] || w=1\nfi\n")
		files.WriteString("if [ -n \"$w\" ]; then mkdir -p \"$e/data\" && chmod 700 \"$e/data\" || ans nowrite\n")
		take(dt.Env, `"$e/data/`+EnvFile+`"`, "600")
		take(dt.Compose, `"$e/data/compose.yaml"`, "600")
		files.WriteString("fi\n")
	}
	take(l.PlanEnv(), `"$d/plan.env"`, "600")
	if len(l.Plan) > 0 {
		take(string(l.Plan), `"$d/plan.json"`, "600")
	}
	switch {
	case l.Back:
		// Going back in a later run: the site built from the record for
		// FROM, or none (the site then stays as it is).
		files.WriteString(`rm -f "$d/site.back.caddy"` + "\n")
		if len(l.Site) > 0 {
			take(string(l.Site), `"$d/site.back.caddy"`, "600")
		}
	case len(l.Site) > 0:
		take(string(l.Site), `"$d/site.caddy"`, "600")
	}
	take(Readme(l.App, l.Environment), `"$e/README.txt"`, "644")
	mode, launched := "deploy", "launched"
	if l.Back {
		mode, launched = "back", "launched-back-"+l.Run
	}
	qa, qe, _ := scriptNames(l.App, l.Environment)
	script = launchScript
	stdin = in.Bytes()
	if len(l.Login) > 0 {
		dir := loginDir(l.Deployment, l.Run)
		script = strings.NewReplacer("@LOGIN@", loginRead, "@GIVELOGIN@", strings.ReplaceAll(loginGive, "@DIR@", dir),
			"@LOGINDIR@", strings.ReplaceAll(loginProps, "@DIR@", dir), "@LOGIN2@", "give_login; ").Replace(script)
		stdin = append(append(slices.Clone(l.Login), '\n'), stdin...)
	} else {
		script = strings.NewReplacer("@LOGIN@\n", "", "@GIVELOGIN@\n", "", "@LOGINDIR@", "", "@LOGIN2@", "").Replace(script)
	}
	script = strings.NewReplacer("@OWNER@", l.Owner.ID, "@APP@", qa, "@ENV@", qe, "@ID@", strconv.FormatInt(l.Deployment, 10),
		"@RUN@", l.Run, "@UNIT@", Unit(l.Deployment, l.Run, l.Back), "@MODE@", mode, "@LAUNCHED@", launched,
		"@TOTAL@", strconv.Itoa(in.Len()), "@UNTIL@", strconv.FormatInt(until(l.Until), 10)).Replace(script)
	script = strings.Replace(script, "@FILES@\n", files.String(), 1)
	if l.Back {
		// A second Stop after a helper that brought nothing back starts
		// another: the old "launched" mark goes first.
		script = strings.Replace(script, `[ ! -e "$d/`+launched+`" ] || ans started`, `rm -f "$d/`+launched+`" "$d/stop" "$d/end.json"`, 1)
	}
	return script, stdin, nil
}

// Start launches the helper on host.
func (l Launch) Start(ctx context.Context, r Runner, host string) (LaunchResult, error) {
	// A login that hangs (a Mac that sleeps) must not hold the host's queue.
	ctx, cancel := context.WithTimeout(ctx, LaunchTimeout)
	defer cancel()
	if l.Until.IsZero() {
		l.Until = time.Now().Add(LaunchTimeout + LateMargin)
	}
	script, stdin, err := l.Script()
	if err != nil {
		return LaunchResult{}, err
	}
	out, err := r.Run(ctx, host, script, stdin)
	if err != nil {
		return LaunchResult{}, err
	}
	return parseLaunch(out)
}

// LaunchTimeout bounds one launch; LateMargin is how much later than that
// the host may still take it (its clock may be a little off).
const (
	LaunchTimeout = 2 * time.Minute
	LateMargin    = 15 * time.Minute
)

func until(t time.Time) int64 {
	if t.IsZero() {
		t = time.Now().Add(LaunchTimeout + LateMargin)
	}
	return t.Unix()
}

func parseLaunch(out string) (LaunchResult, error) {
	for line := range strings.Lines(out) {
		said, ok := strings.CutPrefix(strings.TrimRight(line, "\n"), "ferrybox:")
		if !ok {
			continue
		}
		word, rest, _ := strings.Cut(said, " ")
		switch word {
		case "started":
			return LaunchResult{Started: true}, nil
		case "owner":
			return LaunchResult{Code: CodeOtherOwner, Error: fmt.Sprintf("This host is managed by another ferrybox (%s).", cmpStr(rest, "no name"))}, nil
		case "noowner":
			return LaunchResult{Code: CodeOtherOwner, Error: "This host is not switched on for apps."}, nil
		case "noroot":
			return LaunchResult{Code: CodeNoHost, Error: "ferrybox logs in to this host as a user that is not root."}, nil
		case "nosystemd":
			return LaunchResult{Code: CodeNoHost, Error: "This host has no systemd (systemd-run and flock), which the helper needs."}, nil
		case "nodocker":
			return LaunchResult{Code: CodeNoHost, Error: "This host has no Docker."}, nil
		case "nowrite":
			return LaunchResult{Code: CodeNoRoom, Error: "ferrybox could not write the deployment's files on the host (is the disk full?)."}, nil
		case "differs":
			return LaunchResult{Code: CodeOtherWriter, Error: "The host has a version of this number that differs from ferrybox's. Nothing was changed."}, nil
		case "late":
			return LaunchResult{Code: CodeNoHost, Error: "The launch reached the host too late (or the host's clock is off by more than 15 minutes); it started nothing."}, nil
		case "dockerdown":
			return LaunchResult{Code: CodeNoHost, Error: "Docker on this host did not answer. Nothing was changed."}, nil
		case "nostart":
			return LaunchResult{Code: CodeNoHost, Error: "systemd did not start the helper."}, nil
		}
	}
	return LaunchResult{}, fmt.Errorf("%w: no answer from the launch", ErrLost)
}

func cmpStr(s, d string) string {
	if s = strings.TrimSpace(s); s != "" {
		return s
	}
	return d
}

// Reading is what ferrybox reads of a deployment on the host: first whether
// its units are active, then its end.json when it ended (else state.json),
// then the size of the log and the
// next part of it.
type Reading struct {
	// Active: the deployment's helper unit or its "-back" unit is active
	// (or activating, or deactivating).
	Active bool
	// Steps: the helper of this deployment got the host's lock and began
	// (its steps file is not empty).
	Steps bool
	// State is state.json, nil when there is none. Raw is its text.
	State *HostState
	Raw   string
	// LogSize is the log's size; Log the part from the offset asked for.
	LogSize int64
	Log     string
}

const readScript = `e=` + AppsDir + `/@APP@/@ENV@
d=$e/deployments/@ID@
a=$(systemctl is-active @UNIT@ 2>/dev/null)
b=$(systemctl is-active @UNIT@-back 2>/dev/null)
s=nosteps; [ ! -s "$d/steps" ] || s=steps
printf 'ferrybox:units %s %s %s\n' "${a:-unknown}" "${b:-unknown}" "$s"
f=$e/` + StateFile + `
[ ! -f "$d/end.json" ] || f=$d/end.json
if [ -f "$f" ]; then printf 'ferrybox:state '; head -c 262144 "$f" | tr -d '\n'; echo; else echo ferrybox:state; fi
n=0; [ ! -f "$d/log" ] || n=$(($(wc -c < "$d/log")))
printf 'ferrybox:log %s\n' "$n"
[ "$n" -le @OFF@ ] || tail -c "+$((@OFF@ + 1))" "$d/log" | head -c @PART@
`

// LogPart is the most of the log one read gives.
const LogPart = 64 << 10

// Read reads a deployment on host, with the log from off.
func Read(ctx context.Context, r Runner, host, app, env string, id int64, run string, off int64) (Reading, error) {
	qa, qe, err := scriptNames(app, env)
	if err != nil || id <= 0 || !runPattern.MatchString(run) || off < 0 {
		return Reading{}, errors.New("bad deployment")
	}
	script := strings.NewReplacer("@APP@", qa, "@ENV@", qe, "@ID@", strconv.FormatInt(id, 10), "@UNIT@", Unit(id, run, false),
		"@OFF@", strconv.FormatInt(off, 10), "@PART@", strconv.Itoa(LogPart)).Replace(readScript)
	out, err := r.Run(ctx, host, script, nil)
	if err != nil {
		return Reading{}, err
	}
	return parseReading(out)
}

func parseReading(out string) (Reading, error) {
	var rd Reading
	units, rest, ok := strings.Cut(out, "\n")
	a, ok2 := strings.CutPrefix(units, "ferrybox:units ")
	if !ok || !ok2 {
		return rd, fmt.Errorf("%w: the host's answer is not whole", ErrLost)
	}
	for _, u := range strings.Fields(a) {
		if u == "active" || u == "activating" || u == "deactivating" || u == "reloading" {
			rd.Active = true
		}
		if u == "steps" {
			rd.Steps = true
		}
	}
	state, rest, ok := strings.Cut(rest, "\n")
	if !ok || !strings.HasPrefix(state, "ferrybox:state") {
		return rd, fmt.Errorf("%w: the host's answer is not whole", ErrLost)
	}
	if raw := strings.TrimSpace(strings.TrimPrefix(state, "ferrybox:state")); raw != "" {
		var hs HostState
		if err := json.Unmarshal([]byte(raw), &hs); err != nil {
			return rd, fmt.Errorf("state.json makes no sense: %w", err)
		}
		rd.State, rd.Raw = &hs, raw
	}
	size, log, ok := strings.Cut(rest, "\n")
	n, err := strconv.ParseInt(strings.TrimPrefix(size, "ferrybox:log "), 10, 64)
	if !ok || !strings.HasPrefix(size, "ferrybox:log ") || err != nil {
		return rd, fmt.Errorf("%w: the host's answer is not whole", ErrLost)
	}
	rd.LogSize, rd.Log = n, log
	return rd, nil
}

const stopScript = `d=` + AppsDir + `/@APP@/@ENV@/deployments/@ID@
[ -d "$d" ] || { echo ferrybox:none; exit 0; }
: > "$d/stop" && echo ferrybox:ok
`

// AskStop asks a running helper to stop: before the switch it ends as
// stopped, during it it goes back.
func AskStop(ctx context.Context, r Runner, host, app, env string, id int64) error {
	qa, qe, err := scriptNames(app, env)
	if err != nil || id <= 0 {
		return errors.New("bad deployment")
	}
	out, err := r.Run(ctx, host, strings.NewReplacer("@APP@", qa, "@ENV@", qe, "@ID@", strconv.FormatInt(id, 10)).Replace(stopScript), nil)
	if err != nil {
		return err
	}
	if !strings.Contains(out, "ferrybox:ok") {
		return errors.New("the host has no folder for this deployment")
	}
	return nil
}

// Outcome is what ferrybox makes of a Reading (apps-api section 3).
type Outcome struct {
	State State
	// Known is the last state read from the host while State is unknown.
	Known State
	Code  string
	Error string
	// Host is the state.json read, when it is this deployment's.
	Host *HostState
}

// Judge decides a deployment's state from what was read on its host. In
// this order: state.json of this deployment and run at an end gives that
// end; not at an end with the unit active, that state (it goes on); not at
// an end with no unit active, unknown with helper_gone. state.json of
// another deployment or run is unknown with other_writer, unless the unit
// is active and that one has ended or is an older deployment of the same
// environment (the helper waits for the host's lock and has written nothing
// yet: waiting). A newer format is unknown, never
// guessed at. No state.json at all: waiting while the unit is active, else
// helper_gone.
func Judge(d Deployment, rd Reading) Outcome {
	hs := rd.State
	if hs == nil {
		if rd.Active {
			return Outcome{State: StateWaiting}
		}
		return Outcome{State: StateUnknown, Known: d.State, Code: CodeHelperGone, Error: "The helper on the host ended before it wrote anything. Stop brings the old version back."}
	}
	if hs.Format > HostStateFormat {
		return Outcome{State: StateUnknown, Known: d.State, Code: CodeOtherWriter, Error: "state.json on the host is of a newer ferrybox; this one does not guess."}
	}
	if hs.Deployment != d.ID || hs.Run != d.Run || hs.App != d.App || hs.Environment != d.Environment {
		// The helper waits for the host's lock and has written nothing yet:
		// state.json is still an earlier deployment's, ended or not.
		earlier := hs.App == d.App && hs.Environment == d.Environment && hs.Deployment < d.ID
		if rd.Active && (IsEnd(hs.State) || earlier) {
			return Outcome{State: StateWaiting}
		}
		// No helper, never began, and the host's last word is an earlier
		// deployment's: this one never ran (its launch never arrived, or the
		// host restarted while it waited for the lock). Nothing changed.
		if !rd.Active && !rd.Steps && earlier {
			return Outcome{State: StateStopped, Code: CodeNoHost, Error: "It never started on the host: nothing was changed. Plan again."}
		}
		return Outcome{State: StateUnknown, Known: d.State, Code: CodeOtherWriter, Error: fmt.Sprintf("state.json on the host is of deployment %d, not of this one.", hs.Deployment)}
	}
	if IsEnd(hs.State) && rd.Active {
		// An active unit wins over an end: the helper is finishing, or a back
		// helper waits for the lock while the old end is still there.
		s := d.State
		if IsEnd(s) || s == StateUnknown || s == StateWaiting {
			s = StateSwitching
		}
		return Outcome{State: s, Host: hs}
	}
	if IsEnd(hs.State) {
		return Outcome{State: hs.State, Code: hs.Code, Error: hs.Error, Host: hs}
	}
	if rd.Active {
		return Outcome{State: hs.State, Host: hs}
	}
	return Outcome{State: StateUnknown, Known: hs.State, Code: CodeHelperGone, Host: hs,
		Error: "The helper on the host stopped in the middle (the host restarted, or it was killed). Stop brings the old version back."}
}

// IsEnd says whether s is an end: live, went_back, stopped or broken.
func IsEnd(s State) bool {
	return s == StateLive || s == StateWentBack || s == StateStopped || s == StateBroken
}

// readTimeout bounds one read of a host.
const readTimeout = 30 * time.Second
