package apps

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Final check A of round 2. TestFinalOK*: earlier points that must hold.
// TestFinalBad*: FAIL while the fault they name is there.

// sim is a host in a temp dir: the WHOLE helper runs in dash, with docker,
// flock and the others replaced by stubs that keep their state in files.
type sim struct {
	t       *testing.T
	root    string // for /opt/ferrybox
	bin, dk string
	args    []string
	in      []byte // stdin of the next script (Run)
}

const simDocker = `#!/bin/sh
D=@DK@
echo "$*" >> $D/calls
last() { for a; do :; done; printf '%s' "$a"; }
case "$1" in
info) echo /tmp ;;
pull) ;;
exec)
	# caddy reload: refuses BROKEN, and one domain in two site files.
	cat @ROOT@/caddy/sites/*.caddy > $D/all 2>/dev/null
	! grep -q BROKEN $D/all || exit 1
	[ -z "$(grep '{$' $D/all | sort | uniq -d)" ] || { echo "ambiguous site definition" >&2; exit 1; }
	cp $D/all $D/served ;;
network|volume)
	case "$*" in *--format*) echo shop/production ;; *connect*) echo "join $3" >> $D/joined ;; esac ;;
ps)
	for f in $D/c/*; do
		[ -f "$f" ] || continue
		n=${f##*/}
		all="$*"
		case "$all" in
		*compose.project=*) p=${all##*compose.project=}; [ "$n" = "$p" ] && echo "$n" ;;
		*-aq*) echo "$n" ;;
		*) grep -q running "$f" && echo "$n" ;;
		esac
	done ;;
inspect)
	n=$(last "$@")
	case "$*" in
	*Networks*) echo "bridge fbx_shop_production" ;;
	*State.Status*) h=none; v=${n##*_v}; [ ! -f $D/sick_$v ] || h=unhealthy; echo "$(cat $D/c/$n) $h 0 0 web" ;;
	*ferrybox.version*) echo "${n##*_v}" ;;
	*) ;;
	esac ;;
stop) n=$(last "$@"); echo exited > $D/c/$n ;;
compose)
	p=$3
	case "$*" in
	*" up "*) echo running > $D/c/$p ;;
	*" stop "*) [ ! -f $D/c/$p ] || echo exited > $D/c/$p ;;
	*" down "*) rm -f $D/c/$p ;;
	esac ;;
esac
exit 0
`

func newSim(t *testing.T) *sim {
	t.Helper()
	dir := t.TempDir()
	s := &sim{t: t, root: filepath.Join(dir, "ferry"), bin: filepath.Join(dir, "bin"), dk: filepath.Join(dir, "dk")}
	for _, d := range []string{s.root + "/caddy/sites", s.root + "/apps/shop/production/versions", s.bin, s.dk + "/c"} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	s.write(s.root+"/owner", `{"id":"0123456789abcdef","name":"x"}`)
	s.write(dir+"/meminfo", "MemAvailable: 9999999 kB\n")
	s.stub("docker", strings.NewReplacer("@DK@", s.dk, "@ROOT@", s.root).Replace(simDocker))
	s.stub("flock", "#!/bin/sh\nexit 0\n")
	s.stub("sync", "#!/bin/sh\nexit 0\n")
	s.stub("sleep", "#!/bin/sh\nexec /bin/sleep 0.02\n")
	s.stub("systemctl", "#!/bin/sh\necho inactive\n")
	s.stub("id", "#!/bin/sh\necho 0\n")
	s.stub("sed", "#!/bin/sh\nif [ \"$1\" = -i ]; then shift; exec /usr/bin/sed -i '' \"$@\"; fi\nexec /usr/bin/sed \"$@\"\n")
	s.stub("mv", "#!/bin/sh\nif [ \"$1\" = -fT ]; then rm -f \"$3\"; exec /bin/mv -f \"$2\" \"$3\"; fi\nexec /bin/mv \"$@\"\n")
	return s
}

