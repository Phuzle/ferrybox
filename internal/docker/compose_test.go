package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/api"
)

func TestComposeFollows(t *testing.T) {
	fine := []string{
		"services:\n  web:\n    image: a\n",
		"services:\n  web:\n    extends: base\n  base: {image: a}\n",
		"services:\n  web:\n    extends: # the same\n      service: base # here\n    image: a\n",
		"services:\n  web:\n    extends: {service: base}\n",
		"services: {web: {extends: base, image: a}}\n",
		"services:\n  web:\n    image: a\n    ports: !override [\"80:80\"]\n    command: tar --include=x\n",
		"x-include: 1\nservices:\n  web: {image: a, environment: {file.include: 1}}\n",
		"# extends and include are words\nservices: {web: {image: a}}\n",
	}
	for _, text := range fine {
		if p := composeFollows(text); p != nil {
			t.Errorf("%q is refused: %+v", text, p)
		}
	}
	for text, line := range map[string]int{
		"services: {}\ninclude: [a.yaml]\n":                                                    2,
		"services: {}\r\n\"include\" : [a.yaml]\n":                                             2,
		"\"in\\x63lude\": [a.yaml]\n":                                                          1,
		"\"\\u0069nclude\": [a.yaml]\n":                                                        1,
		"? \"inc\\\n  lude\"\n: [a.yaml]\n":                                                    0,
		"? include\n: [a.yaml]\n":                                                              0,
		"x: &k include\n*k : [a.yaml]\n":                                                       0,
		"!!binary aW5jbHVkZQ==: [a.yaml]\n":                                                    1,
		"!<tag:yaml.org,2002:binary> aW5jbHVkZQ==: [a.yaml]\n":                                 1,
		"%TAG ! tag:yaml.org,2002:\n---\n!binary aW5jbHVkZQ==: [a.yaml]\n":                     1,
		"!!bin%61ry aW5jbHVkZQ==: [a.yaml]\n":                                                  1,
		"x: 1\u2028include: [a.yaml]\n":                                                        2,
		"{\"services\":{},\"include\":[\"a.yaml\"]}":                                           1,
		"services: {}\n---\ninclude: [a.yaml]\n":                                               3,
		"\ufeffinclude: [a.yaml]\n":                                                            1,
		"services:\n  web:\n    extends:\n      file: a.yaml\n      service: b\n":              3,
		"services:\n  web:\n    extends:\n      service: b\n      file: a.yaml\n":              3,
		"services:\n  web:\n    extends:\n      service: b\n\n      # x\n      file: a.yaml\n": 3,
		"services:\n  web:\n    extends: {file: a.yaml, service: b}\n":                         3,
		"services:\n  web:\n    extends: {service: b, file: a.yaml}\n":                         3,
		"services:\n  web:\n    extends: {service: b, <<: *f}\n":                               3,
		"services:\n  web:\n    extends: *f\n":                                                 3,
		"services:\n  web:\n    label_file: /etc/passwd\n":                                     3,
		"services:\n  web:\n    image: \x00\n":                                                 0,
		"services:\n  web:\n    image: \xff\n":                                                 0,
	} {
		p := composeFollows(text)
		if p == nil {
			t.Errorf("%q goes through", text)
		} else if line > 0 && p.Line != line {
			t.Errorf("%q: line %d, want %d (%s)", text, p.Line, line, p.Text)
		}
	}
}

func TestLineOf(t *testing.T) {
	text := "name: x\nservices:\n  db:\n    image: a\n    volumes:\n      - d:/x\n  # web: no\n  \"web\":\n    ports:\n      - 80\n    image: b\nvolumes:\n  web: {}\n"
	for path, want := range map[string]int{"services": 2, "services db": 3, "services db volumes": 5, "services web": 8, "services web image": 11, "services web nope": 8, "volumes web": 13, "services no": 2, "none": 0} {
		if got := lineOf(text, strings.Fields(path)...); got != want {
			t.Errorf("%s: %d, want %d", path, got, want)
		}
	}
}

