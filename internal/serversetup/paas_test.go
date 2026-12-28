package serversetup

import (
	"fmt"
	"os"
	"slices"
	"strings"
	"testing"
	"time"
)

// paasSetup is setup with Docker and the two addons, on a server that has
// room for them.
func paasSetup(t *testing.T) (*env, *world) {
	e, w := setup(t)
	docker := fakePlugin(pluginDocker, false)
	docker.Base = false
	e.s.catalog = append(slices.Clone(e.s.catalog), docker)
	for id := range paasOf {
		for _, p := range Builtin() {
			if p.ID == id {
				f := fakePlugin(id, false)
				p.Files, p.Hash = f.Files, f.Hash
				p.Conflicts = slices.DeleteFunc(slices.Clone(p.Conflicts), func(o string) bool { return o == "caddy" })
				e.s.catalog = append(e.s.catalog, p)
			}
		}
	}
	w.look.Arch, w.look.MemoryMB, w.look.DiskFreeMB = "x86_64", 1967, 40<<10
	w.look.kept.Room = room{Read: true}
	e.looked("vps", w.look)
	return e, w
}

func TestPaasProblems(t *testing.T) {
	e, w := paasSetup(t)
	docker := func(use string) func(*Look) {
		return func(l *Look) {
			l.Docker, l.Applied = true, []Applied{{ID: pluginDocker, Version: "1", At: time.Now()}}
			l.Steps[pluginDocker], l.kept.Room.DockerUse = "done", use
		}
	}
	taken := func(port int, proto string) func(*Look) {
		return func(l *Look) { l.kept.Room.Taken = []Listener{{port, proto, "nginx"}} }
	}
	for name, c := range map[string]struct {
		look    func(*Look)
		steps   string
		want    string // "" for a plan that can start
		coolify bool   // only the same for Coolify when set
	}{
		"fits":              {nil, "docker dokploy", "", true},
		"no Docker":         {nil, "dokploy", "Dokploy needs Docker: add it", false},
		"both":              {nil, "docker dokploy coolify", "do not go together", false},
		"other is there":    {func(l *Look) { l.Steps["coolify"] = "done" }, "docker dokploy", "Coolify, which is on the server", false},
		"old look":          {func(l *Look) { l.kept.Room = room{} }, "docker dokploy", "look at it again", true},
		"memory":            {func(l *Look) { l.MemoryMB = 980 }, "docker dokploy", "needs 2 GB of memory, and this server has 980 MB", true},
		"disk":              {func(l *Look) { l.DiskFreeMB = 9 << 10 }, "docker dokploy", "of free disk, and this server has 9.0 GB", true},
		"processor":         {func(l *Look) { l.Arch = "armv7l" }, "docker dokploy", "processor (armv7l)", true},
		"web server":        {taken(80, "tcp"), "docker dokploy", "something else uses: 80 (nginx)", true},
		"HTTP/3":            {taken(443, "udp"), "docker dokploy", "443/udp (nginx)", true},
		"admin port":        {taken(3000, "tcp"), "docker dokploy", "3000 (nginx)", false},
		"a port of Coolify": {taken(6002, "tcp"), "docker coolify", "6002 (nginx)", false},
		"not its port":      {taken(6002, "tcp"), "docker dokploy", "", false},
		"our Docker":        {docker("inactive 0 0"), "dokploy", "", true},
		"containers":        {docker("inactive 3 0"), "dokploy", "has containers", true},
		"volumes":           {docker("inactive 0 1"), "dokploy", "or volumes", true},
		"SSH's port":        {func(l *Look) { l.SSH.Ports = []int{22, 3000} }, "docker dokploy", "needs port 3000, which SSH uses here", false},
		"swarm":             {docker("active 0 0"), "dokploy", "part of a swarm", true},
		"silent Docker":     {docker(""), "dokploy", "does not answer", true},
		"their Docker":      {func(l *Look) { docker("inactive 0 0")(l); l.Applied = []Applied{} }, "dokploy", "ferrybox did not install", true},
		"there already": {func(l *Look) {
			docker("active 3")(l)
			taken(80, "tcp")(l)
			l.MemoryMB, l.Steps["dokploy"] = 500, "done"
		}, "dokploy", "", false},
		"begun":            {func(l *Look) { docker("active 3")(l); taken(80, "tcp")(l); l.kept.Room.Begun = []string{"dokploy"} }, "dokploy", "", false},
		"begun, the other": {func(l *Look) { docker("active 3")(l); l.kept.Room.Begun = []string{"coolify"} }, "dokploy", "has containers", false},
	} {
		for _, steps := range []string{c.steps, strings.ReplaceAll(c.steps, "dokploy", "coolify")} {
			if steps != c.steps && !c.coolify {
				continue
			}
			t.Run(name+"/"+steps, func(t *testing.T) {
				l := w.look
				l.Steps = map[string]string{}
				if c.look != nil {
					c.look(&l)
				}
				e.looked("vps", l)
				p := e.plan(req(strings.Fields(steps)...))
				if c.want == "" && len(p.Problems) > 0 || c.want != "" && !slices.ContainsFunc(p.Problems, func(s string) bool { return strings.Contains(s, c.want) }) {
					t.Errorf("want %q, got %q", c.want, p.Problems)
				}
			})
		}
	}
}

