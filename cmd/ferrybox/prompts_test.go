package main

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

type recNotifier struct {
	mu   sync.Mutex
	sent []string
}

func (n *recNotifier) Post(ctx context.Context, e notify.Event) error {
	return n.Alert(ctx, e.Title, e.Body)
}

func (n *recNotifier) Alert(_ context.Context, title, body string) error {
	n.mu.Lock()
	defer n.mu.Unlock()
	n.sent = append(n.sent, title+": "+body)
	return nil
}

func (n *recNotifier) all() []string {
	n.mu.Lock()
	defer n.mu.Unlock()
	return slices.Clone(n.sent)
}

type promptHost struct{ ws daemon.Workspace }

func (h promptHost) Workspace() daemon.Workspace { return h.ws }
func (h promptHost) DB() *db.DB                  { return nil }
func (h promptHost) Logger() *slog.Logger        { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

type okBackend struct{}

func (okBackend) Status(context.Context) (api.Status, error) { return api.Status{}, nil }

// promptsEnv runs an Askpass service on a workspace socket, as ferrybox
// serve does, with the test's in-memory secret store and no notifications.
func promptsEnv(t *testing.T) (a *sshm.Askpass, secrets store.Store, ws string) {
	t.Helper()
	_, secrets = keysEnv(t)
	ws, err := os.MkdirTemp("", "fbws") // short: a unix socket path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(ws) })
	t.Setenv("FERRYBOX_WORKSPACE", ws)
	a = &sshm.Askpass{
		OpenStore: func(string) (store.Store, error) { return secrets, nil }, Notify: &recNotifier{},
		HoldFor: time.Hour, Executable: "/opt/fb/ferrybox",
		Settings: func(_ context.Context, host string) (map[string]string, error) {
			return map[string]string{"user": "me", "hostname": host}, nil
		},
	}
	w := daemon.Workspace{Dir: ws}
	stop, err := a.Start(context.Background(), promptHost{w})
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("unix", w.SocketPath())
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: api.NewHandler(okBackend{}, a.Routes()...), ConnContext: api.ConnContext}
	go srv.Serve(l)
	t.Cleanup(func() { srv.Close(); stop(context.Background()) })
	return a, secrets, ws
}

// askInBackground asks as the helper of a registered ssh for host would
// (the test process stands in for the ssh: Started reads a real process),
// and returns the result on a channel: exit code, stdout.
func askInBackground(a *sshm.Askpass, host, prompt string) chan [2]string {
	pid := os.Getpid()
	run := a.Prepare(host, "forward 1")
	run.Started(pid)
	done := make(chan [2]string, 1)
	go func() {
		defer run.Done(true)
		res, err := a.Ask(pid, true, sshm.AskRequest{Prompt: prompt})
		for err == nil && res.State == sshm.StatePending {
			id, token := res.ID, res.Token
			res, err = a.Wait(context.Background(), id, token, time.Minute)
		}
		if err != nil || res.State != sshm.StateAnswered {
			done <- [2]string{"1", ""}
			return
		}
		done <- [2]string{"0", res.Answer + "\n"}
	}()
	return done
}

func onlyPrompt(t *testing.T, a *sshm.Askpass) sshm.PromptView {
	t.Helper()
	for end := time.Now().Add(5 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if ps := a.Prompts(); len(ps) == 1 {
			return ps[0]
		}
	}
	t.Fatal("no prompt")
	return sshm.PromptView{}
}