func TestDotenvValues(t *testing.T) {
	text := withValues("A=1\nEMPTY=\n# B=2\n", map[string]string{"EMPTY": "x y", "B": "it's \"$HOME\" \\ \n2", "Z": "a$b"})
	same(t, "the file", text, "A=1\nEMPTY='x y'\n# B=2\nB=\"it's \\\"\\$HOME\\\" \\\\ \\n2\"\nZ='a$b'\n")
	same(t, "nothing to add", withValues("A=1", nil), "A=1")
}

const secretYAML = `services:
  db:
    image: postgres:17@sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa
    environment:
      POSTGRES_PASSWORD: hunter2
      POSTGRES_USER: shop
      APP_SECRET: ${APP_SECRET:?set it}
      DATABASE_URL: "postgres://shop:hunter3@db/shop"
      API_KEY: ${API_KEY:-hunter4}
configs:
  key:
    content: |
      -----BEGIN PRIVATE KEY-----
      hunter5
      -----END PRIVATE KEY-----
`

func TestShownText(t *testing.T) {
	shown, n := shownText(secretYAML, false)
	if strings.Contains(shown, "hunter") || n != 4 {
		t.Errorf("%d hidden:\n%s", n, shown)
	}
	for _, still := range []string{"@sha256:aaaa", "POSTGRES_USER: shop", "${APP_SECRET:?set it}"} {
		if !strings.Contains(shown, still) {
			t.Errorf("%s is gone:\n%s", still, shown)
		}
	}
	back, line := keepHidden(strings.Replace(shown, "postgres:17", "postgres:18", 1)+"# end\n", secretYAML, false)
	same(t, "a line that cannot be told", line, 0)
	same(t, "put back", back, strings.Replace(secretYAML, "postgres:17", "postgres:18", 1)+"# end\n")
	if _, line := keepHidden(strings.Replace(shown, "POSTGRES_PASSWORD: "+Hidden, "POSTGRES_PASSWORD: x"+Hidden, 1), secretYAML, false); line != 5 {
		t.Errorf("a changed line that is still hidden: %d", line)
	}

	env := "# the shop\nexport DB_PASSWORD='hunter2'\nTAG=1.2\nREF=${DB_PASSWORD}\nTOKEN=$DB_PASSWORD\nPEM_KEY=\"-----BEGIN KEY-----\nhunter3\n-----END KEY-----\"\nLONG_SECRET='one\nhunter4\nend'\nLAST=1\n"
	shown, n = shownText(env, true)
	same(t, "the .env file", shown, "# the shop\nexport DB_PASSWORD="+Hidden+"\nTAG=1.2\nREF=${DB_PASSWORD}\nTOKEN=$DB_PASSWORD\nPEM_KEY=\""+Hidden+"\nLONG_SECRET="+Hidden+"\nLAST=1\n")
	same(t, "hidden", n, 3)
	back, line = keepHidden(shown, env, true)
	if line != 0 || back != env {
		t.Errorf("line %d, %q", line, back)
	}
	// A dot that was always there is no secret.
	if back, line := keepHidden("# "+Hidden+"\nA=1", "# "+Hidden+"\nA=2", true); line != 0 || back != "# "+Hidden+"\nA=1" {
		t.Errorf("line %d, %q", line, back)
	}
}

// composeRig is a Compose on the fake Docker of ctlRig.
type composeRig struct {
	*ctlRig
	x *Compose
}

func newComposeRig(t *testing.T, server string) *composeRig {
	g := &composeRig{ctlRig: newCtlRig(t)}
	g.Control.Host = server
	g.x = &Compose{Control: g.Control, Server: server}
	stop, err := g.x.Start(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	g.page, g.cli = api.NewHTTPHandler(ctlBackend{}, g.x.Routes()...), api.NewHandler(ctlBackend{}, g.x.Routes()...)
	return g
}

// needProgram is for tests that ask the real docker compose to read files. It
// does not go to Docker for that.
func (g *composeRig) needProgram() {
	g.t.Helper()
	if _, err := g.x.program(context.Background()); err != nil {
		g.t.Skipf("no docker compose here: %v", err)
	}
}

func (g *composeRig) check(h http.Handler, q ComposeRequest) ComposePlan {
	g.t.Helper()
	var p ComposePlan
	g.ask(h, "POST", "/v1/docker/compose/check", jsonOf(q), 200, &p)
	entries, err := os.ReadDir(g.x.root())
	if err != nil {
		g.t.Fatal(err)
	}
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".") && len(g.x.jobs) == 0 { // a job has one while it goes on
			g.t.Errorf("a check left %s", e.Name())
		}
	}
	return p
}

