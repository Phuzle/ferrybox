package serversetup

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// paas is what ferrybox knows of an addon that brings a web server and an
// admin page of its own, beside its plugin.json. Its scripts check the same
// (plugins/lib/paas.sh), but only after Docker's step has run.
type paas struct {
	memoryMB int // a server sold with 2 GB shows less than 2048
	diskGB   int
	ports    []string // that it has to have for itself, also on 127.0.0.1
	admin    string   // the ports of its admin page
}

var paasOf = map[string]paas{
	"dokploy": {1700, 15, []string{"80/tcp", "443/tcp", "443/udp", "3000/tcp"}, "3000"},
	"coolify": {1700, 10, []string{"80/tcp", "443/tcp", "443/udp", "8000/tcp", "6001/tcp", "6002/tcp"}, "8000,6001,6002"},
}

const (
	pluginDocker  = "docker"
	pluginCoolify = "coolify"
	dockerUnused  = "inactive 0 0" // of room.DockerUse
	inputPublic   = "public"       // opens the admin page to the internet

	factAdminPage  = "admin_page"  // tunnel or public
	factAdminPorts = "admin_ports" // "8000,6001,6002": the page's first
)

// paasScript reads what these addons need to know before anything is changed.
const paasScript = `p memory_kb "$(awk '$1 == "MemTotal:" { print $2 }' /proc/meminfo)"
for d in / /var/lib /var/lib/docker /var/lib/containerd; do
	if [ -d "$d" ]; then echo "disk_kb=$(df -Pk "$d" 2>/dev/null | awk 'NR == 2 { print $4 }')"; fi
done
ss -Hltunp '( sport = :80 or sport = :443 or sport = :3000 or sport = :8000 or sport = :6001 or sport = :6002 )' 2>/dev/null | LC_ALL=C awk '
	$1 == "tcp" || $1 == "udp" {
		port = $5; sub(/.*:/, "", port)
		print "taken=" $1 " " port " " (match($0, /\(\("[^"]*"/) ? substr($0, RSTART + 3, RLENGTH - 4) : "")
	}' | LC_ALL=C tr -d '\000-\011\013-\037\177' | cut -c1-80 | sort -u | head -n 50
if [ "$(id -u)" = 0 ]; then
	p room yes
	if command -v docker >/dev/null 2>&1; then
		p docker_use "$(timeout 15 docker info --format '{{.Swarm.LocalNodeState}} {{.Containers}}' 2>/dev/null && timeout 15 docker volume ls -q 2>/dev/null | wc -l)"
	fi
	for id in dokploy coolify; do
		if [ -e "/var/lib/ferrybox/$id.begun" ]; then echo "begun=$id"; fi
		if systemctl is-active --quiet "ferrybox-closed-$id.service" 2>/dev/null; then echo "shut=$id"; fi
	done
fi
`

// room is what a server has for these addons.
type room struct {
	Read      bool       `json:"read"`       // ferrybox could read all of it
	Taken     []Listener `json:"taken"`      // of the ports they need, also those only for the server itself
	DockerUse string     `json:"docker_use"` // swarm state and numbers of containers and volumes; "" if Docker does not say
	Begun     []string   `json:"begun"`      // addons whose installation is not finished
	Shut      []string   `json:"shut"`       // addons whose admin page ferrybox keeps closed from outside
}

func (l *Look) readRoom(kv map[string]string, lists map[string][]string) {
	mb := func(s string) int {
		kb, err := strconv.ParseUint(s, 10, 50)
		if err != nil {
			return 0
		}
		return int(kb / 1024)
	}
	l.MemoryMB = mb(kv["memory_kb"])
	for i, v := range lists["disk_kb"] {
		if free := mb(v); i == 0 || free < l.DiskFreeMB {
			l.DiskFreeMB = free
		}
	}
	known := func(ids []string) (out []string) {
		for _, id := range ids {
			if _, ok := paasOf[id]; ok && !slices.Contains(out, id) {
				out = append(out, id)
			}
		}
		return out
	}
	l.kept.Room = room{Read: kv["room"] == "yes" && l.MemoryMB > 0 && len(lists["disk_kb"]) > 0, Taken: parseListening(lists["taken"], lists["taken"]),
		DockerUse: cleanLine(kv["docker_use"], 40), Begun: known(lists["begun"]), Shut: known(lists["shut"])}
}