func (s *sim) stub(n, b string) {
	if err := os.WriteFile(filepath.Join(s.bin, n), []byte(b), 0o755); err != nil {
		s.t.Fatal(err)
	}
}
func (s *sim) write(f, b string) {
	_ = os.MkdirAll(filepath.Dir(f), 0o755)
	if err := os.WriteFile(f, []byte(b), 0o600); err != nil {
		s.t.Fatal(err)
	}
}
func (s *sim) read(f string) string { b, _ := os.ReadFile(f); return string(b) }
func (s *sim) env() string          { return s.root + "/apps/shop/production" }
func (s *sim) site() string         { return s.root + "/caddy/sites/shop.production.caddy" }
func (s *sim) version(n int)        { s.write(fmt.Sprintf("%s/versions/%d/compose.yaml", s.env(), n), "{}") }
func (s *sim) current(n int) {
	_ = os.Remove(s.env() + "/current")
	if err := os.Symlink(fmt.Sprintf("versions/%d", n), s.env()+"/current"); err != nil {
		s.t.Fatal(err)
	}
}
func (s *sim) container(v int, state string) {
	s.write(fmt.Sprintf("%s/c/shop_production_v%d", s.dk, v), state+"\n")
}
func (s *sim) containers() string {
	out := ""
	es, _ := os.ReadDir(s.dk + "/c")
	for _, e := range es {
		out += e.Name() + "=" + strings.TrimSpace(s.read(s.dk+"/c/"+e.Name())) + " "
	}
	return out
}

func (s *sim) sh(script string) string {
	s.t.Helper()
	script = strings.ReplaceAll(script, "PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin", "PATH="+s.bin+":/usr/bin:/bin:/usr/sbin:/sbin")
	script = strings.ReplaceAll(script, ServerRoot, s.root)
	script = strings.ReplaceAll(script, "/proc/meminfo", filepath.Dir(s.root)+"/meminfo")
	f := filepath.Join(filepath.Dir(s.root), "script")
	s.write(f, script)
	c := exec.Command("/bin/dash", append([]string{f}, s.args...)...)
	c.Env = append(os.Environ(), "PATH="+s.bin+":"+os.Getenv("PATH"))
	if s.in != nil {
		c.Stdin = bytes.NewReader(s.in)
	}
	b, _ := c.CombinedOutput()
	return string(b)
}

// helper runs the helper for deployment id.
func (s *sim) helper(mode string, id int64, from, to int, site string) string {
	s.t.Helper()
	d := fmt.Sprintf("%s/deployments/%d", s.env(), id)
	l := testLaunch()
	l.App, l.Environment, l.Deployment, l.From, l.To = "shop", "production", id, from, to
	l.Owner.ID = "0123456789abcdef"
	l.Images, l.Volumes, l.Jobs = nil, nil, nil
	l.DiskNeeded, l.MemNeeded, l.HealthSeconds, l.StopSeconds = 0, 0, 3, 1
	s.write(d+"/plan.env", l.PlanEnv())
	if site != "" {
		s.write(d+"/site.caddy", site)
	}
	s.args = []string{mode, "shop", "production", fmt.Sprint(id), "run001"}
	defer func() { s.args = nil }()
	s.sh(HelperScript)
	return s.read(d + "/log")
}

// Run makes sim a Runner: scripts of the engine run in it.
func (s *sim) Run(_ context.Context, _, script string, in []byte) (string, error) {
	s.in = in
	defer func() { s.in = nil }()
	return s.sh(script), nil
}

func siteOf(v int, extra string) string {
	return fmt.Sprintf("shop.example.com {\n%s\treverse_proxy shop_production_web_v%d:80\n}\n", extra, v)
}

// ---- earlier points, host half

func TestFinalOKUpdateAndBack(t *testing.T) {
	s := newSim(t)
	s.version(1)
	s.version(2)
	s.current(1)
	s.container(1, "running")
	s.write(s.site(), siteOf(1, ""))
	log := s.helper("deploy", 5, 1, 2, siteOf(2, ""))
	if !strings.Contains(s.read(s.env()+"/state.json"), `"state":"live"`) || s.read(s.site()) != siteOf(2, "") || s.containers() != "shop_production_v2=running " {
		t.Fatalf("%s\n%s\n%s", s.containers(), s.read(s.site()), log)
	}
	// v3 is sick: v2 and its site come back.
	s.version(3)
	s.write(s.dk+"/sick_3", "")
	log = s.helper("deploy", 6, 2, 3, siteOf(3, ""))
	if !strings.Contains(s.read(s.env()+"/state.json"), `"state":"went_back"`) || s.read(s.site()) != siteOf(2, "") || s.containers() != "shop_production_v2=running " {
		t.Fatalf("%s\n%s\n%s", s.containers(), s.read(s.site()), log)
	}
}