func textsOf(list []ComposeProblem) string {
	var b strings.Builder
	for _, p := range list {
		fmt.Fprintf(&b, "%d %s: %s\n", p.Line, p.Service, p.Text)
	}
	return b.String()
}

const shopYAML = `name: shop
services:
  db:
    image: postgres:${PG:-17}
    environment:
      POSTGRES_PASSWORD: ${DB_PASSWORD:?a password}
    volumes: ["data:/var/lib/postgresql/data"]
    healthcheck: {test: pg_isready, interval: 5s}
    mem_limit: 256m
  migrate:
    image: app:1
    env_file: api.env
    command: migrate --password hunter2
    depends_on: {db: {condition: service_healthy}}
  web:
    image: app:1
    ports: ["8099:80", "127.0.0.1:8100-8101:90-91", "70"]
    depends_on: {migrate: {condition: service_completed_successfully}}
    deploy: {resources: {limits: {cpus: "0.5", memory: 100M}}}
  tools:
    image: ${TOOLS_IMAGE}
    profiles: [tools]
volumes: {data: {}}
`

func TestComposeCheck(t *testing.T) {
	g := newComposeRig(t, "")
	g.needProgram()
	q := ComposeRequest{File: shopYAML}

	p := g.check(g.page, q)
	if p.OK || len(p.Services) != 0 || len(p.Vars) != 4-1 {
		t.Fatalf("%+v", p)
	}
	same(t, "the variables", p.Vars, []ComposeVariable{{Name: "DB_PASSWORD", Required: true, Secret: true}, {Name: "PG", Set: true, Default: "17"}, {Name: "TOOLS_IMAGE"}})

	q.Values = map[string]string{"DB_PASSWORD": "it's $ecret", "TOOLS_IMAGE": "app:1"}
	p = g.check(g.page, q)
	if p.OK || len(p.Missing) != 1 || p.Missing[0].Path != "api.env" || !p.Missing[0].CanAdd || p.Missing[0].Line != 12 || p.Missing[0].For != "env_file" {
		t.Fatalf("%+v", p)
	}

	q.Files = []ComposeTextFile{{Name: "./api.env", Text: "A=1\n"}}
	p = g.check(g.page, q)
	if !p.OK || p.Confirm == "" || p.Name != "shop" || p.NameFrom != "file" || p.Locked || !p.AsksOpen {
		t.Fatalf("%+v", p)
	}
	b, _ := json.Marshal(p)
	if strings.Contains(string(b), "$ecret") || strings.Contains(string(b), "hunter2") {
		t.Errorf("a secret is in %s", b)
	}
	same(t, "volumes", p.Volumes, []ComposeVolume{{Name: "shop_data"}})
	same(t, "networks", p.Networks, []string{"shop_default"})
	same(t, "profiles", p.Profiles, []ComposeProfile{{Name: "tools", Services: []string{"tools"}}})
	names := []string{}
	for _, s := range p.Services {
		names = append(names, fmt.Sprintln(s.Name, s.On, s.Once, s.Health, s.Here))
	}
	same(t, "services", names, []string{"db true false true false\n", "migrate true true false true\n", "tools false false false true\n", "web true false false true\n"})
	web := p.Services[3]
	same(t, "ports", web.Ports, []ComposePort{{Port: Port{Host: 8099, Container: 80, Protocol: "tcp"}}, {Port: Port{Host: 8100, Container: 90, Protocol: "tcp"}},
		{Port: Port{Host: 8101, Container: 91, Protocol: "tcp"}}, {Port: Port{Container: 70, Protocol: "tcp"}}})
	if web.Memory != 100<<20 || web.CPUs != 0.5 || p.Services[0].Memory != 256<<20 || web.Containers[0] != "shop-web-1" {
		t.Errorf("%+v", web)
	}
	if p.Services[1].Command[2] != Hidden {
		t.Errorf("%q", p.Services[1].Command)
	}

	// With its ports open, and the profile on.
	q.OpenPorts, q.Profiles = true, []string{"tools"}
	p = g.check(g.page, q)
	if p.OK || !p.Locked || !p.Services[3].Ports[0].Open || !p.Services[2].On || !p.Profiles[0].On {
		t.Errorf("%+v", p)
	}
	g.refused(g.page, "POST", "/v1/docker/compose/up", jsonOf(q), 423, "locked")
	if p = g.check(g.cli, q); !p.OK || p.Locked {
		t.Errorf("on the socket: %+v", p)
	}
	g.unlocked = true
	if p = g.check(g.page, q); !p.OK || p.Locked {
		t.Errorf("unlocked: %+v", p)
	}
	// What .env says of profiles counts until something else is asked for.
	q.Profiles, q.Env = nil, "COMPOSE_PROFILES=tools\n"
	if p = g.check(g.page, q); !p.Profiles[0].On || !p.Services[2].On {
		t.Errorf("%+v", p)
	}
	q.Profiles = []string{}
	if p = g.check(g.page, q); p.Profiles[0].On || p.Services[2].On {
		t.Errorf("%+v", p)
	}
	if _, err := os.Stat(g.x.home("shop")); err == nil {
		t.Error("a check wrote the project")
	}
}