func TestPromptsCLI(t *testing.T) {
	a, secrets, _ := promptsEnv(t)
	if out := mustRun(t, "prompts"); !strings.Contains(out, "Nothing is waiting") {
		t.Errorf("empty ls: %q", out)
	}

	// A password: listed, answered from stdin (never argv), printed for ssh.
	done := askInBackground(a, "web", "me@web's password: ")
	p := onlyPrompt(t, a)
	out := mustRun(t, "prompts", "ls")
	if !strings.Contains(out, p.ID) || !strings.Contains(out, "web") || !strings.Contains(out, "password") {
		t.Errorf("ls:\n%s", out)
	}
	if code, _, errOut := runCLI("prompts", "answer", p.ID, "hunter2"); code != exitError || !strings.Contains(errOut, "never given on the command line") {
		t.Errorf("password in argv: %d %q", code, errOut)
	}
	setStdin("hunter2\n")
	if out := mustRun(t, "prompts", "answer", p.ID); !strings.Contains(out, "Answered "+p.ID) {
		t.Errorf("answer: %q", out)
	}
	if r := <-done; r[0] != "0" || r[1] != "hunter2\n" {
		t.Errorf("helper: %q", r)
	}
	if _, err := secrets.Get("sshpass:" + "776562"); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("saved without -save: %v", err)
	}

	// -save keeps it for the next ssh.
	done = askInBackground(a, "web", "me@web's password: ")
	p = onlyPrompt(t, a)
	setStdin("pw two\n")
	mustRun(t, "prompts", "answer", p.ID, "-save")
	<-done
	if out := mustRun(t, "hosts", "password", "ls"); out != "web\n" {
		t.Errorf("password ls: %q", out)
	}

	// A host key question takes yes/no/fingerprint as an argument.
	done = askInBackground(a, "db", "Are you sure you want to continue connecting (yes/no/[fingerprint])? ")
	p = onlyPrompt(t, a)
	if code, _, errOut := runCLI("prompts", "answer", p.ID); code != exitError || !strings.Contains(errOut, "yes or no") {
		t.Errorf("host key without answer: %d %q", code, errOut)
	}
	if code, _, _ := runCLI("prompts", "answer", p.ID, "maybe"); code != exitError {
		t.Errorf("host key maybe: %d", code)
	}
	mustRun(t, "prompts", "answer", p.ID, "yes")
	if r := <-done; r[0] != "0" || r[1] != "yes\n" {
		t.Errorf("host key helper: %q", r)
	}

	// Dismiss: the ssh fails.
	done = askInBackground(a, "db", "Password: ")
	p = onlyPrompt(t, a)
	mustRun(t, "prompts", "dismiss", p.ID)
	if r := <-done; r[0] != "1" || r[1] != "" {
		t.Errorf("dismissed helper: %q", r)
	}
	if code, _, errOut := runCLI("prompts", "dismiss", p.ID); code != exitError || !strings.Contains(errOut, "no such prompt") {
		t.Errorf("dismiss twice: %d %q", code, errOut)
	}
	if code, _, _ := runCLI("prompts", "answer", "nope"); code != exitError {
		t.Errorf("answer unknown: %d", code)
	}
	if code, _, _ := runCLI("prompts", "bogus"); code != exitUsage {
		t.Errorf("bogus: %d", code)
	}
}

func TestPromptsNoDaemon(t *testing.T) {
	keysEnv(t)
	if code, _, errOut := runCLI("prompts", "ls"); code != exitError || errOut == "" {
		t.Errorf("no daemon: %d %q", code, errOut)
	}
}

func TestHostsPassword(t *testing.T) {
	_, secrets := keysEnv(t)
	setStdin("correct horse\n")
	if out := mustRun(t, "hosts", "password", "set", "web"); !strings.Contains(out, "Saved the password for web") {
		t.Errorf("set: %q", out)
	}
	if hosts, _ := sshm.PasswordHosts(secrets); !slices.Equal(hosts, []string{"web"}) {
		t.Errorf("stored: %v", hosts)
	}
	setStdin("battery staple\n")
	mustRun(t, "hosts", "password", "set", "web") // replaces
	if out := mustRun(t, "hosts", "password", "ls"); out != "web\n" {
		t.Errorf("ls: %q", out)
	}
	mustRun(t, "hosts", "password", "rm", "web")
	if code, _, errOut := runCLI("hosts", "password", "rm", "web"); code != exitError || !strings.Contains(errOut, "no saved password") {
		t.Errorf("rm twice: %d %q", code, errOut)
	}
	setStdin("")
	if code, _, _ := runCLI("hosts", "password", "set", "web"); code != exitError {
		t.Errorf("empty password: %d", code)
	}
	for _, bad := range [][]string{{"hosts", "password"}, {"hosts", "password", "ls", "web"}, {"hosts", "password", "set"}} {
		if code, _, _ := runCLI(bad...); code != exitUsage {
			t.Errorf("%v: %d", bad, code)
		}
	}
}

