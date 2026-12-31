package apps

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

// lockedRegistry is a registry with a password: example/open is public,
// example/private needs the login. basic: it asks for the password itself,
// as a registry with htpasswd does; else through a token address.
type lockedRegistry struct {
	*httptest.Server
	basic bool
	blobs *httptest.Server // where a private image's config is, on another address

	mu    sync.Mutex
	sent  []string // "<path> <login>" of each request that carried the login
	loose []string // what the blobs' address was sent as Authorization
}

const regUser, regPass = "ana", "made-up-token"

func newLockedRegistry(t *testing.T, basic bool) *lockedRegistry {
	t.Helper()
	l := &lockedRegistry{basic: basic}
	config := `{"os":"linux","architecture":"amd64","config":{}}`
	manifest := fmt.Sprintf(`{"mediaType":%q,"config":{"digest":%q},"layers":[{"size":10}]}`, mediaManifest, textSum(config))
	l.blobs = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		l.mu.Lock()
		if a := r.Header.Get("Authorization"); a != "" {
			l.loose = append(l.loose, a)
		}
		l.mu.Unlock()
		fmt.Fprint(w, config)
	}))
	t.Cleanup(l.blobs.Close)
	l.Server = httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, pass, has := r.BasicAuth()
		good := has && user == regUser && pass == regPass
		if has {
			l.mu.Lock()
			l.sent = append(l.sent, r.URL.Path)
			l.mu.Unlock()
		}
		open := strings.Contains(r.URL.Path+r.URL.RawQuery, "open")
		if r.URL.Path == "/token" {
			switch {
			case has && !good:
				http.Error(w, "denied", http.StatusForbidden)
			case good:
				fmt.Fprint(w, `{"token":"full"}`)
			default:
				fmt.Fprint(w, `{"token":"anonymous"}`) // as Docker Hub: it says no later
			}
			return
		}
		may := good && basic || r.Header.Get("Authorization") == "Bearer full" || open && (basic || r.Header.Get("Authorization") == "Bearer anonymous")
		if !may {
			if basic {
				w.Header().Set("WWW-Authenticate", `Basic realm="registry"`)
			} else {
				w.Header().Set("WWW-Authenticate", `Bearer realm="`+l.URL+`/token",service="fake"`)
			}
			http.Error(w, "auth", http.StatusUnauthorized)
			return
		}
		switch {
		case r.URL.Path == "/v2/":
		case strings.Contains(r.URL.Path, "/blobs/"):
			http.Redirect(w, r, l.blobs.URL+"/config", http.StatusTemporaryRedirect)
		default:
			fmt.Fprint(w, manifest)
		}
	}))
	t.Cleanup(l.Server.Close)
	return l
}

func (l *lockedRegistry) registry(login *Login) *Registry {
	return &Registry{HTTP: l.Client(), Base: map[string]string{"registry.example.com": l.URL},
		Logins: func(_ context.Context, name string) (Login, bool, error) {
			if login == nil || name != "registry.example.com" {
				return Login{}, false, nil
			}
			return *login, true, nil
		}}
}

func eachKind(t *testing.T, f func(t *testing.T, l *lockedRegistry)) {
	for name, basic := range map[string]bool{"token": false, "basic": true} {
		t.Run(name, func(t *testing.T) { f(t, newLockedRegistry(t, basic)) })
	}
}

func TestPrivateImage(t *testing.T) {
	const private = "registry.example.com/example/private:1"
	ctx := context.Background()
	eachKind(t, func(t *testing.T, l *lockedRegistry) {
		var nl *NeedsLoginError
		_, err := l.registry(nil).Inspect(ctx, private)
		if !errors.As(err, &nl) || !errors.Is(err, ErrNeedsLogin) || nl.Refused || nl.Registry != "registry.example.com" {
			t.Fatalf("without a login: %v", err)
		}
		_, err = l.registry(&Login{regUser, "wrong-token"}).Inspect(ctx, private)
		if !errors.As(err, &nl) || !nl.Refused || strings.Contains(err.Error(), "wrong-token") {
			t.Fatalf("with a wrong login: %v", err)
		}
		r := l.registry(&Login{regUser, regPass})
		info, err := r.Inspect(ctx, private)
		if err != nil || !info.Login || len(info.Platforms) != 1 {
			t.Fatalf("with the login: %+v %v", info, err)
		}
		// The config came from another address: the login (or its token) did
		// not go there.
		if len(l.loose) != 0 {
			t.Errorf("another address was sent %q", l.loose)
		}
		// A login that goes takes what it opened with it.
		r.Logins = nil
		r.Forget()
		if _, err := r.Inspect(ctx, private); !errors.Is(err, ErrNeedsLogin) {
			t.Errorf("after the login went: %v", err)
		}
	})
}

