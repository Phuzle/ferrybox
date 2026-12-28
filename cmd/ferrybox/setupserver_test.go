package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/serversetup"
)

func TestSetupServerUsage(t *testing.T) {
	keysEnv(t)
	t.Setenv("FERRYBOX_WORKSPACE", shortTempDir(t))
	for _, c := range []struct {
		args []string
		code int
		want string
	}{
		{[]string{}, exitUsage, "Usage"},
		{[]string{"a", "b"}, exitUsage, "Usage"},
		{[]string{"-look", "-dry-run", "vps"}, exitUsage, "Usage"},
		{[]string{"-resume", "-user", "x", "vps"}, exitUsage, "Usage"},
		{[]string{"-input", "domain=x", "vps"}, exitUsage, "step.name=value"},
		{[]string{"vps"}, exitError, "needs the daemon"},
	} {
		code, _, errOut := runCLI(append([]string{"setup-server"}, c.args...)...)
		if code != c.code || !strings.Contains(errOut, c.want) {
			t.Errorf("%v: exit %d (want %d), stderr %q", c.args, code, c.code, errOut)
		}
	}
}

func TestPluginsCommand(t *testing.T) {
	out := mustRun(t, "plugins", "ls")
	for _, p := range serversetup.Builtin() {
		if !strings.Contains(out, p.ID) || !strings.Contains(out, p.Summary) {
			t.Errorf("no %s in:\n%s", p.ID, out)
		}
	}
	if out = mustRun(t, "plugins", "show", "user"); !strings.Contains(out, "---- install.sh") || strings.Contains(out, "user.public_key") || !strings.Contains(out, "user.name=") {
		t.Errorf("show:\n%s", out)
	}
	if code, _, errOut := runCLI("plugins", "show", "nope"); code != exitError || !strings.Contains(errOut, "plugins ls") {
		t.Errorf("%d %s", code, errOut)
	}
}

// fakeSetups answers as the daemon does, for a server that is new.
type fakeSetups struct {
	mu     sync.Mutex
	hash   []string // of the plan, one per answer; the last stays
	req    serversetup.PlanRequest
	tokens []string // that came back
	after  string
	state  string
	starts int
}

func (f *fakeSetups) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	plan := func() serversetup.Plan {
		json.NewDecoder(r.Body).Decode(&f.req)
		p := serversetup.Plan{Hash: f.hash[0], Host: "vps", GuardSeconds: 90, After: serversetup.After{HostEntry: f.after, Lines: "User deploy\nIdentitiesOnly yes"}}
		if len(f.hash) > 1 {
			f.hash = f.hash[1:]
		}
		for _, s := range f.req.Steps {
			p.Steps = append(p.Steps, serversetup.PlanStep{ID: s.ID, Name: "Step " + s.ID, Summary: "Does " + s.ID, Guarded: s.ID == "sshd"})
		}
		return p
	}
	run := func(state string) serversetup.Run {
		out := serversetup.Run{ID: "abcdef", Host: "vps", State: state, After: serversetup.After{HostEntry: f.after, Lines: "User deploy\nIdentitiesOnly yes"}}
		for _, s := range f.req.Steps {
			st := serversetup.Step{ID: s.ID, Name: "Step " + s.ID, State: serversetup.StepDone}
			if s.ID == "tailscale" {
				st.Facts = map[string]string{"login_url": "https://login.tailscale.com/a/1"}
			}
			switch s.ID {
			case "dokploy":
				st.Facts = map[string]string{"admin_page": "public", "admin_ports": "3000"}
			case "coolify":
				st.Facts = map[string]string{"admin_page": "tunnel", "admin_ports": "8000,6001,6002"}
			}
			if s.ID == "sshd" && state == serversetup.RunFailed {
				st.State = serversetup.StepPutBack
			}
			out.Steps = append(out.Steps, st)
		}
		if state == serversetup.RunFailed {
			out.Error = "the server put everything back"
		}
		return out
	}
	switch r.Method + " " + r.URL.Path {
	case "GET /v1/prompts":
		api.WriteJSON(w, 200, map[string]any{"prompts": []any{}})
	case "GET /v1/plugins":
		api.WriteJSON(w, 200, map[string]any{"plugins": serversetup.Builtin()})
	case "POST /v1/hosts/vps/setup/look":
		api.WriteJSON(w, 200, serversetup.Look{OS: serversetup.OS{Name: "Ubuntu 24.04 LTS", Supported: true}, User: "root", Root: true, Sudo: "free", New: true,
			Reasons: []string{"it has no firewall"}, Firewall: "none", Steps: map[string]string{"updates": "done"},
			Listening: []serversetup.Listener{{Port: 22, Proto: "tcp", Process: "sshd"}, {Port: 443, Proto: "udp", Process: "caddy"}}})
	case "POST /v1/hosts/vps/setup/plan":
		api.WriteJSON(w, 200, plan())
	case "POST /v1/hosts/vps/setup/runs":
		p, token := plan(), r.URL.Query().Get("confirm")
		if token != "" {
			f.tokens = append(f.tokens, token)
		}
		if token != "" && token == "token-"+p.Hash {
			f.starts++
			api.WriteJSON(w, 202, run(serversetup.RunRunning))
			return
		}
		code := ""
		if token != "" {
			code = "confirm_stale"
		}
		api.WriteJSON(w, 409, serversetup.Ask{Error: "confirm", Code: code, Confirm: "token-" + p.Hash, Plan: p})
	case "GET /v1/setup-runs/abcdef":
		api.WriteJSON(w, 200, run(f.state))
	case "GET /v1/hosts/vps/setup":
		api.WriteJSON(w, 200, map[string]any{"look": nil, "runs": []serversetup.Run{run(f.state)}})
	case "GET /v1/setup-runs/abcdef/log":
		text := ""
		if r.URL.Query().Get("after") == "0" {
			text = "the last words\n"
		}
		api.WriteJSON(w, 200, map[string]any{"text": text, "next": 15, "done": true})
	default:
		api.WriteJSON(w, 404, api.Error{Error: fmt.Sprint("no ", r.Method, " ", r.URL.Path)})
	}
}