func TestAskpassCall(t *testing.T) {
	t.Setenv(sshm.AskpassEnv, "")
	if askpassCall([]string{"Password: "}) {
		t.Error("askpass without the environment")
	}
	t.Setenv(sshm.AskpassEnv, "1")
	if !askpassCall([]string{"me@web's password: "}) {
		t.Error("ssh's call not taken")
	}
	for _, args := range [][]string{{"hosts"}, {"version"}, {"prompts"}, nil, {"a", "b"}} {
		if askpassCall(args) {
			t.Errorf("%q taken for askpass", args)
		}
	}
}

func TestKnownHostsCLI(t *testing.T) {
	home, _ := keysEnv(t)
	sshDir := filepath.Join(home, ".ssh")
	os.MkdirAll(sshDir, 0o700)
	kh := filepath.Join(sshDir, "known_hosts")
	ga, _ := keys.Generate(nil, keys.Ed25519, 0, "", nil)
	gb, _ := keys.Generate(nil, keys.Ed25519, 0, "", nil)
	keyA, keyB := keys.AuthorizedLine(ga.Pub, ""), keys.AuthorizedLine(gb.Pub, "")
	content := "web " + keyA + "\n10.0.0.9 " + keyB + "\n[web]:2222 " + keyB + "\n"
	os.WriteFile(kh, []byte(content), 0o600)

	cfg := map[string]map[string]string{
		"web":   {"hostname": "web", "port": "22", "userknownhostsfile": "~/.ssh/known_hosts ~/.ssh/known_hosts2", "globalknownhostsfile": "/nonexistent/ssh_known_hosts"},
		"alias": {"hostname": "10.0.0.9", "port": "22", "userknownhostsfile": "~/.ssh/known_hosts"},
		"jump":  {"hostname": "inner", "port": "22", "proxyjump": "bastion", "userknownhostsfile": "~/.ssh/known_hosts"},
	}
	oldSettings, oldCheck := sshSettings, checkHostKey
	sshSettings = func(_ context.Context, host string) (map[string]string, error) {
		if c, ok := cfg[host]; ok {
			return c, nil
		}
		return nil, errors.New("unknown host")
	}
	var checked []string
	checkHostKey = func(_ context.Context, address, name string, port int, files []string) (sshm.HostKeyCheck, error) {
		checked = append(checked, address)
		return sshm.HostKeyCheck{Address: name, Status: "changed", Now: "SHA256:now", NowType: "ssh-ed25519", Known: []string{"SHA256:old"}}, nil
	}
	t.Cleanup(func() { sshSettings, checkHostKey = oldSettings, oldCheck })

	out := mustRun(t, "knownhosts", "ls", "-host", "web")
	if !strings.Contains(out, kh+":1") || strings.Contains(out, kh+":2") || strings.Contains(out, kh+":3") {
		t.Errorf("ls -host web:\n%s", out)
	}
	if out := mustRun(t, "knownhosts"); strings.Count(out, kh+":") != 3 {
		t.Errorf("ls:\n%s", out)
	}

	setStdin("n\n")
	if code, _, _ := runCLI("knownhosts", "rm", "web"); code != exitError || readFile(t, kh) != content {
		t.Errorf("declined rm: %d", code)
	}
	setStdin("y\n")
	out = mustRun(t, "knownhosts", "rm", "alias") // HostName 10.0.0.9
	if !strings.Contains(out, "Removed 1 entries for 10.0.0.9:22") || strings.Contains(readFile(t, kh), "10.0.0.9") {
		t.Errorf("rm alias: %q\n%s", out, readFile(t, kh))
	}
	if backups, _ := os.ReadDir(filepath.Join(sshDir, ns.Name(), "backups")); len(backups) != 1 {
		t.Errorf("backups: %v", backups)
	}
	mustRun(t, "knownhosts", "rm", "-y", "web")
	if got := readFile(t, kh); got != "[web]:2222 "+keyB+"\n" {
		t.Errorf("after rm web: %q", got)
	}
	if out := mustRun(t, "knownhosts", "rm", "-y", "web"); !strings.Contains(out, "No entries") {
		t.Errorf("rm again: %q", out)
	}

	code, _, errOut := runCLI("knownhosts", "check", "web")
	if code != exitError || !strings.Contains(errOut, "HAS CHANGED") || !strings.Contains(errOut, "SHA256:now") || !strings.Contains(errOut, "SHA256:old") || !strings.Contains(errOut, "never accepts") {
		t.Errorf("check changed: %d %q", code, errOut)
	}
	if !slices.Equal(checked, []string{"web:22"}) {
		t.Errorf("dialed %v", checked)
	}
	if code, _, errOut := runCLI("knownhosts", "check", "jump"); code != exitError || !strings.Contains(errOut, "ProxyJump") {
		t.Errorf("check proxied: %d %q", code, errOut)
	}
}