// A public image is read without the login, and its deployment takes none.
func TestPublicImageSendsNoLogin(t *testing.T) {
	ctx := context.Background()
	eachKind(t, func(t *testing.T, l *lockedRegistry) {
		r := l.registry(&Login{regUser, regPass})
		info, err := r.Inspect(ctx, "registry.example.com/example/open:1")
		if err != nil || info.Login {
			t.Fatalf("%+v %v", info, err)
		}
		if len(l.sent) != 0 {
			t.Errorf("the login went to %v", l.sent)
		}
		if b, err := r.dockerLogins(ctx, []ImagePin{{Ref: "registry.example.com/example/open:1"}}); err != nil || b != nil {
			t.Errorf("docker's logins for a public image: %d bytes, %v", len(b), err)
		}
	})
}

func TestDockerLogins(t *testing.T) {
	l := newLockedRegistry(t, true)
	r := l.registry(&Login{regUser, regPass})
	b, err := r.dockerLogins(context.Background(), []ImagePin{{Ref: "registry.example.com/example/open:1"}, {Ref: "registry.example.com/example/private:1"}})
	want := `{"auths":{"registry.example.com":{"auth":"` + base64.StdEncoding.EncodeToString([]byte(regUser+":"+regPass)) + `"}}}`
	if err != nil || string(b) != want {
		t.Fatalf("%v: got %d bytes, want %d", err, len(b), len(want))
	}
	if b, err := (&Registry{}).dockerLogins(context.Background(), []ImagePin{{Ref: "x"}}); b != nil || err != nil {
		t.Fatalf("without logins: %v", err)
	}
}

func TestCheckLogin(t *testing.T) {
	eachKind(t, func(t *testing.T, l *lockedRegistry) {
		r := l.registry(nil)
		if err := r.CheckLogin(context.Background(), "registry.example.com", Login{regUser, regPass}); err != nil {
			t.Errorf("a good login: %v", err)
		}
		if err := r.CheckLogin(context.Background(), "registry.example.com", Login{regUser, "wrong"}); !errors.Is(err, ErrNeedsLogin) {
			t.Errorf("a wrong login: %v", err)
		}
	})
}

