package pull

import (
	"errors"
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/activity"
	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
)

func TestTargetsAndPaths(t *testing.T) {
	for _, c := range []struct {
		runtime, target string
		ok              bool
	}{
		{RuntimeDocker, "web-1", true},
		{RuntimeDocker, "web;id", false},
		{RuntimeDocker, "-v", false},
		{RuntimeDocker, "", false},
		{RuntimePM2, "api worker", false},
		{RuntimePM2, "api:1", true},
		{RuntimePM2, "$(id)", false},
		{RuntimeSystemd, "app@1.service", true},
		{RuntimeSystemd, "--user", false},
		{RuntimeHost, "", true},
		{RuntimeHost, "x", false},
		{"k8s", "x", false},
	} {
		if err := checkTarget(c.runtime, c.target); (err == nil) != c.ok {
			t.Errorf("%s %q: %v", c.runtime, c.target, err)
		}
	}
	for p, ok := range map[string]bool{"/a b/'x'": true, "~/data": true, "data": false, "../x": false, "/a\nb": false, "~root/x": false, "": false} {
		if err := checkPath(p); (err == nil) != ok {
			t.Errorf("path %q: %v", p, err)
		}
	}
	for _, srcs := range [][]Source{
		nil,
		{{Kind: "stdin", Name: "a", Path: "/a"}},
		{{Kind: "folder", Name: "A/b", Path: "/a"}},
		{{Kind: "folder", Name: "a", Path: "/a"}, {Kind: "file", Name: "a", Path: "/b"}},
	} {
		if checkSources(srcs) == nil {
			t.Errorf("accepted %+v", srcs)
		}
	}
}

// The scripts must be valid sh, for every runtime, with an awkward Node path.
func TestScriptsParse(t *testing.T) {
	for _, a := range []App{
		{Runtime: RuntimeDocker, Target: "web"},
		{Runtime: RuntimeDocker, Target: "web", Node: "/opt/it's $(id)/node"},
		{Runtime: RuntimePM2, Target: "api"},
		{Runtime: RuntimeSystemd, Target: "app.service"},
		{Runtime: RuntimeHost, Node: "/opt/it's $(id)/node"},
	} {
		s, err := clientScript(a)
		if err != nil {
			t.Fatal(err)
		}
		cmd := exec.Command("/bin/sh", "-n")
		cmd.Stdin = strings.NewReader(s)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%+v: %v %s\n%s", a, err, out, s)
		}
	}
	if _, err := clientScript(App{Runtime: RuntimeHost, Node: "node"}); err == nil {
		t.Error("a relative Node path was accepted")
	}
}

func TestSSHArgs(t *testing.T) {
	p := &Puller{SSH: "ssh"}
	asking, quiet := p.sshArgs("web", "cmd", true), p.sshArgs("web", "cmd", false)
	for _, want := range []string{"ClearAllForwardings=yes", "RemoteCommand=none", "ForwardAgent=no", "ControlPath=none"} {
		if !slices.Contains(asking, want) || !slices.Contains(quiet, want) {
			t.Errorf("no %s", want)
		}
	}
	for _, only := range []string{"BatchMode=yes", "StrictHostKeyChecking=yes", "UpdateHostKeys=no"} {
		if slices.Contains(asking, only) || !slices.Contains(quiet, only) {
			t.Errorf("%s belongs to runs that may not ask, only", only)
		}
	}
	if got := asking[len(asking)-3:]; !slices.Equal(got, []string{"--", "web", "cmd"}) {
		t.Errorf("tail %q", got)
	}
	if _, err := p.command("-oProxyCommand=x", "true", false); err == nil {
		t.Error("a host that is an option was accepted")
	}
}

func TestClean(t *testing.T) {
	if got := clean("a\x1b[31m\u202eb\tc\x00\r", 100); got != "a[31mb c" {
		t.Errorf("%q", got)
	}
	if got := clean(strings.Repeat("é", 50), 9); got != "éééé…" {
		t.Errorf("%q", got)
	}
}