func TestComposeErrors(t *testing.T) {
	g := newComposeRig(t, "")
	g.needProgram()
	for text, want := range map[string]int{
		"services:\n  web:\n    image: a\n   x: y\n":                    4,
		"services:\n\tweb: {}\n":                                        2,
		"services:\n  web:\n    image: a\n    image: b\n":               4,
		"services:\n  web:\n    image: x\n    imge: a\n":                4,
		"services:\n  web:\n    image: x\n    ports: 80\n":              4,
		"services:\n  db:\n    image: x\n  web:\n    command: x\n":      4,
		"services:\n  web:\n    image: x\n    volumes: [\"data:/x\"]\n": 2,
		"services:\n  web:\n    image: x\n    depends_on: [db]\n":       2,
		"services:\n  web:\n    image: \"a${B\"\n":                      3,
		"hello\n":        1,
		"services: {}\n": 0,
		"name: x\n":      0,
		"services:\n  web:\n    image: x\n    env_file: [\"/etc/passwd\"]\n":        4,
		"services:\n  web:\n    image: x\n    volumes:\n      - ./site:/site\n":     5,
		"services:\n  web:\n    image: x\n    volumes:\n      - ./a.conf:/a.conf\n": 5,
		"services:\n  web:\n    image: x\n    build: .\n  api:\n    build: ./api\n": 6,
	} {
		p := g.check(g.page, ComposeRequest{File: text})
		all := slices.Concat(p.Errors, p.Refused)
		for _, m := range p.Missing {
			all = append(all, ComposeProblem{Line: m.Line, Text: m.Text})
		}
		if p.OK || len(all) == 0 || all[0].Line != want || all[0].Text == "" || strings.Contains(textsOf(all), ".check-") {
			t.Errorf("%q: want line %d, got %s", text, want, textsOf(all))
		} else {
			t.Logf("%s", textsOf(all))
		}
	}
	p := g.check(g.page, ComposeRequest{File: "services: {web: {image: x}}", Env: "A=1\nhunter2 'x\n"})
	if len(p.Errors) != 1 || p.Errors[0].File != ".env" || strings.Contains(textsOf(p.Errors), "hunter2") {
		t.Errorf("%+v", p)
	}
}

