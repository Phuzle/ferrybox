package serversetup

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// lookScript reads what there is to know, as "key=value" lines. It changes
// nothing. What needs root says nothing without it.
const lookScript = `p() { printf '%s=' "$1"; shift; printf '%s' "$*" | tr -d '\000-\037\177' | head -c 500; echo; }
os() { sed -n "s/^$1=//p" /etc/os-release | head -n 1; }
sshd=$(command -v sshd || echo /usr/sbin/sshd)
p uid "$(id -u)"
p os_id "$(os ID)"
p os_version "$(os VERSION_ID)"
p os_name "$(os PRETTY_NAME)"
[ -r /etc/os-release ] || p os_name "$(uname -sr)"
p arch "$(uname -m)"
p hostname "$(hostname 2>/dev/null || cat /etc/hostname)"
z=$(timedatectl show -p Timezone --value 2>/dev/null)
[ -n "$z" ] || z=$(cat /etc/timezone 2>/dev/null)
[ -n "$z" ] || z=$(readlink /etc/localtime | sed 's|.*/zoneinfo/||')
p timezone "$z"
p swap_kb "$(awk '$1 == "SwapTotal:" { print $2 }' /proc/meminfo)"
if [ -e /run/reboot-required ] || [ -e /var/run/reboot-required ]; then p reboot yes; fi
if command -v docker >/dev/null 2>&1; then p docker yes; fi
if [ -d /run/systemd/system ]; then p systemd yes; fi
p machine "$(cat /etc/machine-id)"
p logins "$(awk -F: '$3 >= 1000 && $3 < 60000 && $7 !~ /(nologin|false|sync)$/ { n++ } END { print n + 0 }' /etc/passwd)"
if [ "$(id -u)" = 0 ]; then
	"$sshd" -T 2>/dev/null | awk '$1 == "port" || $1 == "permitrootlogin" || $1 == "passwordauthentication" || $1 == "kbdinteractiveauthentication" || $1 == "challengeresponseauthentication" { print "sshd_" $1 "=" $2 }' | head -n 20
	f=none
	r=$(nft list ruleset 2>/dev/null | awk '
		$1 == "table" { mine = $3 ~ /^(f2b|docker|ferrybox)/ }
		$1 == "chain" { chain = $2 }
		/hook input/ { hook = !mine; if (hook && /policy drop/) n++; next }
		$1 == "}" { hook = 0 }
		hook && $1 != "" && !/f2b-|ufw-|DOCKER/ { n++ }
		END { print n + 0 }')
	if ufw status 2>/dev/null | grep -q '^Status: active'; then f=ufw
	elif systemctl is-active firewalld >/dev/null 2>&1; then f=firewalld
	elif systemctl is-active nftables >/dev/null 2>&1; then f=nftables
	elif [ "$r" != 0 ]; then f=nftables
	fi
	p firewall "$f"
fi
if [ -f ` + stateFile + ` ]; then printf 'state='; head -c 32768 ` + stateFile + ` | tr '\n' ' ' | tr -d '\000-\037\177'; echo; fi
` + paasScript + listenScript + `:
`

// checksScript runs the plugins' check.sh. The scripts need their files next
// to them, so these are in memory (/run) for as long as that takes.
const checksScript = `umask 077
t=$(mktemp -d /run/ferrybox-look.XXXXXX) || exit 1
trap 'rm -rf "$t"' EXIT
trap 'exit 1' HUP INT TERM
w() { mkdir -p "${1%/*}" && printf '%s' "$2" > "$1"; }
check() {
	( . "$t/$1.env"; cd "$t/$1" && exec timeout 20 sh ./check.sh ) </dev/null >/dev/null 2>&1
	echo "ferrybox:check $1 $?"
}
`

const lookLimit = 128 << 10

var (
	osIDPattern      = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,31}$`)
	osVersionPattern = regexp.MustCompile(`^[0-9][0-9.]{0,15}$`)
	archPattern      = regexp.MustCompile(`^[A-Za-z0-9_-]{1,20}$`)
	hostnamePattern  = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9.-]{0,251}[A-Za-z0-9])?$`)
	timezonePattern  = regexp.MustCompile(`^[A-Za-z0-9_+-]{1,30}(/[A-Za-z0-9_+-]{1,30}){0,2}$`)
	machinePattern   = regexp.MustCompile(`^[0-9a-f]{32}$`)
	userPattern      = regexp.MustCompile(`^[a-z][a-z0-9_-]{0,30}$`)
	versionPattern   = regexp.MustCompile(`^[0-9]+(\.[0-9]+){0,2}$`)
)

// supported are the systems that a setup knows.
var supported = map[string][]string{"ubuntu": {"22.04", "24.04", "26.04"}, "debian": {"12", "13"}}