func TestPaasWarnings(t *testing.T) {
	e, w := paasSetup(t)
	warnings := func(change func(*Look), public string, steps ...string) string {
		t.Helper()
		l := w.look
		l.Steps = map[string]string{}
		if change != nil {
			change(&l)
		}
		e.looked("vps", l)
		r := req(steps...)
		for i := range r.Steps {
			if _, ok := paasOf[r.Steps[i].ID]; ok && public != "" {
				r.Steps[i].Inputs[inputPublic] = public
			}
		}
		p := e.plan(r)
		if len(p.Problems) > 0 {
			t.Fatalf("%v: %q", steps, p.Problems)
		}
		return strings.Join(p.Warnings, "\n")
	}
	has := func(out string, want bool, words string) {
		t.Helper()
		if strings.Contains(out, words) != want {
			t.Errorf("%q: %t, want %t, in:\n%s", words, !want, want, out)
		}
	}
	const first, open, swarm, user = "first becomes its admin", "open to the whole internet", "ports 2377, 7946 and 4789", "it logs in as deploy"
	out := warnings(nil, "", "docker", "dokploy")
	has(out, true, first)
	has(out, true, swarm)
	has(out, false, open)
	out = warnings(nil, "true", pluginFirewall, "docker", "dokploy")
	has(out, true, open)
	has(out, false, swarm)
	out = warnings(nil, "", "docker", "coolify")
	has(out, true, first)
	has(out, false, user)
	has(out, true, "in root's authorized_keys")
	has(out, false, swarm)
	has(out, false, "port 22")
	has(warnings(nil, "", pluginUser, pluginSSHD, "docker", "coolify"), true, user)
	has(warnings(func(l *Look) { l.SSH.Ports = []int{2222} }, "", "docker", "coolify"), true, "it is on 2222 here")
	there := func(l *Look) { l.Steps["coolify"] = "done"; l.Steps[pluginDocker] = "done" }
	has(warnings(there, "", pluginUser, pluginSSHD), true, "Coolify is on this server")
	has(warnings(there, "", "coolify"), false, first)
}

// TestPaasLooksAgain: a server that got a web server or containers since the
// look is left alone, and Docker is not installed either.
func TestPaasLooksAgain(t *testing.T) {
	e, w := paasSetup(t)
	r := req("docker", "dokploy")
	_, ask, err := e.s.Begin(t.Context(), "vps", r, "")
	if err != nil || ask == nil || ask.Confirm == "" {
		t.Fatalf("%+v %v", ask, err)
	}
	w.mu.Lock()
	w.look.kept.Room.Taken = []Listener{{80, "tcp", "nginx"}} // on 127.0.0.1: not in Listening
	w.mu.Unlock()
	run, _, err := e.s.Begin(t.Context(), "vps", r, ask.Confirm)
	if err != nil {
		t.Fatal(err)
	}
	run = e.wait(run.ID, 20*time.Second)
	if run.State != RunFailed || !strings.Contains(run.Error, "80 (nginx)") || !strings.Contains(run.Error, "Nothing was changed") || w.did[pluginDocker]+w.did["dokploy"] != 0 {
		t.Errorf("%s %q %v", run.State, run.Error, w.did)
	}
}

// TestPaasAsScripts: the scripts check for the same as the plan.
func TestPaasAsScripts(t *testing.T) {
	for id, n := range paasOf {
		dir := "../../plugins/" + id + "/"
		install, err := os.ReadFile(dir + "install.sh")
		if err != nil {
			t.Fatal(err)
		}
		values, err := os.ReadFile(dir + "values.sh")
		if err != nil {
			t.Fatal(err)
		}
		if want := fmt.Sprintf(" %d %d %s\n", n.memoryMB, n.diskGB, strings.Join(n.ports, " ")); !strings.Contains(string(install), want) {
			t.Errorf("%s: no%s in install.sh", id, want)
		}
		if !strings.Contains(string(values), "\nadmin_ports="+n.admin+"\n") {
			t.Errorf("%s: other admin ports", id)
		}
		for _, p := range n.ports {
			if port, _, _ := strings.Cut(p, "/"); !strings.Contains(paasScript, "sport = :"+port+" ") {
				t.Errorf("%s: the look does not ask for port %s", id, port)
			}
		}
	}
}

func TestShutPorts(t *testing.T) {
	l := Look{Listening: []Listener{{3000, "tcp", dockerProxy}, {5432, "tcp", dockerProxy}}, kept: lookKept{Room: room{Shut: []string{"dokploy"}}}}
	if closed, docker := l.closes(nil); len(closed) != 0 || len(docker) != 1 || docker[0].Port != 5432 {
		t.Errorf("%v %v", closed, docker)
	}
}

func TestPaasBlocked(t *testing.T) {
	e, w := paasSetup(t)
	l := w.look
	l.Steps, l.Blocked = map[string]string{"coolify": "done"}, map[string]string{}
	if l.block(e.s.catalog); len(l.Blocked) != 0 {
		t.Errorf("a server with room: %v", l.Blocked)
	}
	l.MemoryMB, l.DiskFreeMB = 964, 9<<10
	l.block(e.s.catalog)
	if want := "Needs 2 GB of memory, and this server has 964 MB. Needs 15 GB of free disk, and this server has 9.0 GB"; len(l.Blocked) != 1 || l.Blocked["dokploy"] != want {
		t.Errorf("a small server: %v", l.Blocked)
	}
}
