package serversetup

import (
	"fmt"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// Listener is a port of the server that a service listens on for others than
// the server itself.
type Listener struct {
	Port    int    `json:"port"`
	Proto   string `json:"proto"`   // tcp or udp
	Process string `json:"process"` // "" if the server does not say
}

func (l Listener) id() string { return fmt.Sprintf("%d/%s", l.Port, l.Proto) }

func (l Listener) String() string {
	s := strconv.Itoa(l.Port)
	if l.Proto != "tcp" {
		s = l.id()
	}
	if l.Process != "" {
		s += " (" + l.Process + ")"
	}
	return s
}

// listenScript prints the ports, as the plugins' public_ports finds them, and
// ufw's own list of its rules (also those that wait for ufw to be turned on).
// A program picks its own name, so every line begins with ferrybox's word. It
// looks twice: a UDP port that a program uses for one question of its own
// looks like a service for a moment.
const listenScript = `listening() {
	ss -Hltunp 2>/dev/null | LC_ALL=C awk -v w="$1" '
		$1 != "tcp" && $1 != "udp" { next }
		{
			a = $5; port = a; sub(/.*:/, "", port); sub(/:[^:]*$/, "", a)
			if (a ~ /^(127\.|\[::1\]|\[::ffff:127\.)/ || port !~ /^[0-9]+$/) next
			name = match($0, /\(\("[^"]*"/) ? substr($0, RSTART + 3, RLENGTH - 4) : ""
			print port, $1, w "=" $1 " " port " " substr(name, 1, 60)
		}' | LC_ALL=C tr -d '\000-\011\013-\037\177' | sort -u -k1,1n -k2,2 | head -n 500 | cut -d' ' -f3-
}
if ss -Hltn >/dev/null 2>&1; then
	p listen yes
	listening listen1
	sleep 1
	listening listen2
fi
if command -v ufw >/dev/null 2>&1; then
	p ufw yes
	p ufw_policy "$(sed -n 's/^DEFAULT_INPUT_POLICY="\{0,1\}\([A-Z]*\)"\{0,1\}.*/\1/p' /etc/default/ufw 2>/dev/null)"
	sed -n 's/^### tuple ### /ufw_rule=/p' /etc/ufw/user.rules 2>/dev/null | LC_ALL=C tr -d '\000-\011\013-\037\177' | cut -c1-300 | head -n 300
fi
`

// maxListening is how many ports ferrybox keeps of a look.
const maxListening = 100

// parseListening reads listen1 and listen2, as "tcp 80 nginx".
func parseListening(first, second []string) []Listener {
	read := func(lines []string) (out []Listener) {
		for _, line := range lines {
			f := strings.SplitN(line, " ", 3)
			if len(f) < 2 || f[0] != "tcp" && f[0] != "udp" {
				continue
			}
			l := Listener{Port: portOf(f[1]), Proto: f[0]}
			if len(f) == 3 {
				l.Process = cleanLine(f[2], 40)
			}
			if l.Port != 0 && !slices.ContainsFunc(out, func(o Listener) bool { return o.id() == l.id() }) {
				out = append(out, l)
			}
		}
		return out
	}
	a, b := read(first), read(second)
	a = slices.DeleteFunc(a, func(l Listener) bool {
		return l.Proto == "udp" && !slices.ContainsFunc(b, func(o Listener) bool { return o.id() == l.id() })
	})
	slices.SortFunc(a, func(x, y Listener) int { return (x.Port-y.Port)*2 + strings.Compare(x.Proto, y.Proto) })
	return append([]Listener{}, a[:min(len(a), maxListening)]...)
}

var ufwPorts = regexp.MustCompile(`^(any|[0-9]{1,5}(:[0-9]{1,5})?(,[0-9]{1,5}(:[0-9]{1,5})?)*)$`)

// ufwAllows says whether ufw's rules let everybody in at l: the first rule
// about it that is for all addresses counts. A rule looks like
//
//	allow tcp 80,443 0.0.0.0/0 any 0.0.0.0/0 Nginx%20Full - in comment=6869
//
// with the action, protocol, ports, to, source port and from. What ferrybox
// does not understand allows nothing.
func ufwAllows(rules []string, l Listener) bool {
	for _, rule := range rules {
		f := strings.Fields(rule)
		if n := len(f); n > 0 && strings.HasPrefix(f[n-1], "comment=") {
			f = f[:n-1]
		}
		if len(f) != 7 && len(f) != 9 || f[len(f)-1] != "in" || f[1] != "any" && f[1] != l.Proto || !ufwPorts.MatchString(f[2]) ||
			f[3] != "0.0.0.0/0" || f[4] != "any" || f[5] != "0.0.0.0/0" {
			continue
		}
		hit := f[2] == "any"
		for _, r := range strings.Split(f[2], ",") {
			from, to, ranged := strings.Cut(r, ":")
			if !ranged {
				to = from
			}
			hit = hit || portOf(from) != 0 && portOf(from) <= l.Port && l.Port <= portOf(to)
		}
		if hit {
			action, _, _ := strings.Cut(f[0], "_") // allow_log
			return action == "allow" || action == "limit"
		}
	}
	return false
}

// ufwOwn are the UDP ports that ufw's own rules let in: DHCP and the search
// for devices in the local network.
var ufwOwn = []int{68, 546, 1900, 5353}

// dockerProxy listens on the ports that Docker publishes. Docker leads their
// connections past ufw, so ufw closes none of them.
const dockerProxy = "docker-proxy"

// closes are the ports that the firewall step would close: not SSH's, not what
// ufw lets in or keeps out already, not what a picked plugin opens.
func (l *Look) closes(picked []Plugin) (closed, docker []Listener) {
	for _, o := range l.Listening {
		switch {
		case l.kept.Closing, slices.Contains(l.kept.Allowed, o.id()):
		case o.Proto == "tcp" && (slices.Contains(l.SSH.Ports, o.Port) || o.Process == "sshd"):
		case o.Proto == "udp" && slices.Contains(ufwOwn, o.Port):
		case slices.ContainsFunc(picked, func(p Plugin) bool {
			return slices.ContainsFunc(p.Ports, func(q Port) bool { return q.Port == o.Port && q.Proto == o.Proto })
		}):
		case o.Process == dockerProxy && l.shut(o):
		case o.Process == dockerProxy:
			docker = append(docker, o)
		default:
			closed = append(closed, o)
		}
	}
	return closed, docker
}

func ids(ls []Listener) []string {
	out := []string{}
	for _, l := range ls {
		out = append(out, l.id())
	}
	return out
}

// listed is ls for a sentence.
func listed(ls []Listener) string {
	const most = 20
	var out []string
	for _, l := range ls[:min(len(ls), most)] {
		out = append(out, l.String())
	}
	s := strings.Join(out, ", ")
	if n := len(ls) - most; n > 0 {
		s += fmt.Sprintf(" and %d more", n)
	}
	return s
}

// warnClosed says what the firewall step closes.
func (s *Service) warnClosed(look *Look, picked []Plugin, warn func(string, ...any)) {
	if !look.kept.Listened {
		warn("ferrybox could not see which ports have a service now. The firewall closes all of them but SSH's and those that ufw allows")
		return
	}
	closed, docker := look.closes(picked)
	if len(closed) > 0 {
		sudo := "sudo "
		if look.Root {
			sudo = ""
		}
		how := fmt.Sprintf("run \"%sufw allow %s\" on the server first", sudo, closed[0].id())
		if !look.kept.UFW {
			how = fmt.Sprintf("run \"%sapt install ufw\" and \"%sufw allow %s\" on the server first", sudo, sudo, closed[0].id())
		}
		for _, p := range s.catalog { // the addon whose service this is, not another one for the same port
			if !p.Base && slices.ContainsFunc(closed, func(l Listener) bool {
				return l.Process == p.ID && slices.ContainsFunc(p.Ports, func(q Port) bool { return q.Port == l.Port && q.Proto == l.Proto })
			}) {
				how += ", or add " + p.Name + " to this setup"
			}
		}
		warn("The firewall closes these ports, which have a service now: %s. To keep one open, %s", listed(closed), how)
	}
	if len(docker) > 0 {
		warn("The firewall does not close these ports, since Docker opens what it publishes past it: %s", listed(docker))
	}
}