// A token address that is not https gets no login.
func TestLoginNeverOverHTTP(t *testing.T) {
	var got []string
	plain := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get("Authorization"))
		fmt.Fprint(w, `{"token":"x"}`)
	}))
	defer plain.Close()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="`+plain.URL+`/token"`)
		http.Error(w, "auth", http.StatusUnauthorized)
	}))
	defer srv.Close()
	r := &Registry{HTTP: srv.Client(), Base: map[string]string{"registry.example.com": srv.URL},
		Logins: func(context.Context, string) (Login, bool, error) { return Login{regUser, regPass}, true, nil }}
	if _, err := r.Inspect(context.Background(), "registry.example.com/example/private:1"); !errors.Is(err, ErrNeedsLogin) {
		t.Errorf("Inspect: %v", err)
	}
	if err := r.CheckLogin(context.Background(), "registry.example.com", Login{regUser, regPass}); !errors.Is(err, ErrNeedsLogin) {
		t.Errorf("CheckLogin: %v", err)
	}
	if len(got) != 0 {
		t.Errorf("an http address was asked: %q", got)
	}
}

func TestNormalRegistry(t *testing.T) {
	for in, want := range map[string]string{"ghcr.io": "ghcr.io", " https://GHCR.io/ ": "ghcr.io", "https://index.docker.io/v1/": "docker.io",
		"localhost:5000": "localhost:5000", "registry.example.com:8443": "registry.example.com:8443"} {
		if got, err := NormalRegistry(in); err != nil || got != want {
			t.Errorf("%q: %q %v", in, got, err)
		}
	}
	for _, bad := range []string{"", "ghcr", "-x.io", "ghcr.io/example", "http://ghcr.io", "a b.io", "x.io:99999999", "a..b", "ana@ghcr.io", "x.io\nY: z"} {
		if got, err := NormalRegistry(bad); err == nil {
			t.Errorf("%q went through as %q", bad, got)
		}
	}
}

func TestLoginNeverPrints(t *testing.T) {
	l := Login{regUser, regPass}
	b, _ := json.Marshal(l)
	for _, s := range []string{fmt.Sprintf("%v %+v %#v %s", l, l, l, l), fmt.Sprintf("%+v", struct{ L Login }{l}), string(b)} {
		if strings.Contains(s, regPass) {
			t.Errorf("the password shows: %s", s)
		}
	}
}

const sentLogin = `{"auths":{"registry.example.com":{"auth":"bWFkZS11cC1sb2dpbg=="}}}`

// loginLaunch runs the launch of a deployment with a login against folders of
// its own. unit is what systemd-run does, in sh, with the login's folder in
// $L: it is systemd that makes it, never the launch.
func loginLaunch(t *testing.T, unit string) (root, out string) {
	t.Helper()
	root = t.TempDir()
	bin, run := filepath.Join(root, "stub"), filepath.Join(root, "run")
	for _, d := range []string{bin, run, filepath.Join(root, "ferry")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	_ = os.WriteFile(filepath.Join(root, "ferry", "owner"), []byte(`{"id":"owner-0123456789","name":"x"}`), 0o644)
	for n, b := range map[string]string{"id": "echo 0", "systemctl": "echo inactive", "systemd-run": unit, "flock": "exit 0", "docker": "exit 0", "sync": "exit 0",
		"head": `[ "$*" = "-c 0" ] || exec /usr/bin/head "$@"`} { // a Mac's head takes no 0
		_ = os.WriteFile(filepath.Join(bin, n), []byte("#!/bin/sh\n"+b+"\n"), 0o755)
	}
	l := testLaunch()
	l.Login = []byte(sentLogin)
	s, in, err := l.Script()
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(s, "bWFkZS11cC1sb2dpbg") {
		t.Fatal("the login is in the script")
	}
	if !strings.Contains(s, " --property=RuntimeDirectory=ferrybox-login-42-k3v9q2 --property=RuntimeDirectoryMode=0700 ") {
		t.Fatal("the unit does not own the login's folder: a killed helper would leave it")
	}
	s = strings.NewReplacer(ServerRoot, filepath.Join(root, "ferry"), "/run/systemd/system", bin, "/run/ferrybox-login-", run+"/ferrybox-login-").Replace(s)
	c := exec.Command("/bin/sh", "-c", s)
	c.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"), "L="+run+"/ferrybox-login-42-k3v9q2", "ROOT="+root)
	c.Stdin = strings.NewReader(string(in))
	b, _ := c.CombinedOutput()
	return root, string(b)
}

// filesWith lists the files under root that hold text.
func filesWith(t *testing.T, root, text string) (found []string) {
	t.Helper()
	_ = filepath.WalkDir(root, func(p string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			if b, _ := os.ReadFile(p); strings.Contains(string(b), text) {
				rel, _ := filepath.Rel(root, p)
				found = append(found, rel)
			}
		}
		return nil
	})
	return found
}

func TestLaunchLogin(t *testing.T) {
	const file = "run/ferrybox-login-42-k3v9q2/config.json"
	// The login is only in the unit's folder, once the unit runs.
	root, out := loginLaunch(t, `printf '%s\n' "$*" > "$ROOT/argv"; grep -rl bWFkZS11cC1"sb2dpbg" "$ROOT" > "$ROOT/before"; mkdir -m 700 "$L"`)
	if !strings.Contains(out, "ferrybox:started") {
		t.Fatal(out)
	}
	if b, err := os.ReadFile(filepath.Join(root, "before")); err != nil || len(b) != 0 {
		t.Errorf("before the unit runs the login is in %s (%v)", b, err)
	}
	if got := filesWith(t, root, "bWFkZS11cC1sb2dpbg"); !slices.Equal(got, []string{file}) {
		t.Errorf("the login is in %v", got)
	}
	if b, _ := os.ReadFile(filepath.Join(root, file)); string(b) != sentLogin+"\n" {
		t.Errorf("the file is %q", b)
	}
	if i, err := os.Stat(filepath.Join(root, file)); err != nil || i.Mode().Perm() != 0o600 {
		t.Errorf("the file's mode: %v %v", i, err)
	}
	// The files after it arrived whole, and the helper is told to wait.
	if b, _ := os.ReadFile(filepath.Join(root, "ferry/apps/shop/production/versions/7/.env")); string(b) != "A='x'\n" {
		t.Errorf(".env: %q", b)
	}
	if b, _ := os.ReadFile(filepath.Join(root, "ferry/apps/shop/production/deployments/42/plan.env")); !strings.Contains(string(b), "\nLOGIN='1'\n") && !strings.Contains(string(b), "\nLOGIN=1\n") {
		t.Errorf("plan.env does not say that a login comes: %s", b)
	}

	// However the launch is cut off (the ssh connection drops, a kill), the
	// login is nowhere but in the unit's folder, which systemd removes; and
	// without a unit it is nowhere.
	for name, unit := range map[string]string{
		"the unit does not start":          "exit 1",
		"killed before the unit starts":    "kill -9 $PPID",
		"hung up before the unit starts":   "kill -1 $PPID",
		"killed as the unit starts":        `mkdir -m 700 "$L"; kill -9 $PPID`,
		"the unit ended before the login":  "exit 0",
		"the unit's folder can't be made?": `: > "$L"`,
	} {
		root, out := loginLaunch(t, unit)
		if strings.Contains(unit, "PPID") && strings.Contains(out, "ferrybox:") {
			t.Errorf("%s: the launch was not cut off: %s", name, out)
		}
		if got := filesWith(t, root, "bWFkZS11cC1sb2dpbg"); len(got) != 0 {
			t.Errorf("%s: the login is in %v", name, got)
		}
	}

	// No login: the script has nothing of it.
	s, in, err := testLaunch().Script()
	if err != nil || strings.Contains(s, "ferrybox-login") || strings.Contains(s, "LOGIN") || strings.Contains(s, "login") || strings.HasPrefix(string(in), "{\"auths") {
		t.Errorf("without a login: %v", err)
	}
	for _, bad := range []string{"{}\nrm", "a\x00"} {
		l := testLaunch()
		l.Login = []byte(bad)
		if _, _, err := l.Script(); err == nil {
			t.Errorf("%q went through", bad)
		}
	}
}

// helperPulls is the helper's text from "step fetching" to the login's end.
func helperPulls(t *testing.T) string {
	t.Helper()
	_, rest, ok := strings.Cut(HelperScript, "\nstep fetching\n")
	pulls, _, ok2 := strings.Cut(rest, "\ndocker network inspect")
	if !ok || !ok2 {
		t.Fatal("the helper has no such part")
	}
	return pulls + "\n"
}

// The helper gives the login to the pulls only, removes it after them and
// when one fails, and does not pull without a login it was told of.
func TestHelperLogin(t *testing.T) {
	_, trap, _ := strings.Cut(HelperScript, "\nlogin=/run/")
	trap, _, _ = strings.Cut(trap, "\nsay()")
	for _, c := range []struct{ name, login, pull, calls, want string }{
		{"pulled", "1", "return 0", "with", "after: unset\nend\n"},
		{"failed", "1", "return 1", "with", "stopped pull could not fetch a@sha256:1: it failed\n"},
		{"never came", "1", "return 0", "", "stopped pull the image login did not reach this host: deploy again\n"},
		{"none needed", "", "return 0", "without", "after: unset\nend\n"},
	} {
		run := t.TempDir()
		dir := filepath.Join(run, "ferrybox-login-42-k3v9q2")
		_ = os.Mkdir(dir, 0o700)
		if c.calls == "with" {
			_ = os.WriteFile(filepath.Join(dir, "config.json"), []byte(sentLogin), 0o600)
		}
		script := "id=42 run=k3v9q2 IMAGES='a@sha256:1' LOGIN='" + c.login + "' d=" + run + "\nlogin=" + run + "/" + trap + `
