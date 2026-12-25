package serversetup

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"
)

func (e *env) plan(r PlanRequest) Plan {
	e.t.Helper()
	p, err := e.s.plan(context.Background(), "vps", r)
	if err != nil {
		e.t.Fatal(err)
	}
	return p
}

func TestPlan(t *testing.T) {
	e, _ := setup(t)
	// The order is ferrybox's, whatever order the request has.
	p := e.plan(req("swap", pluginSSHD, pluginUser, "updates"))
	var ids []string
	for _, s := range p.Steps {
		ids = append(ids, s.ID)
		if s.Guarded != (s.ID == pluginSSHD) {
			t.Errorf("%s: guarded %t", s.ID, s.Guarded)
		}
	}
	if got := strings.Join(ids, " "); got != "updates user sshd swap" || len(p.Problems) != 0 || p.GuardSeconds != guardSeconds {
		t.Fatalf("%s %v %d", got, p.Problems, p.GuardSeconds)
	}
	if p.After.HostEntry != EntryChanged || !strings.Contains(p.After.Lines, "User deploy") {
		t.Errorf("after: %+v", p.After)
	}
	b := p.basis
	if b.User != "deploy" || b.Key != e.key.ID || strings.Contains(b.Public, "someone@laptop") || b.Steps[1].Inputs[inputPublicKey] != b.Public {
		t.Errorf("basis: %+v", b)
	}
	if again := e.plan(req("updates", pluginUser, pluginSSHD, "swap")); again.Hash != p.Hash {
		t.Error("the same plan has two hashes")
	}
	other := req("swap", pluginSSHD, pluginUser, "updates")
	other.Steps[0].Inputs["size"] = "1G"
	if e.plan(other).Hash == p.Hash {
		t.Error("another value, but the same hash")
	}
	// Steps that change no login leave the host entry alone.
	if p := e.plan(PlanRequest{Steps: []StepRequest{{ID: "swap"}}}); p.After.HostEntry != "" || len(p.Problems) != 0 {
		t.Errorf("%+v %v", p.After, p.Problems)
	}
}

func TestPlanProblems(t *testing.T) {
	e, w := setup(t)
	with := func(r PlanRequest, id, input, value string) PlanRequest {
		for i := range r.Steps {
			if r.Steps[i].ID == id {
				r.Steps[i].Inputs[input] = value
			}
		}
		return r
	}
	key := func(name string) PlanRequest { r := req(pluginUser); r.Key = name; return r }
	debian := func(l *Look) { l.OS.ID, l.OS.Version = "debian", "12" }
	caddy := func() PlanRequest { return with(req("caddy"), "caddy", "domain", "a.example.com") }
	for name, c := range map[string]struct {
		look func(*Look)
		r    PlanRequest
		want string
	}{
		"nothing picked":      {nil, req(), "pick at least one step"},
		"system":              {func(l *Look) { l.OS = OS{ID: "fedora", Version: "42", Name: "Fedora 42"}; l.OS.judge() }, req("updates"), "this is Fedora 42"},
		"sudo password":       {func(l *Look) { l.Root, l.Sudo, l.User = false, "password", "ana" }, req("updates"), "ferrybox never sends one"},
		"no sudo":             {func(l *Look) { l.Root, l.Sudo, l.User = false, "none", "ana" }, req("updates"), "ana may not use sudo"},
		"no systemd":          {func(l *Look) { l.kept.Systemd = false }, req("updates"), "does not run systemd"},
		"sshd without a user": {nil, req(pluginSSHD), "add the user step too"},
		"firewalld":           {func(l *Look) { l.Firewall = "firewalld" }, req(pluginFirewall), "leaves alone"},
		"needs":               {debian, req("nginx"), "Nginx needs Updates"},
		"not on this system":  {nil, req("updates", "nginx"), "Nginx does not work on"},
		"conflict":            {debian, with(req("updates", "caddy", "nginx"), "caddy", "domain", "a.example.com"), "do not go together"},
		"conflict there":      {func(l *Look) { l.Steps["nginx"] = "done" }, caddy(), "which is on the server"},
		"missing value":       {nil, req("caddy"), "Caddy, Domain: fill this in"},
		"bad host":            {nil, with(req("caddy"), "caddy", "domain", "-a.example.com"), "not a host name"},
		"shell in a value":    {nil, with(req("caddy"), "caddy", "domain", "a.com;reboot"), "Caddy, Domain: use letters"},
		"bad email":           {nil, with(caddy(), "caddy", "email", "me"), "not an email"},
		"bad bool":            {nil, with(caddy(), "caddy", "www", "maybe"), "true or false"},
		"bad choice":          {nil, with(req("swap"), "swap", "size", "9G"), "pick one of 1G, 2G"},
		"root as user":        {nil, with(req(pluginUser), pluginUser, inputName, "root"), "other than root"},
		"bad user":            {nil, with(req(pluginUser), pluginUser, inputName, "Deploy Me"), "small letters"},
		"no key":              {nil, key(""), "pick a ferrybox key"},
		"unknown key":         {nil, key("nope"), `the key "nope"`},
	} {
		t.Run(name, func(t *testing.T) {
			l := w.look
			l.Steps = map[string]string{}
			if c.look != nil {
				c.look(&l)
			}
			e.looked("vps", l)
			p := e.plan(c.r)
			if !slices.ContainsFunc(p.Problems, func(s string) bool { return strings.Contains(s, c.want) }) {
				t.Errorf("no %q in %q", c.want, p.Problems)
			}
			_, ask, err := e.s.Begin(context.Background(), "vps", c.r, "")
			if err != nil || ask == nil || ask.Confirm != "" {
				t.Errorf("a plan with problems gets a token: %+v %v", ask, err)
			}
		})
	}
}