// A2: FROM is not the current link. A3: back from an old one. A4: another
// version left running.
func TestFinalOKHostChecks(t *testing.T) {
	s := newSim(t)
	for i := 1; i <= 3; i++ {
		s.version(i)
	}
	s.current(2)
	s.container(2, "running")
	s.helper("deploy", 7, 1, 3, "")
	if !strings.Contains(s.read(s.env()+"/state.json"), `"code":"replaced"`) || s.containers() != "shop_production_v2=running " {
		t.Fatalf("A2: %s %s", s.containers(), s.read(s.env()+"/state.json"))
	}
	before := s.read(s.env() + "/state.json")
	log := s.helper("back", 5, 1, 2, "")
	if !strings.Contains(log, "came after this one") || s.read(s.env()+"/state.json") != before || s.containers() != "shop_production_v2=running " {
		t.Fatalf("A3: %s", log)
	}
	s.current(1)
	s.container(1, "running") // and v2 half-started
	log = s.helper("deploy", 8, 1, 3, "")
	if s.containers() != "shop_production_v2=exited shop_production_v3=running " {
		t.Fatalf("A4: %s\n%s", s.containers(), log)
	}
}

// ---- new faults

// A deployment ends broken; the user puts a password on the site (allowed:
// broken is an end); then "bring the old version back": the site kept at the
// switch goes back, without the password.
func TestFinalBadBackDropsPassword(t *testing.T) {
	s := newSim(t)
	s.version(1)
	s.version(2)
	s.current(1)
	s.container(1, "running")
	s.write(s.site(), siteOf(1, ""))
	s.write(s.dk+"/sick_1", "") // the old one does not come back at first
	s.write(s.dk+"/sick_2", "")
	s.helper("deploy", 5, 1, 2, siteOf(2, ""))
	if !strings.Contains(s.read(s.env()+"/state.json"), `"state":"broken"`) {
		t.Fatal(s.read(s.env() + "/state.json"))
	}
	pw := siteOf(1, "\tbasic_auth {\n\t\tadmin $2a$14$hash\n\t}\n")
	s.write(s.site(), pw) // what proxy's Load writes after PUT …/password
	_ = os.Remove(s.dk + "/sick_1")
	s.helper("back", 5, 1, 2, "")
	if got := s.read(s.site()); !strings.Contains(got, "basic_auth") {
		t.Fatalf("back is %s; the site is open again:\n%s", s.read(s.env()+"/state.json"), got)
	}
}

// The same, with the domain moved to another app meanwhile: two files have
// it, Caddy refuses, and the bad file stays.
func TestFinalBadBackTakesMovedDomain(t *testing.T) {
	s := newSim(t)
	s.version(1)
	s.version(2)
	s.current(1)
	s.write(s.site(), siteOf(1, ""))
	s.write(s.dk+"/sick_1", "")
	s.write(s.dk+"/sick_2", "")
	s.helper("deploy", 5, 1, 2, siteOf(2, ""))
	s.write(s.site(), "# empty\n")
	s.write(s.root+"/caddy/sites/blog.production.caddy", "shop.example.com {\n\treverse_proxy blog_production_web_v1:80\n}\n")
	_ = os.Remove(s.dk + "/sick_1")
	s.helper("back", 5, 1, 2, "")
	if s.sh("docker exec fbx-caddy caddy reload; echo rc=$?"); strings.Contains(s.sh("docker exec fbx-caddy caddy reload; echo rc=$?"), "rc=1") {
		t.Fatalf("every later load on this host is refused: %s", s.read(s.env()+"/state.json"))
	}
}

