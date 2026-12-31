//go:build unix

package apps_test

import (
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/notify"
)

// codeRepo is a repo on this computer with a compose file, written as
// compose's own model (the walk's host gives it back as it is).
type codeRepo struct {
	t   *testing.T
	dir string
}

const webOnly = `{"services": {"web": {"image": "registry.example.com/example/web:1", "healthcheck": {"test": ["CMD", "true"]}}}}`

func newCodeRepo(t *testing.T) *codeRepo {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("no git")
	}
	t.Setenv("HOME", t.TempDir())
	r := &codeRepo{t: t, dir: t.TempDir()}
	r.git("init", "-q", "-b", "main")
	r.commit(webOnly)
	return r
}

func (r *codeRepo) git(args ...string) string {
	r.t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = r.dir
	cmd.Env = append(slices.DeleteFunc(os.Environ(), func(s string) bool { return strings.HasPrefix(s, "GIT_") }),
		"GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.test", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.test")
	out, err := cmd.CombinedOutput()
	if err != nil {
		r.t.Fatalf("git %v: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

func (r *codeRepo) commit(compose string) string {
	r.t.Helper()
	if err := os.WriteFile(filepath.Join(r.dir, "compose.yaml"), []byte(compose), 0o644); err != nil {
		r.t.Fatal(err)
	}
	r.git("add", "-A")
	r.git("commit", "-q", "--allow-empty", "-m", "change")
	return r.git("rev-parse", "HEAD")
}

func (r *codeRepo) source() map[string]any {
	return map[string]any{"kind": "code", "via": "folder", "folder": r.dir}
}

// newCodeApp puts shop online from r and gives its repo's source.
func (w *walk) newCodeApp(r *codeRepo) {
	w.t.Helper()
	newApp := map[string]any{"name": "shop", "host": "app-1", "source": r.source(), "services": []map[string]any{{"name": "web", "kind": "web", "port": 8080}}}
	var plan apps.Plan
	w.call("POST", "/v1/apps/check", newApp, unlocked, 200, &plan)
	if plan.Refused != "" || plan.Confirm == "" {
		w.t.Fatalf("plan: %+v", plan)
	}
	var dep apps.Deployment
	w.call("POST", "/v1/apps?confirm="+plan.Confirm, newApp, unlocked, 202, &dep)
	w.waitState(dep.ID, apps.StateLive)
}

// An app from a folder: its version says which commit it is, and the next
// plan takes the next commit.
func TestWalkCode(t *testing.T) {
	r := newCodeRepo(t)
	w := newWalk(t)
	first := r.git("rev-parse", "HEAD")
	var e apps.ErrorAnswer
	w.call("POST", "/v1/apps/check", map[string]any{"name": "shop", "host": "app-1", "source": r.source()}, nil, 423, &e)
	ended := make(chan apps.Deployment, 9)
	w.d.UseEnded(func(d apps.Deployment) { ended <- d })
	w.newCodeApp(r)
	if d := <-ended; d.App != "shop" || d.To != 1 || d.State != apps.StateLive {
		t.Errorf("how it ended was told as %+v", d)
	}
	var a apps.App
	w.call("GET", "/v1/apps/shop", nil, nil, 200, &a)
	if a.Source.Branch != "main" || a.Source.Folder != r.dir {
		t.Fatalf("source: %+v", a.Source)
	}
	const E = "/v1/apps/shop/environments/production"
	second := r.commit(strings.Replace(webOnly, "web:1", "web:2", 1))
	var plan apps.Plan
	w.call("POST", E+"/plan", map[string]any{}, nil, 200, &plan)
	if plan.Refused != "" || plan.To == nil || plan.To.From.Revision != second {
		t.Fatalf("plan of the second commit %s: %+v", second, plan)
	}
	if v, err := w.d.Store().Version(t.Context(), a.Environments[0].ID, 1); err != nil || v.From.Revision != first {
		t.Errorf("version 1 is of %q, not %s: %v", v.From.Revision, first, err)
	}
	r.commit(`{"services": {"web": {"build": {"context": "."}}}}`)
	w.call("POST", E+"/plan", map[string]any{}, nil, 200, &plan)
	if !strings.Contains(plan.Refused, "built from its source code") {
		t.Errorf("a service to build: %+v", plan)
	}
	r.git("rm", "-q", "compose.yaml")
	r.git("commit", "-q", "-m", "gone")
	w.call("POST", E+"/plan", map[string]any{}, nil, 200, &plan)
	if !strings.Contains(plan.Refused, "no compose.yaml") {
		t.Errorf("no compose file: %+v", plan)
	}
}

const production = "/v1/apps/shop/environments/production"

// look has ferrybox look for new commits once, waits for what it starts, and
// gives the version that runs and what it told.
func (w *walk) look() (current int, told []notify.Event) {
	w.t.Helper()
	if err := w.code.Look(w.t.Context()); err != nil {
		w.t.Fatal(err)
	}
	var ds struct {
		Deployments []apps.Deployment `json:"deployments"`
	}
	waitFor(w.t, "the deployments to end", func() bool {
		w.call("GET", "/v1/apps/deployments?app=shop", nil, nil, 200, &ds)
		return !slices.ContainsFunc(ds.Deployments, func(d apps.Deployment) bool { return !apps.IsEnd(d.State) })
	})
	var a apps.App
	w.call("GET", "/v1/apps/shop", nil, nil, 200, &a)
	w.mu.Lock()
	defer w.mu.Unlock()
	told, w.told = w.told, nil
	return a.Environments[0].Current, told
}

// byItself switches "deploy by itself" on, as the screens do.
func (w *walk) byItself() {
	w.t.Helper()
	var ask apps.ErrorAnswer
	body := map[string]any{"updates": "deploy"}
	w.call("PATCH", production, body, unlocked, 409, &ask)
	w.call("PATCH", production+"?confirm="+ask.Confirm, body, unlocked, 200, nil)
}

// The default: a new commit is told of once, and never deployed.
func TestNewCommitIsTold(t *testing.T) {
	r := newCodeRepo(t)
	w := newWalk(t)
	w.newCodeApp(r)
	if v, told := w.look(); v != 1 || len(told) != 0 {
		t.Fatalf("nothing new: version %d, %+v", v, told)
	}
	c := r.commit(strings.Replace(webOnly, "web:1", "web:2", 1))
	v, told := w.look()
	if v != 1 || len(told) != 1 || told[0].Kind != notify.AppsVersionNew || !strings.Contains(told[0].Body, c[:7]) {
		t.Fatalf("a new commit: version %d, %+v", v, told)
	}
	if v, told := w.look(); v != 1 || len(told) != 0 {
		t.Fatalf("told again: version %d, %+v", v, told)
	}
	var s struct{ New, Live, Updates string }
	w.call("GET", production+"/source", nil, nil, 200, &s)
	if s.New != c || s.Updates != "tell" || s.Live == "" {
		t.Errorf("source: %+v", s)
	}
}

// "Deploy by itself" takes an unlocked page and a yes, is for code only, and
// ends when the source is changed. What was told of before it stays a
// person's.
func TestDeployByItselfIsChosen(t *testing.T) {
	r := newCodeRepo(t)
	w := newWalk(t)
	w.newCodeApp(r)
	body := map[string]any{"updates": "deploy"}
	var e apps.ErrorAnswer
	w.call("PATCH", production, body, nil, 423, &e)
	w.call("PATCH", production, body, unlocked, 409, &e)
	for _, has := range []string{r.dir, "main", "production"} {
		if !strings.Contains(e.Error, has) {
			t.Errorf("the yes does not name %s: %s", has, e.Error)
		}
	}
	w.call("PATCH", production+"?confirm="+e.Confirm, body, nil, 423, nil)
	w.call("PATCH", production, map[string]any{"updates": "always"}, unlocked, 400, nil)

	r.commit(strings.Replace(webOnly, "web:1", "web:2", 1))
	w.look()
	w.byItself()
	if v, _ := w.look(); v != 1 {
		t.Errorf("a commit from before the yes went online: version %d", v)
	}
	r.commit(strings.Replace(webOnly, "web:1", "web:3", 1))
	if v, told := w.look(); v != 2 || len(told) != 0 {
		t.Errorf("a new commit: version %d, %+v", v, told)
	}
	var ds struct {
		Deployments []apps.Deployment `json:"deployments"`
	}
	w.call("GET", "/v1/apps/deployments?app=shop", nil, nil, 200, &ds)
	if ds.Deployments[0].Why != "source" {
		t.Errorf("why: %+v", ds.Deployments[0])
	}

	w.call("PUT", "/v1/apps/shop/source", r.source(), unlocked, 200, nil)
	r.commit(strings.Replace(webOnly, "web:1", "web:4", 1))
	if v, told := w.look(); v != 2 || len(told) != 1 {
		t.Errorf("after the source was changed: version %d, %+v", v, told)
	}
}

// A commit that asks for more than newer images never goes online without a
// person, also when a plan would let it through with a word.
func TestDeployByItselfOnlyImages(t *testing.T) {
	const base = `{"services": {"web": {"image": "registry.example.com/example/web:1", "environment": {"SITE": "https://shop.example.test"},
		"labels": {"site": "shop.example.test"}, "ports": [{"target": 8080, "published": "8080", "protocol": "tcp"}], "healthcheck": {"test": ["CMD", "true"]}}}}`
	web := func(more string) string { return strings.Replace(base, `"web": {`, `"web": {`+more+", ", 1) }
	for name, c := range map[string]struct {
		compose string
		says    string // "" goes online
	}{
		"a newer image":     {strings.Replace(base, "web:1", "web:2", 1), ""},
		"a host folder":     {web(`"volumes": [{"type": "bind", "source": "/etc", "target": "/host"}]`), "/etc"},
		"the docker socket": {web(`"volumes": [{"type": "bind", "source": "/var/run/docker.sock", "target": "/s"}]`), "docker.sock"},
		"privileged":        {web(`"privileged": true`), "privileged"},
		"host network":      {web(`"network_mode": "host"`), "network"},
		"a new port":        {strings.Replace(base, `"ports": [`, `"ports": [{"target": 22, "published": "2222"}, `, 1), "ports on the host"},
		"another port":      {strings.Replace(base, `"published": "8080"`, `"published": "80"`, 1), "ports on the host"},
		"a new domain":      {strings.Replace(base, `"labels": {`, `"labels": {"also": "other.example.test", `, 1), "more in the compose file"},
		"a domain in env":   {strings.Replace(base, "https://shop.", "https://other.", 1), "more in the compose file"},
		"a new service":     {strings.Replace(base, `"services": {`, `"services": {"miner": {"image": "registry.example.com/example/web:1"}, `, 1), "adds the service miner"},
		"another image":     {strings.Replace(base, "example/web:1", "other/web:1", 1), "another repository"},
		"a new volume":      {strings.Replace(web(`"volumes": [{"type": "volume", "source": "v", "target": "/v"}]`), `{"services"`, `{"volumes": {"v": {}}, "services"`, 1), "volumes"},
		"a new command":     {web(`"command": ["sh", "-c", "x"]`), "more in the compose file"},
		"another user":      {web(`"user": "0"`), "more in the compose file"},
		"no health check":   {strings.Replace(base, `, "healthcheck": {"test": ["CMD", "true"]}`, "", 1), "more in the compose file"},
	} {
		t.Run(name, func(t *testing.T) {
			r := newCodeRepo(t)
			r.commit(base)
			w := newWalk(t)
			w.newCodeApp(r)
			w.byItself()
			r.commit(c.compose)
			v, told := w.look()
			if c.says == "" {
				if v != 2 || len(told) != 0 {
					t.Fatalf("version %d, %+v", v, told)
				}
				return
			}
			if v != 1 || len(told) != 1 || !strings.Contains(told[0].Body, c.says) {
				t.Fatalf("version %d, %+v", v, told)
			}
			if n := len(w.launches); n != 1 {
				t.Errorf("%d launches", n)
			}
			if v, told := w.look(); v != 1 || len(told) != 0 {
				t.Errorf("again: version %d, %+v", v, told)
			}
			// The person who looked at it can.
			var plan apps.Plan
			w.call("POST", production+"/plan", map[string]any{}, nil, 200, &plan)
			if refused := strings.Contains("a host folder the docker socket privileged host network", name); refused != (plan.Refused != "") {
				t.Errorf("the plan for a person: %q", plan.Refused)
			}
		})
	}
}

// Nothing goes online by itself on top of trouble, a stop or variables
// nobody deployed yet; and a commit that failed is not tried again.
func TestDeployByItselfNeedsCalm(t *testing.T) {
	image := func(n string) string { return strings.Replace(webOnly, "web:1", "web:"+n, 1) }
	t.Run("a failure", func(t *testing.T) {
		r := newCodeRepo(t)
		w := newWalk(t)
		w.newCodeApp(r)
		w.byItself()
		r.commit(image("2"))
		w.failNext()
		if v, _ := w.look(); v != 1 || len(w.launches) != 2 {
			t.Fatalf("version %d, %d launches", v, len(w.launches))
		}
		if v, told := w.look(); v != 1 || len(w.launches) != 2 || len(told) != 0 {
			t.Fatalf("tried again: version %d, %d launches, %+v", v, len(w.launches), told)
		}
		r.commit(image("3"))
		if v, told := w.look(); v != 1 || len(told) != 1 || !strings.Contains(told[0].Body, "did not end live") {
			t.Fatalf("after a failure: version %d, %+v", v, told)
		}
	})
	t.Run("new variables", func(t *testing.T) {
		r := newCodeRepo(t)
		w := newWalk(t)
		w.newCodeApp(r)
		w.byItself()
		w.call("PUT", production+"/variables", map[string]any{"revision": 0, "changes": []map[string]any{{"name": "GREETING", "value": "hi"}}}, nil, 200, nil)
		r.commit(image("2"))
		if v, told := w.look(); v != 1 || len(told) != 1 || !strings.Contains(told[0].Body, "variables changed") {
			t.Fatalf("version %d, %+v", v, told)
		}
	})
	t.Run("stopped", func(t *testing.T) {
		r := newCodeRepo(t)
		w := newWalk(t)
		w.newCodeApp(r)
		w.byItself()
		id, err := w.d.Store().EnvironmentID(t.Context(), "shop", "production")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.d.Store().DB.Exec(`UPDATE apps_environments SET stopped_at = '2026-01-01T00:00:00Z' WHERE id = ?`, id); err != nil {
			t.Fatal(err)
		}
		r.commit(image("2"))
		if v, told := w.look(); v != 1 || len(told) != 1 || !strings.Contains(told[0].Body, "is stopped") {
			t.Fatalf("version %d, %+v", v, told)
		}
	})
	t.Run("a pull request", func(t *testing.T) {
		r := newCodeRepo(t)
		w := newWalk(t)
		w.newCodeApp(r)
		w.byItself()
		c := r.commit(image("2"))
		r.git("update-ref", "refs/pull/1/head", c)
		r.git("branch", "other", c)
		r.git("reset", "-q", "--hard", "HEAD~1")
		if v, told := w.look(); v != 1 || len(told) != 0 {
			t.Fatalf("version %d, %+v", v, told)
		}
	})
	t.Run("a source that is gone", func(t *testing.T) {
		r := newCodeRepo(t)
		w := newWalk(t)
		w.newCodeApp(r)
		if err := os.Rename(filepath.Join(r.dir, ".git"), filepath.Join(r.dir, "x")); err != nil {
			t.Fatal(err)
		}
		if v, told := w.look(); v != 1 || len(told) != 0 {
			t.Fatalf("version %d, %+v", v, told)
		}
		var s struct{ Problem string }
		w.call("GET", production+"/source", nil, nil, 200, &s)
		if !strings.Contains(s.Problem, "git repo") {
			t.Errorf("%+v", s)
		}
	})
}