const otherKey = "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA someone@else"

func TestPlanRefused(t *testing.T) {
	e, _ := setup(t)
	bad := map[string]PlanRequest{
		"unknown step":  req("rm-rf"),
		"twice":         req("updates", "updates"),
		"unknown value": {Steps: []StepRequest{{ID: "swap", Inputs: map[string]string{"guard": "x"}}}},
		"own key line":  {Key: "deploy-key", Steps: []StepRequest{{ID: pluginUser, Inputs: map[string]string{inputName: "deploy", inputPublicKey: otherKey}}}},
	}
	for name, r := range bad {
		if _, err := e.s.plan(context.Background(), "vps", r); !errors.Is(err, errBad) {
			t.Errorf("%s: %v", name, err)
		}
	}
	for _, h := range []string{"nope", "-oProxyCommand=x", ""} {
		if _, err := e.s.plan(context.Background(), h, req("updates")); !errors.Is(err, ErrNotFound) {
			t.Errorf("host %q: %v", h, err)
		}
	}
}

func TestPlanNeedsALook(t *testing.T) {
	w := newWorld()
	e := newEnv(t, w.set)
	e.alias("vps", "HostName 192.0.2.1", "User root")
	if p := e.plan(req("updates")); !slices.Contains(p.Problems, "look at the server first") {
		t.Errorf("%q", p.Problems)
	}
	e.looked("vps", w.look)
	if p := e.plan(req("updates")); len(p.Problems) != 0 {
		t.Errorf("%q", p.Problems)
	}
	// The name leads somewhere else now: that look was at another server.
	e.alias("vps", "HostName 192.0.2.9", "User root")
	if p := e.plan(req("updates")); !slices.Contains(p.Problems, "look at the server first") {
		t.Errorf("%q", p.Problems)
	}
	if l, _, err := e.s.Of(context.Background(), "vps"); l != nil || err != nil {
		t.Errorf("an old look: %+v %v", l, err)
	}
}

// A host of the user's own configuration is never edited: its lines are
// shown.
func TestPlanOwnHost(t *testing.T) {
	w := newWorld()
	e := newEnv(t, w.set)
	e.config("Host vps\n  HostName 192.0.2.1\n  User root\n")
	e.looked("vps", w.look)
	p := e.plan(req(pluginUser, pluginSSHD))
	if p.After.HostEntry != EntryShown || !strings.Contains(p.After.Lines, "User deploy") || len(p.Problems) != 0 {
		t.Errorf("%+v %q", p.After, p.Problems)
	}
	if !slices.ContainsFunc(p.Warnings, func(s string) bool { return strings.Contains(s, "your own ssh config") }) {
		t.Errorf("warnings: %q", p.Warnings)
	}
}

func TestConfirm(t *testing.T) {
	e, w := realTime(t)
	runs := func(path string, r PlanRequest) (int, Ask) {
		var a Ask
		return e.call("POST", "/v1/hosts/vps/setup/runs"+path, confirmed(r, dashboardPassword), &a), a
	}
	stale := func(what, token string, r PlanRequest) {
		t.Helper()
		if code, b := runs("?confirm="+token, r); code != http.StatusConflict || b.Code != "confirm_stale" || b.Confirm == "" || b.Plan.Hash == "" {
			t.Errorf("%s: %d %+v", what, code, b)
		}
	}
	code, a := runs("", req("updates"))
	if code != http.StatusConflict || a.Confirm == "" || a.Expires == nil || a.Plan.Hash == "" || a.Code != "" {
		t.Fatalf("%d %+v", code, a)
	}
	stale("another plan", a.Confirm, req("updates", "swap"))
	stale("spent by that", a.Confirm, req("updates"))
	_, a = runs("", req("updates"))
	l := w.look
	l.Firewall = "ufw"
	e.looked("vps", l)
	stale("the server is another one now", a.Confirm, req("updates"))
	_, a = runs("", req("updates"))
	e.s.catalog = append(catalog{}, e.s.catalog...)
	e.s.catalog[0].Files = []File{{"check.sh", "exit 1\n"}, {"install.sh", "exit 4\n"}}
	e.s.catalog[0] = rehash(e.s.catalog[0])
	stale("ferrybox was updated in between", a.Confirm, req("updates"))
	if len(w.calls()) != 0 {
		t.Errorf("the server was called without a yes: %q", w.calls())
	}
	e.looked("vps", w.look)
	_, a = runs("", req("updates"))
	var run Run
	if code := e.call("POST", "/v1/hosts/vps/setup/runs?confirm="+a.Confirm, confirmed(req("updates"), dashboardPassword), &run); code != http.StatusAccepted || run.State != RunRunning {
		t.Fatalf("%d %+v", code, run)
	}
	e.wait(run.ID, 20*time.Second)
	if run.GuardSeconds != guardSeconds {
		t.Errorf("guard_seconds of a started run: %d", run.GuardSeconds)
	}
	if e.call("GET", "/v1/setup-runs/"+run.ID, nil, &run); run.GuardSeconds != guardSeconds {
		t.Errorf("guard_seconds: %d", run.GuardSeconds)
	}
	stale("used", a.Confirm, req("updates"))
}