func TestSettle(t *testing.T) {
	lost := failure(CodeUnreachable, "lost")
	rep := func(e string) *syncapi.PullReport { return &syncapi.PullReport{Error: e} }
	for name, c := range map[string]struct {
		run         Run
		rep         *syncapi.PullReport
		limit, err  error
		state, code string
	}{
		"committed, then ssh died":  {run: Run{Tag: "t"}, err: lost, state: StateDone},
		"committed, then cancelled": {run: Run{Tag: "t"}, err: errCancelled, state: StateDone},
		"lost":                      {err: lost, state: StateFailed, code: CodeUnreachable},
		"size":                      {limit: &syncapi.PullLimitError{Message: "x"}, rep: rep("denied"), err: errors.New("limit"), state: StateFailed, code: CodeSizeLimit},
		"disk":                      {limit: &syncapi.PullLimitError{Disk: true}, state: StateFailed, code: CodeDiskFull},
		"cancelled":                 {err: errCancelled, state: StateCancelled},
		"stopping":                  {err: errStopping, state: StateInterrupted, code: CodeInterrupted},
		"client error":              {rep: rep("no such folder"), state: StateFailed, code: CodeClient},
		"claims success only":       {rep: rep(""), state: StateFailed, code: CodeClient},
	} {
		settle(&c.run, c.rep, c.limit, c.err)
		if c.run.State != c.state || c.run.Code != c.code {
			t.Errorf("%s: %s %s", name, c.run.State, c.run.Code)
		}
	}
	if !Retryable(CodeUnreachable) || Retryable(CodeHostKey) || Retryable(CodeAuth) || Retryable(CodeSizeLimit) {
		t.Error("Retryable")
	}
}

func TestStore(t *testing.T) {
	r := newRig(t, nil)
	r.app("", App{Tenant: "shop", Runtime: RuntimeHost}, "data", Source{Kind: "folder", Name: "f", Path: "/srv"})
	if err := r.st.RemoveConnection(r.ctx, "c-shop"); !errors.Is(err, ErrInUse) {
		t.Errorf("removed a connection in use: %v", err)
	}
	if err := r.st.RemoveConnection(r.ctx, "nope"); !errors.Is(err, ErrUnknown) {
		t.Error(err)
	}
	if err := r.st.AddConnection(r.ctx, "x", "-oProxyCommand=id"); err == nil {
		t.Error("an option was taken as a host")
	}
	j, err := r.st.Job(r.ctx, "shop", "data")
	if err != nil || j.MaxBytes != DefaultMaxBytes {
		t.Errorf("%+v %v", j, err)
	}

	// One running run per job; ending frees it, and old runs go.
	run, err := r.st.begin(r.ctx, Run{Tenant: "shop", Job: "data", Trigger: TriggerManual, Attempt: 1, Mode: modeClient})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.st.begin(r.ctx, run); !errors.Is(err, ErrRunning) {
		t.Errorf("second run: %v", err)
	}
	for range KeepRuns + 5 {
		run.State, run.Ended = StateDone, r.st.stamp()
		if err := r.st.addLog(r.ctx, run.ID, "x"); err != nil {
			t.Fatal(err)
		}
		if err := r.st.end(r.ctx, run); err != nil {
			t.Fatal(err)
		}
		if run, err = r.st.begin(r.ctx, run); err != nil {
			t.Fatal(err)
		}
	}
	list, err := r.st.Runs(r.ctx, "shop", "data", 0, 500)
	if err != nil || len(list) > KeepRuns+1 {
		t.Errorf("%d runs kept, %v", len(list), err)
	}

	// The daemon dies: the run it left is closed at the next start.
	r.d.Shutdown(r.ctx)
	r.start(nil)
	if got, _ := r.st.Run(r.ctx, run.ID); got.State != StateInterrupted || got.Code != CodeInterrupted {
		t.Errorf("after a restart: %+v", got)
	}

	// Removing the app takes everything of it along.
	if err := r.Sync.Store().RemoveTenant(r.ctx, "shop", tenantCreated(t, r, "shop")); err != nil {
		t.Fatal(err)
	}
	if apps, _ := r.st.Apps(r.ctx); len(apps) != 0 {
		t.Errorf("%+v", apps)
	}
	if list, _ := r.st.Runs(r.ctx, "", "", 0, 10); len(list) != 0 {
		t.Errorf("%+v", list)
	}
}

func tenantCreated(t *testing.T, r *rig, name string) string {
	list, err := r.Sync.Store().Tenants(r.ctx)
	if err != nil {
		t.Fatal(err)
	}
	for _, x := range list {
		if x.Name == name {
			return x.Created
		}
	}
	t.Fatalf("no tenant %s", name)
	return ""
}

func TestActivityUnknown(t *testing.T) {
	r := newRig(t, nil)
	for _, id := range []string{"sync-pull:9", "sync-pull:x", "forward:1"} {
		if err := r.Act(r.ctx, id, activity.Cancel); !errors.Is(err, activity.ErrUnknown) {
			t.Errorf("%s: %v", id, err)
		}
	}
}