// Each version of docker compose words these in its own way.
func TestComposeSaysLine(t *testing.T) {
	const text = "services:\n  web:\n    image: a\n   x: y\n"
	for _, said := range []string{
		"yaml: line 4: did not find expected key",
		"yaml: line 1: did not find expected key",
		"yaml: while parsing a block mapping at line 1, column 3: line 3, column 4: did not find expected key",
	} {
		p := composeSays("failed to parse /x/compose.yaml: "+said, "/x", "", text)
		if p.Line != 4 || !strings.HasSuffix(p.Text, "(did not find expected key).") {
			t.Errorf("%s: %+v", said, p)
		}
	}
	p := composeSays("yaml: line 2, column 1: found character that cannot start any token", "/x", "", "a:\n\tb: c\n")
	if p.Line != 2 || strings.Contains(p.Text, "column") {
		t.Errorf("%+v", p)
	}
	for text, want := range map[string]int{
		text:                                                  4,
		"a:\n  - b: 1\n    c: 2\n   d: 3\n":                   4,
		"a:\n    - b\n   - c\n":                               3,
		"a:\n- b: 1\n  c: 2\n- d\nb: 1\n":                     0,
		"a:\n  b: |\n      x\n    y\n  c: 1\n":                0,
		"a:\n  - >-\n      x\n    y\n  - c\n":                 0,
		"a:\n  b:\n\n # note\n      c: 1\nd: 1":               0,
		"a:\n  - - b\n    - c\n  - d: |2\n     x\n    e: 1\n": 0,
	} {
		if got := misfit(text); got != want {
			t.Errorf("%q: %d, want %d", text, got, want)
		}
	}
}

func TestComposeRefuses(t *testing.T) {
	g := newComposeRig(t, "")
	g.needProgram()
	g.unlocked = true
	with := func(lines string) ComposePlan {
		return g.check(g.page, ComposeRequest{Name: "x", File: "services:\n  web:\n    image: app:1\n    " + strings.ReplaceAll(lines, "\n", "\n    ") + "\n"})
	}
	for _, bad := range []string{
		"privileged: true", "network_mode: host", "network_mode: container:web", "pid: host", "ipc: host", "uts: host", "userns_mode: host", "cgroup: host",
		"cap_add: [SYS_ADMIN]", "cap_add: [ALL]", "devices: [\"/dev/kvm:/dev/kvm\"]", "security_opt: [\"seccomp:unconfined\"]", "volumes_from: [\"container:web\"]",
		"use_api_socket: true", "post_start: [{command: ls, privileged: true}]", "runtime: runsc", "cgroup_parent: /x", "volumes: [\"/var/run/docker.sock:/s\"]",
		"volumes: [\"/:/host\"]", "volumes: [\"~/.ssh:/k\"]", "volumes: [\"/etc:/e:ro\"]", "volumes: [\"" + g.Home + ":/h\"]", "volumes: [\"" + g.x.root() + ":/h\"]",
		"volumes: [\"./.env:/e.txt\"]", "volumes: [\".:/app\"]", "volumes: [\"a:/a\"]", "mem_limit: 1m", "mem_limit: 100g", "cpus: 64",
	} {
		p := with(bad)
		if len(p.Refused)+len(p.Missing) == 0 || p.OK || p.Confirm != "" {
			t.Errorf("%s goes through: %+v", bad, p)
			continue
		}
		t.Logf("%s: %s%v", bad, textsOf(p.Refused), p.Missing)
	}
	for _, good := range []string{"cap_add: [CHOWN]\ncap_drop: [ALL]", "security_opt: [\"no-new-privileges:true\"]", "network_mode: none", "tmpfs: /tmp",
		"volumes: [\"" + g.Home + "/project:/p:ro\"]"} {
		if p := with(good); !p.OK {
			t.Errorf("%s: %+v", good, p)
		}
	}
	// A locked page is not told what is on this computer.
	g.unlocked = false
	p := with("volumes: [\"" + g.Home + "/nothing:/p\"]")
	if p.OK || !p.Locked || len(p.Refused) != 0 {
		t.Errorf("%+v", p)
	}
	g.unlocked = true

	top := func(service, rest string) ComposePlan {
		return g.check(g.page, ComposeRequest{Name: "x", File: "services:\n  web: {image: \"app:1\", " + service + "}\n" + rest})
	}
	for _, c := range [][2]string{
		{"networks: [a]", "networks: {a: {name: host, external: true}}\n"}, {"networks: [a]", "networks: {a: {driver: macvlan}}\n"},
		{"networks: [a]", "networks: {a: {name: nothere, external: true}}\n"},
		{"volumes: [\"ab:/a\"]", "volumes: {ab: {driver_opts: {type: none, o: bind, device: /etc}}}\n"},
		{"volumes: [\"ab:/a\"]", "volumes: {ab: {name: nothere, external: true}}\n"},
		{"secrets: [a]", "secrets: {a: {file: /etc/passwd}}\n"},
		{"container_name: web", ""}, {"ports: [\"18080:80\"]", ""}, {"ports: [\"9:9\", \"9:10\"]", ""},
	} {
		if p := top(c[0], c[1]); len(p.Refused) == 0 || p.OK {
			t.Errorf("%v goes through: %+v", c, p)
		} else {
			t.Logf("%v: %s", c, textsOf(p.Refused))
		}
	}
	// A file of the project may be seen by a container.
	p = g.check(g.page, ComposeRequest{Name: "x", File: "services:\n  web:\n    image: app:1\n    volumes: [\"./nginx.conf:/etc/nginx/nginx.conf\"]\n",
		Files: []ComposeTextFile{{Name: "nginx.conf", Text: "x"}}})
	if !p.OK || p.Services[0].Mounts[0].Type != "file" {
		t.Errorf("%+v", p)
	}
	for _, name := range []string{"../x", "/etc/x", "compose.yaml", ".env", "a/../../b", "", "ferrybox.json"} {
		g.refused(g.page, "POST", "/v1/docker/compose/check", jsonOf(ComposeRequest{File: "x", Files: []ComposeTextFile{{Name: name}}}), 400, "bad_request")
	}
}