func TestRoutes(t *testing.T) {
	e, _ := setup(t)
	var list struct {
		Plugins []Plugin `json:"plugins"`
	}
	if code := e.call("GET", "/v1/plugins", nil, &list); code != 200 || len(list.Plugins) != len(e.s.catalog) || len(list.Plugins[0].Files) == 0 {
		t.Errorf("plugins: %d %+v", code, list)
	}
	run := e.wait(e.begin("vps", req("updates")).ID, 20*time.Second)
	for _, c := range []struct {
		method, path string
		body         any
		code         int
	}{
		{"GET", "/v1/hosts/vps/setup", nil, 200},
		{"GET", "/v1/hosts/nope/setup", nil, 404},
		{"POST", "/v1/hosts/nope/setup/look", nil, 404},
		{"POST", "/v1/hosts/vps/setup/plan", req("updates"), 200},
		{"POST", "/v1/hosts/vps/setup/plan", `{"steps":[],"host":"x"}`, 400},
		{"POST", "/v1/hosts/vps/setup/plan", `not json`, 400},
		{"POST", "/v1/hosts/vps/setup/plan", confirmed(req("updates"), "x"), 400}, // only a start takes it
		{"POST", "/v1/hosts/vps/setup/plan", req("nope"), 400},
		{"GET", "/v1/setup-runs/" + run.ID, nil, 200},
		{"GET", "/v1/setup-runs/..%2f..%2fx", nil, 404},
		{"GET", "/v1/setup-runs/abcdef012345", nil, 404},
		{"GET", "/v1/setup-runs/" + run.ID + "/log?step=updates", nil, 200},
		{"GET", "/v1/setup-runs/" + run.ID + "/log?step=..%2f..%2fferrybox.db", nil, 404},
		{"GET", "/v1/setup-runs/" + run.ID + "/log?step=updates&after=-1", nil, 400},
		{"GET", "/v1/setup-runs/" + run.ID + "/log?step=updates&after=999999", nil, 400},
		{"POST", "/v1/setup-runs/" + run.ID + "/resume", nil, 409},
		{"POST", "/v1/setup-runs/" + run.ID + "/cancel", nil, 409},
	} {
		var got map[string]any
		if code := e.call(c.method, c.path, c.body, &got); code != c.code {
			t.Errorf("%s %s: %d, want %d: %v", c.method, c.path, code, c.code, got)
		}
		if words, _ := got["error"].(string); c.code >= 400 && words == "" {
			t.Errorf("%s %s: no words", c.method, c.path)
		}
	}
	var log struct {
		Text string
		Next int64
		Done bool
	}
	e.call("GET", "/v1/setup-runs/"+run.ID+"/log?step=updates&after=0", nil, &log)
	if log.Text != "doing updates\n" || log.Next != int64(len(log.Text)) || !log.Done {
		t.Errorf("%+v", log)
	}
	for _, kind := range []string{ChangeRun, ChangeStep, ChangeRuns} {
		if !slices.Contains(e.rec.kinds, kind) {
			t.Errorf("no %s in %q", kind, e.rec.kinds)
		}
	}
}

// A part of the log never ends inside a character, and going on from next
// gives all of it.
func TestLogParts(t *testing.T) {
	l := logs{t.TempDir()}
	want := "x" + strings.Repeat("\u65e5\u672c\u00e9", 3*maxLogPart/8)
	if _, err := l.write("abcdef", "updates", 0, want); err != nil {
		t.Fatal(err)
	}
	var got strings.Builder
	for after := int64(0); after < int64(len(want)); {
		text, next, err := l.read("abcdef", "updates", after)
		if err != nil || next <= after || strings.Contains(text, "\ufffd") {
			t.Fatalf("at %d: next %d, %v", after, next, err)
		}
		got.WriteString(text)
		after = next
	}
	if got.String() != want {
		t.Error("the parts are not the log")
	}
}