// The disk is full at the switch: cp fails, the reload of the old file
// works, and the helper takes that as done.
func TestFinalBadSiteCopyFails(t *testing.T) {
	for _, going := range []string{"forward", "back"} {
		s := newSim(t)
		s.version(1)
		s.version(2)
		s.current(1)
		s.container(1, "running")
		s.write(s.site(), siteOf(1, ""))
		fail := "*sites/*.new"
		if going == "back" {
			s.stub("cp", "#!/bin/sh\nfor a; do :; done\ncase \"$1 $a\" in *site.old.caddy*sites/*.new) echo 'No space left on device' >&2; exit 1 ;; esac\nexec /bin/cp \"$@\"\n")
			// Caddy takes v2's site, then the current link can't be moved?
			// No: Caddy's reload answers wrong once, after it has the file.
			d := s.read(s.bin + "/docker")
			s.stub("docker", strings.Replace(d, "	cp $D/all $D/served ;;", "	cp $D/all $D/served\n	[ -f $D/once ] || { : > $D/once; exit 1; } ;;", 1))
		} else {
			s.stub("cp", "#!/bin/sh\nfor a; do :; done\ncase \"$a\" in "+fail+") echo 'No space left on device' >&2; exit 1 ;; esac\nexec /bin/cp \"$@\"\n")
		}
		log := s.helper("deploy", 5, 1, 2, siteOf(2, ""))
		up := 1
		if strings.Contains(s.read(s.env()+"/state.json"), `"state":"live"`) {
			up = 2
		}
		if !strings.Contains(s.read(s.site()), fmt.Sprintf("_v%d:80", up)) && !strings.Contains(s.read(s.env()+"/state.json"), "broken") {
			t.Errorf("%s: %s\ncontainers: %s\nCaddy's site: %s\n%s", going, s.read(s.env()+"/state.json"), s.containers(), s.read(s.site()), log)
		}
	}
}

// "Take it as it is" after the host restarted in the middle of the switch:
// v1 is stopped, v2 runs; the link still names 1. Then Start.
func TestFinalBadTakeMidSwitch(t *testing.T) {
	s := newSim(t)
	s.version(1)
	s.version(2)
	s.current(1)
	s.container(1, "exited")
	s.container(2, "running")
	e, st, _, ctx := reviewEngine(t)
	withShop(st)
	st.versions = append(st.versions, Version{ID: 2, Number: 2})
	st.deps[5] = dep(5, 1, 2, StateUnknown, CodeHelperGone)
	st.nextDep = 5
	e.Runner = s
	d, err := e.Take(ctx, 5)
	if err != nil {
		t.Fatal(err)
	}
	said := fmt.Sprintf("%s: %q; record says current %d; the host runs %s", d.State, d.Error, st.current, s.containers())
	if err := (EnvOp{App: "shop", Environment: "production", Owner: Owner{ID: "0123456789abcdef"}}).Start(ctx, s, "a"); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(s.containers(), "v1=running") && strings.Contains(s.containers(), "v2=running") {
		t.Fatalf("%s\nafter Start both versions write to one volume: %s", said, s.containers())
	}
}

// The launch arrived, only its answer was lost; after 10 minutes the user
// clicks Stop. The host went live with v2.
func TestFinalBadStopLostLaunchThatRan(t *testing.T) {
	e, st, h, ctx := reviewEngine(t)
	withShop(st)
	st.versions = append(st.versions, Version{ID: 2, Number: 2})
	st.nextDep = 5
	st.deps[5] = dep(5, 1, 2, StateUnknown, CodeNoAnswer)
	h.down = true
	e.Start(ctx, nil)
	if _, err := e.Stop(ctx, 5); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.down = false // the host is back; there, deployment 5 ended live
	h.state = func(id int64, run string) (bool, *HostState) {
		if id == 5 {
			return false, hostState(dep(5, 1, 2, "", ""), StateLive)
		}
		// the helper: current is 2, FROM is 1
		x := hostState(Deployment{ID: id, Run: run}, StateStopped)
		x.Code, x.Error, x.Current = CodeReplaced, "version 2 is live on this host, not 1: plan again", 2
		return false, x
	}
	h.mu.Unlock()
	for i := 0; i < 3; i++ {
		p, err := e.PlanUpdate(ctx, "shop", "production")
		if err != nil || p.Confirm == "" {
			t.Fatal(err, p.Refused)
		}
		d, err := e.Deploy(ctx, p.Confirm)
		if err != nil {
			t.Fatal(err)
		}
		waitFor(t, "end", func() bool { x, _ := st.Deployment(ctx, d.ID); return IsEnd(x.State) })
		x, _ := st.Deployment(ctx, d.ID)
		_, terr := e.Take(ctx, d.ID)
		t.Logf("deploy %d: %s %q; take: %v", i+1, x.State, x.Error, terr)
	}
	if st.current == 1 {
		t.Fatal("the record says 1 for ever, the host runs 2: planning again never helps, and there is no Take")
	}
}