say() { :; }
sleep() { :; }
asked_to_stop() { false; }
finish() { echo "$*"; exit 0; }
watch() { shift; echo "$* with ${DOCKER_CONFIG-none}" >>"$d/calls"; [ -z "${DOCKER_CONFIG-}" ] || cat "$DOCKER_CONFIG/config.json" >>"$d/calls"; why="it failed"; ` + c.pull + `; }
` + helperPulls(t) + `echo "after: ${DOCKER_CONFIG-unset}"
echo end
`
		out, err := exec.Command("/bin/sh", "-c", script).CombinedOutput()
		if err != nil || string(out) != c.want {
			t.Fatalf("%s: %v %q", c.name, err, out)
		}
		calls := map[string]string{"with": "docker pull -q a@sha256:1 with " + dir + "\n" + sentLogin, "without": "docker pull -q a@sha256:1 with none\n"}[c.calls]
		if b, _ := os.ReadFile(filepath.Join(run, "calls")); string(b) != calls {
			t.Errorf("%s: the pulls were %q", c.name, b)
		}
		if _, err := os.Stat(dir); !os.IsNotExist(err) {
			t.Errorf("%s: the login stays on the host", c.name)
		}
	}
}

// A deployment of a private image takes the login along, and neither its
// record nor what the engine says has it.
func TestEngineLogin(t *testing.T) {
	l := newLockedRegistry(t, false)
	e, st, _, ctx := reviewEngine(t)
	withShop(st)
	st.versions = append(st.versions, Version{ID: 2, Number: 2, Sum: digestA,
		Images: []ImagePin{{Service: "web", Ref: "registry.example.com/example/private:1", Digest: digestA, Platform: AMD64}}})
	e.Registry = l.registry(&Login{regUser, regPass})
	launch, err := e.launchOf(ctx, dep(5, 1, 2, StateWaiting, ""), false)
	if err != nil || len(launch.Login) == 0 {
		t.Fatalf("no login in the launch: %v", err)
	}
	if strings.Contains(string(launch.Plan)+launch.PlanEnv(), string(launch.Login)) {
		t.Error("the plan's files have the login")
	}
	if back, err := e.launchOf(ctx, dep(5, 1, 2, StateWaiting, ""), true); err != nil || back.Login != nil {
		t.Errorf("going back pulls nothing, yet takes a login: %v", err)
	}
}