// probe looks at the server at the end of s. public is the ferrybox key that
// the host logs in with, if any: the user step is done when its user has it.
func (c catalog) probe(ctx context.Context, s *session, public string, now time.Time) (Look, error) {
	out, _, err := s.do(ctx, lookScript, time.Minute)
	if err != nil {
		return Look{}, err
	}
	l := parseLook(out, s, now)
	if !l.OS.Supported || !s.root() {
		return l, nil
	}
	script, asked, err := c.checks(l, s, public)
	if err != nil || len(asked) == 0 {
		return l, err
	}
	if out, _, err = s.do(ctx, script, 5*time.Minute); err != nil {
		return Look{}, err
	}
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) != 3 || f[0] != "ferrybox:check" || !slices.Contains(asked, f[1]) {
			continue
		}
		switch f[2] {
		case "0":
			l.Steps[f[1]] = "done"
		case "1":
			l.Steps[f[1]] = "todo"
		}
	}
	l.block(c)
	return l, nil
}

// checks is the script that asks the plugins what is done already, for those
// that can be asked before the user filled anything in.
func (c catalog) checks(l Look, s *session, public string) (script string, asked []string, err error) {
	var b strings.Builder
	b.WriteString(checksScript)
	// The user of an earlier setup, or the one that logs in now.
	login := l.kept.User
	if login == "" && !l.Root {
		login = l.User
	}
	for _, p := range c {
		if !slices.Contains(p.OS, l.OS.ID) {
			continue
		}
		in, ok := map[string]string{}, true
		for _, i := range p.Inputs {
			in[i.ID] = i.Default
			if p.ID == pluginUser && i.ID == inputName && login != "" {
				in[i.ID] = login
			}
			if p.ID == pluginUser && i.ID == inputPublicKey {
				in[i.ID] = public
			}
			ok = ok && (!i.Required || in[i.ID] != "")
		}
		if !ok || p.Guarded && s.conn == "" {
			continue
		}
		env, err := envFile(stepEnv(p, in, s.conn, login, ""))
		if err != nil {
			return "", nil, err
		}
		for _, f := range p.Files {
			if strings.HasSuffix(f.Name, ".sh") && f.Name != "install.sh" {
				fmt.Fprintf(&b, "w \"$t\"/%s/%s %s\n", p.ID, f.Name, quote(f.Text))
			}
		}
		fmt.Fprintf(&b, "w \"$t\"/%s.env %s\ncheck %s\n", p.ID, quote(env), p.ID)
		asked = append(asked, p.ID)
	}
	return b.String(), asked, nil
}

// stepEnv are the variables of a plugin's scripts (plugins/README.md).
func stepEnv(p Plugin, inputs map[string]string, conn, login, guard string) map[string]string {
	env := map[string]string{}
	for _, i := range p.Inputs {
		env[i.Env()] = inputs[i.ID]
	}
	if login != "" && login != "root" {
		env["FB_LOGIN_USER"] = login
	}
	if p.Guarded {
		env["FB_SSH_CONNECTION"] = conn
		if guard != "" {
			env["FB_GUARD"] = guard
		}
	}
	return env
}