func TestSetupServerCommand(t *testing.T) {
	keysEnv(t)
	dir := shortTempDir(t)
	t.Setenv("FERRYBOX_WORKSPACE", dir)
	was := setupPoll
	setupPoll = time.Millisecond
	t.Cleanup(func() { setupPoll = was })
	f := &fakeSetups{}
	l, err := net.Listen("unix", filepath.Join(dir, "ferrybox.sock"))
	if err != nil {
		t.Fatal(err)
	}
	hs := &http.Server{Handler: f}
	go hs.Serve(l)
	t.Cleanup(func() { hs.Close() })
	run := func(code int, args ...string) string {
		t.Helper()
		got, out, errOut := runCLI(append([]string{"setup-server"}, args...)...)
		if got != code {
			t.Fatalf("%v: exit %d, want %d\n%s\n%s", args, got, code, out, errOut)
		}
		return out + errOut
	}
	want := func(out string, words ...string) {
		t.Helper()
		for _, w := range words {
			if !strings.Contains(out, w) {
				t.Errorf("no %q in:\n%s", w, out)
			}
		}
	}
	reset := func(state, after string, hash ...string) {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.state, f.after, f.hash, f.tokens, f.starts = state, after, hash, nil, 0
	}

	reset("done", "changed", "h1")
	want(run(exitOK, "-look", "vps"), "Ubuntu 24.04 LTS", "22 (sshd), 443/udp (caddy)", "This server looks new: it has no firewall.")
	want(run(exitOK, "-dry-run", "vps"), "Step sshd", "undoes it within 90 seconds", "with a backup", "Nothing was changed.")
	if len(f.tokens) != 0 || f.starts != 0 {
		t.Error("a dry run starts")
	}
	setStdin("n\n")
	want(run(exitError, "vps"), "Set up vps like this?", "Nothing was changed.")
	if f.starts != 0 {
		t.Error("started without a yes")
	}
	setStdin("y\n")
	out := run(exitOK, "-user", "ana", "-key", "work", "-addons", "docker,tailscale", "-without", "auto-updates", "-swap", "1G", "-input", "hostname.hostname=web-1", "vps")
	want(out, "Step tailscale waits for you to log in", "https://login.tailscale.com/a/1", "vps: done")
	var ids []string
	for _, s := range f.req.Steps {
		ids = append(ids, s.ID)
	}
	if got := strings.Join(ids, " "); got != "user firewall sshd swap hostname docker tailscale" || f.req.Key != "work" || f.req.Steps[0].Inputs["name"] != "ana" || f.req.Steps[3].Inputs["size"] != "1G" {
		t.Errorf("request: %s %+v", got, f.req)
	}
	if code, _, errOut := runCLI("setup-server", "-addons", "nope", "vps"); code != exitUsage || !strings.Contains(errOut, `no step "nope"`) {
		t.Errorf("%d %s", code, errOut)
	}

	// An admin page: how to get there, tunnel or not.
	reset("done", "changed", "h1")
	out = run(exitOK, "-yes", "-addons", "docker,coolify", "vps")
	want(out, "Open Step coolify's admin page now", "becomes its admin", "forwards add vps -L 8000:localhost:8000\n", "-L 6001:localhost:6001\n", "-L 6002:localhost:6002\n",
		"  http://localhost:8000\n", "docker restart coolify")
	reset("done", "changed", "h1")
	out = run(exitOK, "-yes", "-addons", "dokploy", "-input", "dokploy.public=true", "vps")
	want(out, "Open Step dokploy's admin page now", "open to the whole internet: http://<address of vps>:3000")
	if ids := fmt.Sprint(f.req.Steps); !strings.Contains(ids, "{docker ") || strings.Index(ids, "{docker ") > strings.Index(ids, "{dokploy ") {
		t.Errorf("Dokploy without Docker: %s", ids)
	}
	if strings.Contains(out, "forwards add") || strings.Contains(out, "docker restart") {
		t.Errorf("an open page needs no tunnel:\n%s", out)
	}

	// The plan changes between the screen and the yes: asked again.
	reset("done", "changed", "h1", "h1", "h2")
	setStdin("y\nn\n")
	want(run(exitError, "vps"), "The plan changed meanwhile.")
	if f.starts != 0 || !slices.Equal(f.tokens, []string{"token-h1"}) {
		t.Errorf("started %d times, with %q", f.starts, f.tokens)
	}
	reset("done", "changed", "h1", "h2")
	want(run(exitError, "-yes", "vps"), "-yes was for the plan before")
	if f.starts != 0 {
		t.Error("-yes covers another plan")
	}

	// The user's own ssh config, and a step that was put back.
	reset("done", "shown", "h1")
	want(run(exitOK, "-yes", "vps"), "ssh vps as root no longer works until you change its entry", "  User deploy")
	reset("failed", "shown", "h1")
	out = run(exitError, "-yes", "vps")
	want(out, "Step sshd: put back", "the server put everything back", "the last words", "setup-server -resume vps")
	if strings.Contains(out, "no longer works") {
		t.Errorf("root still gets in:\n%s", out)
	}
	want(run(exitOK, "-status", "vps"), "vps: failed")
}