// paasProblems are the reasons not to put p on the server, to be read after
// its name. An addon that is there already, or that ferrybox began to install,
// gets none.
func (l *Look) paasProblems(p Plugin) []string {
	n, ok := paasOf[p.ID]
	if !ok || l.Steps[p.ID] == "done" || slices.Contains(l.kept.Room.Begun, p.ID) {
		return nil
	}
	if !l.kept.Room.Read {
		return []string{"needs to know more about the server: look at it again"}
	}
	var out []string
	problem := func(format string, args ...any) { out = append(out, fmt.Sprintf(format, args...)) }
	if l.Arch != "x86_64" && l.Arch != "aarch64" {
		problem("does not run on this server's processor (%s)", l.Arch)
	}
	if l.MemoryMB < n.memoryMB {
		problem("needs 2 GB of memory, and this server has %d MB", l.MemoryMB)
	}
	if l.DiskFreeMB < n.diskGB<<10 {
		problem("needs %d GB of free disk, and this server has %.1f GB", n.diskGB, float64(l.DiskFreeMB)/1024)
	}
	for _, port := range l.SSH.Ports {
		if slices.Contains(strings.Split(n.admin, ","), strconv.Itoa(port)) {
			problem("needs port %d, which SSH uses here", port)
		}
	}
	var taken []Listener
	for _, o := range l.kept.Room.Taken {
		if slices.Contains(n.ports, o.id()) {
			taken = append(taken, o)
		}
	}
	if len(taken) > 0 {
		problem("needs ports that something else uses: %s. Stop that program first, or use another server", listed(taken))
	}
	if l.Docker {
		ours := slices.ContainsFunc(l.Applied, func(a Applied) bool { return a.ID == pluginDocker })
		switch {
		case !ours:
			problem("changes how Docker works, and there is a Docker here that ferrybox did not install. Use a server without Docker")
		case l.kept.Room.DockerUse == "":
			problem("needs Docker, which is installed here but does not answer")
		case l.kept.Room.DockerUse != dockerUnused:
			problem("wants a Docker of its own, and the one here has containers or volumes, or is part of a swarm. Use another server")
		}
	}
	return out
}

// block says of each addon in c why it does not fit, as sentences.
func (l *Look) block(c catalog) {
	for _, p := range c {
		for _, why := range l.paasProblems(p) {
			l.Blocked[p.ID] = strings.TrimPrefix(l.Blocked[p.ID]+". "+strings.ToUpper(why[:1])+why[1:], ". ")
		}
	}
}

// paasWarnings say what the user should know before the yes.
func (l *Look) paasWarnings(p Plugin, inputs map[string]string, login string, has func(string) bool, warn func(string, ...any)) {
	n, ok := paasOf[p.ID]
	if !ok {
		return
	}
	page, _, _ := strings.Cut(n.admin, ",")
	there := l.Steps[p.ID] == "done"
	if inputs[inputPublic] == "true" {
		warn("%s's admin page (port %s) will be open to the whole internet, without HTTPS at first. The first visitor becomes its admin, and with that can do anything on the server", p.Name, page)
	}
	if there {
		for _, in := range p.Inputs {
			if in.ID != inputPublic && inputs[in.ID] != in.Default {
				warn("%s is on the server already, so \"%s\" changes nothing: set it in %s itself", p.Name, in.Label, p.Name)
			}
		}
		return
	}
	warn("Whoever opens %s's admin page first becomes its admin. Open it and make the first account as soon as the setup ends: ferrybox shows you how", p.Name)
	if l.Firewall == "none" && !has(pluginFirewall) && p.ID != pluginCoolify {
		warn("%s uses Docker Swarm, whose ports 2377, 7946 and 4789 everyone can reach on a server without a firewall: add the firewall to this setup", p.Name)
	}
	if p.ID != pluginCoolify {
		return
	}
	if (l.SSH.RootLogin == "no" || has(pluginSSHD)) && login != "root" {
		warn("Coolify gets an SSH key of its own to this server, named \"coolify\" in %s's authorized_keys. Whoever controls Coolify controls the server. root's login is off, so it logs in as %s, which Coolify calls experimental", login, login)
	} else {
		warn("Coolify gets an SSH key of its own to this server, named \"coolify\" in root's authorized_keys. Whoever controls Coolify controls the server")
	}
	if len(l.SSH.Ports) > 0 && !slices.Contains(l.SSH.Ports, 22) {
		warn("Coolify looks for SSH on port 22, and it is on %d here: after the setup, change the port of the server \"localhost\" in Coolify", l.SSH.Ports[0])
	}
}

// paas are those of steps that this file is about.
func (c catalog) paas(steps []basisStep) catalog {
	var out catalog
	for _, st := range steps {
		if p, ok := c.get(st.ID); ok && paasOf[p.ID].admin != "" {
			out = append(out, p)
		}
	}
	return out
}

// adminFact says whether v is what step may say about its admin page. The
// ports go into a command that the user copies, so only the known ones count.
func adminFact(step, k, v string) bool {
	n, ok := paasOf[step]
	return ok && (k == factAdminPage && (v == "tunnel" || v == "public") || k == factAdminPorts && v == n.admin)
}

// shut says whether ferrybox keeps o closed from outside, as an admin page's
// port.
func (l *Look) shut(o Listener) bool {
	return o.Proto == "tcp" && slices.ContainsFunc(l.kept.Room.Shut, func(id string) bool {
		return slices.Contains(strings.Split(paasOf[id].admin, ","), strconv.Itoa(o.Port))
	})
}