// busyHost answers, but another app's deployment holds the host's lock.
type busyHost struct{ *fakeHost }

func (b busyHost) Run(ctx context.Context, host, s string, in []byte) (string, error) {
	if strings.Contains(s, "flock -w 30 9 || ans busy") {
		select {
		case <-ctx.Done():
			return "", fmt.Errorf("%w: %w", ErrLost, ctx.Err())
		case <-time.After(30 * time.Second):
			return "ferrybox:busy\n", nil
		}
	}
	return b.fakeHost.Run(ctx, host, s, in)
}

// Deleting an app while the host's lock is held (another app's or its own
// deployment): the host answers, but the app is offered to be forgotten, and
// the screen (settings.tsx remove) sends the token back at once.
func TestFinalBadDeleteWhileBusyForgets(t *testing.T) {
	st := testStoreRev2(t)
	ctx := context.Background()
	if _, err := st.CreateApp(ctx, App{Name: "shop", Title: "shop", Source: SourceRef{Kind: SourceCompose, Compose: "x"}}, "a"); err != nil {
		t.Fatal(err)
	}
	dm := &Daemon{}
	dm.SetStore(st)
	dm.engine = &Engine{Store: st, Runner: busyHost{&fakeHost{}}, OwnerName: "t"}
	mux := http.NewServeMux()
	for _, rt := range dm.Routes() {
		mux.Handle(rt.Pattern, rt.Handler)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("DELETE", "/v1/apps/shop?volume=data", nil))
	t.Logf("%d %s", w.Code, w.Body)
	if i := strings.Index(w.Body.String(), `"confirm": "`); i >= 0 {
		tok := w.Body.String()[i+12:]
		tok = tok[:strings.Index(tok, `"`)]
		w = httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("DELETE", "/v1/apps/shop?volume=data&confirm="+tok, nil))
		_, err := st.App(ctx, "shop")
		if w.Code == 204 && errors.Is(err, ErrNotFound) {
			t.Fatal("204: the record and the secrets are gone; containers and the named volume still run on a host that answers")
		}
	}
}

// A log offset inside a secret gives the rest of it.
func TestFinalBadLogOffsetCutsSecret(t *testing.T) {
	st := testStoreRev2(t)
	ctx := context.Background()
	_, _ = st.CreateApp(ctx, App{Name: "shop", Title: "shop", Source: SourceRef{Kind: SourceCompose, Compose: "x"}}, "a")
	id, _ := st.EnvironmentID(ctx, "shop", "production")
	if _, err := st.SaveVariables(ctx, id, 0, []VariableChange{{Name: "PW", Value: "correct-horse", Secret: true}}); err != nil {
		t.Fatal(err)
	}
	v, err := st.AddVersion(ctx, id, Version{Compose: "{}", Variables: 1})
	if err != nil {
		t.Fatal(err)
	}
	d, err := st.AddDeployment(ctx, id, Deployment{Host: "a", To: v.Number, State: StateStopped})
	if err != nil {
		t.Fatal(err)
	}
	s := newSim(t)
	s.write(fmt.Sprintf("%s/deployments/%d/log", s.env(), d.ID), "app says pw=correct-horse\n")
	dm := &Daemon{}
	dm.SetStore(st)
	dm.engine = &Engine{Store: st, Runner: s, OwnerName: "t"}
	mux := http.NewServeMux()
	for _, rt := range dm.Routes() {
		mux.Handle(rt.Pattern, rt.Handler)
	}
	get := func(off int) string {
		w := httptest.NewRecorder()
		mux.ServeHTTP(w, httptest.NewRequest("GET", fmt.Sprintf("/v1/apps/deployments/%d/log?offset=%d", d.ID, off), nil))
		return w.Body.String()
	}
	t.Log(get(0))
	if a, b := get(12), get(13); strings.Contains(b, "orrect-horse") {
		t.Fatalf("%s%s", a, b)
	}
}

// An explicit key with a comment, or folded over two lines, is still include.
func TestFinalBadIncludeExplicitKey(t *testing.T) {
	for _, s := range []string{
		"? include # x\n: - /etc/x.yaml\nservices: {}\n",
		"? \"incl\\\n  ude\"\n: - /etc/x.yaml\nservices: {}\n",
	} {
		if CheckComposeText(s) == nil {
			t.Errorf("passes: %q", s)
		}
	}
}