// What a file can do to be shown another one: the real program would follow
// these, and here none gets that far.
func TestComposeShowsNoOtherFile(t *testing.T) {
	g := newComposeRig(t, "")
	g.needProgram()
	other := filepath.Join(g.Home, "other.yaml")
	if err := os.WriteFile(other, []byte("services: {z: {image: hunter2}}\nA: hunter2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{
		"include: [%s]\nservices: {}\n", "\"in\\x63lude\": [%s]\nservices: {}\n", "!!binary aW5jbHVkZQ==: [%s]\nservices: {}\n",
		"services:\n  web:\n    extends: {file: %s, service: z}\n", "services:\n  web: {image: a, label_file: %s}\n", "services:\n  web: {image: a, env_file: %s}\n",
		"x-a: &k include\n*k : [%s]\nservices: {}\n", "services: {web: {image: a, secrets: [s]}}\nsecrets: {s: {file: %s}}\n",
	} {
		w := g.ask(g.page, "POST", "/v1/docker/compose/check", jsonOf(ComposeRequest{File: fmt.Sprintf(text, other)}), 200, nil)
		if strings.Contains(w, "hunter2") {
			t.Errorf("%s: %s", text, w)
		}
	}
}

func TestComposeOld(t *testing.T) {
	for v, old := range map[string]bool{"5.8.1": false, "2.35.0": false, "2.34.9": true, "1.29.2": true, "2.40.3-desktop.1": false, "dev": false} {
		if composeOld(v) != old {
			t.Errorf("%s: %v", v, !old)
		}
	}
	if runtime.GOOS == "windows" {
		return
	}
	for _, e := range composeEnv("/home/me", "/opt/bin/docker-compose", "/s.sock") {
		name, _, _ := strings.Cut(e, "=")
		if !slices.Contains([]string{"PATH", "HOME", "DOCKER_HOST", "DOCKER_CONFIG"}, name) && !strings.HasPrefix(name, "COMPOSE_") {
			t.Errorf("%s is handed on", name)
		}
	}
}
