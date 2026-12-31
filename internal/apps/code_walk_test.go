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
	w.newCodeApp(r)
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