func parseLook(out string, s *session, now time.Time) Look {
	if len(out) > lookLimit {
		out = out[:lookLimit]
	}
	kv := map[string]string{}
	var ports []int
	lists := map[string][]string{"listen1": nil, "listen2": nil, "ufw_rule": nil, "disk_kb": nil, "taken": nil, "begun": nil, "shut": nil}
	for _, line := range strings.Split(out, "\n") {
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		if k == "sshd_port" {
			if p := portOf(v); p != 0 && !slices.Contains(ports, p) && len(ports) < 16 {
				ports = append(ports, p)
			}
			continue
		}
		if _, ok := lists[k]; ok {
			lists[k] = append(lists[k], v)
			continue
		}
		if _, twice := kv[k]; !twice {
			kv[k] = strings.TrimSpace(v)
		}
	}
	if f := strings.Fields(s.conn); len(f) == 4 {
		if p := portOf(f[3]); p != 0 && !slices.Contains(ports, p) {
			ports = append(ports, p)
		}
	}
	slices.Sort(ports)
	is := func(re *regexp.Regexp, k string) string {
		if v := strings.Trim(kv[k], `"'`); re.MatchString(v) {
			return v
		}
		return ""
	}
	l := Look{At: now.UTC(), User: s.user, Root: s.how == "root", Sudo: s.how, Reasons: []string{}, Applied: []Applied{},
		Steps: map[string]string{}, Blocked: map[string]string{}, Arch: is(archPattern, "arch"), Hostname: is(hostnamePattern, "hostname"), Timezone: is(timezonePattern, "timezone"),
		Docker: kv["docker"] == "yes", RebootNeeded: kv["reboot"] == "yes", Firewall: "unknown",
		SSH: SSHFacts{Ports: append([]int{}, ports...)}}
	if l.Root {
		l.Sudo = "free"
	}
	if kb, err := strconv.ParseUint(kv["swap_kb"], 10, 40); err == nil {
		l.SwapMB = int(kb / 1024)
	}
	switch f := kv["firewall"]; f {
	case "none", "ufw", "firewalld", "nftables":
		l.Firewall = f
	}
	switch kv["sshd_permitrootlogin"] {
	case "yes":
		l.SSH.RootLogin = "yes"
	case "no":
		l.SSH.RootLogin = "no"
	case "without-password", "prohibit-password", "forced-commands-only":
		l.SSH.RootLogin = "prohibit-password"
	}
	l.kept.SSHD = l.SSH.RootLogin != ""
	l.SSH.PasswordLogin = kv["sshd_passwordauthentication"] == "yes" || kv["sshd_kbdinteractiveauthentication"] == "yes" || kv["sshd_challengeresponseauthentication"] == "yes"
	l.kept.Systemd = kv["systemd"] == "yes"
	l.Listening = parseListening(lists["listen1"], lists["listen2"])
	l.kept.Listened, l.kept.UFW = kv["listen"] == "yes", kv["ufw"] == "yes"
	l.kept.Closing = l.Firewall == "ufw" && (kv["ufw_policy"] == "DROP" || kv["ufw_policy"] == "REJECT")
	for _, o := range l.Listening {
		if ufwAllows(lists["ufw_rule"], o) {
			l.kept.Allowed = append(l.kept.Allowed, o.id())
		}
	}
	if m := is(machinePattern, "machine"); m != "" {
		sum := sha256.Sum256([]byte("ferrybox " + m))
		l.kept.Machine = hex.EncodeToString(sum[:8])
	}
	l.OS = OS{ID: is(osIDPattern, "os_id"), Version: is(osVersionPattern, "os_version"), Name: cleanLine(strings.Trim(kv["os_name"], `"'`), 100)}
	l.OS.judge()
	l.readRoom(kv, lists)
	state, err := parseState([]byte(kv["state"]))
	if err == nil {
		l.Applied, l.kept.User = state.Applied, state.User
	}

	if l.Root && kv["logins"] == "0" {
		l.Reasons = append(l.Reasons, "root is the only login user")
	}
	if l.SSH.PasswordLogin {
		l.Reasons = append(l.Reasons, "it takes passwords for a login")
	}
	if l.Firewall == "none" {
		l.Reasons = append(l.Reasons, "it has no firewall")
	}
	// One of them alone is true of many servers that are in use.
	l.New = len(l.Applied) == 0 && len(l.Reasons) >= 2
	return l
}

func portOf(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil || n < 1 || n > 65535 {
		return 0
	}
	return n
}

// judge says whether a setup can work there.
func (o *OS) judge() {
	if o.Name == "" {
		o.Name = strings.TrimSpace(o.ID + " " + o.Version)
	}
	if slices.Contains(supported[o.ID], o.Version) {
		o.Supported, o.Why = true, ""
		return
	}
	name := o.Name
	if name == "" {
		name = "a system ferrybox does not know"
	}
	o.Why = "ferrybox sets up Ubuntu 22.04, 24.04 and 26.04 and Debian 12 and 13; this is " + name
}

// serverState is /etc/ferrybox/setup.json.
type serverState struct {
	Format  int       `json:"format"`
	User    string    `json:"user,omitempty"`
	Applied []Applied `json:"applied"`
}

// parseState reads it as what it is: a file that root there can write
// anything into.
func parseState(b []byte) (serverState, error) {
	s := serverState{Format: 1, Applied: []Applied{}}
	if len(bytes.TrimSpace(b)) == 0 {
		return s, nil
	}
	var raw serverState
	if err := json.Unmarshal(b, &raw); err != nil {
		return s, errors.New("it is not the JSON that ferrybox writes")
	}
	if raw.Format != 1 {
		return s, fmt.Errorf("it has the format %d, which this ferrybox does not know", raw.Format)
	}
	if userPattern.MatchString(raw.User) && raw.User != "root" {
		s.User = raw.User
	}
	for _, a := range raw.Applied {
		if !namePattern.MatchString(a.ID) || len(a.ID) > 40 || !versionPattern.MatchString(a.Version) || len(a.Version) > 20 || a.At.Year() < 2000 || a.At.Year() > 9000 ||
			slices.ContainsFunc(s.Applied, func(o Applied) bool { return o.ID == a.ID }) || len(s.Applied) >= 100 {
			continue
		}
		a.At = a.At.UTC()
		s.Applied = append(s.Applied, a)
	}
	return s, nil
}

// add notes that a step is done.
func (s *serverState) add(a Applied) {
	s.Applied = slices.DeleteFunc(s.Applied, func(o Applied) bool { return o.ID == a.ID })
	s.Applied = append(s.Applied, a)
}