func TestDropCLI(t *testing.T) {
	keysEnv(t)
	dir := t.TempDir()
	file := filepath.Join(dir, "notes.txt")
	os.WriteFile(file, []byte("hi"), 0o600)
	var ran [][]string
	fail := ""
	n := &recNotifier{}
	oldRun, oldNotify := dropRun, dropNotifier
	dropRun = func(name string, args []string, stdout, stderr io.Writer) error {
		ran = append(ran, append([]string{name}, args...))
		if name == fail {
			return errors.New("exit status 1")
		}
		return nil
	}
	dropNotifier = n
	t.Cleanup(func() { dropRun, dropNotifier = oldRun, oldNotify })

	out := mustRun(t, "drop", "web", file)
	if !strings.Contains(out, "Dropped 1 file on web:~/uploads") {
		t.Errorf("drop: %q", out)
	}
	if len(ran) != 2 || ran[0][0] != "ssh" || !slices.Equal(ran[1], []string{"scp", "--", file, "web:uploads/"}) {
		t.Errorf("ran %q", ran)
	}
	if s := n.all(); len(s) != 1 || !strings.Contains(s[0], "dropped on web") {
		t.Errorf("notifications %q", s)
	}

	// -to -save makes it the host's folder.
	ran = nil
	mustRun(t, "drop", "-to", "/srv/in", "-save", "web", file)
	mustRun(t, "drop", "-notify=false", "web", file)
	if ran[3][len(ran[3])-1] != "web:/srv/in/" || len(n.all()) != 2 {
		t.Errorf("saved folder: %q %q", ran, n.all())
	}

	// scp fails: exit 1 and a failure notification.
	fail = "scp"
	if code, _, errOut := runCLI("drop", "web", file); code != exitError || !strings.Contains(errOut, "copying to web:/srv/in") {
		t.Errorf("scp failure: %d %q", code, errOut)
	}
	if s := n.all(); !strings.Contains(s[len(s)-1], "drop failed") {
		t.Errorf("failure notification %q", s)
	}
	for _, bad := range [][]string{{"drop", "web"}, {"drop", "-save", "web", file}, {"drop", "-to", "a b", "web", file}, {"drop", "web", filepath.Join(dir, "missing")}} {
		if code, _, _ := runCLI(bad...); code == exitOK {
			t.Errorf("%q accepted", bad)
		}
	}
}
