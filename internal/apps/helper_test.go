package apps

import (
	"context"
	"os/exec"
	"strings"
	"testing"
)

func TestWriteEnv(t *testing.T) {
	got, err := WriteEnv([]EnvEntry{{Name: "B", Value: "it's"}, {Name: "A", Value: "a $HOME ${X}\nb"}, {Name: "C", Value: ""}})
	if err != nil {
		t.Fatal(err)
	}
	if want := "A='a $HOME ${X}\nb'\nB='it\\'s'\nC=''\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	for _, bad := range []EnvEntry{{Name: "1A"}, {Name: "A-B"}, {Name: "A", Value: `x\'y`}, {Name: "A", Value: `x\`}, {Name: "A", Value: "x\x00"}} {
		if _, err := WriteEnv([]EnvEntry{bad}); err == nil {
			t.Errorf("%q=%q went through", bad.Name, bad.Value)
		} else if bad.Value != "" && strings.Contains(err.Error(), bad.Value) {
			t.Errorf("the error shows the value: %v", err)
		}
	}
	if _, err := WriteEnv([]EnvEntry{{Name: "A"}, {Name: "A"}}); err == nil {
		t.Error("a name twice went through")
	}
}

func testLaunch() Launch {
	return Launch{App: "shop", Environment: "production", Deployment: 42, Run: "k3v9q2", From: 6, To: 7,
		Owner:   Owner{ID: "owner-0123456789", Name: "my mac"},
		Version: &VersionFiles{Sum: digestA, Compose: "{}\n", Env: "A='x'\n"},
		Data:    &DataFiles{Compose: "{}\n", Env: ""},
		Images:  []string{"ghcr.io/example/shop:1.4@" + digestA}, Volumes: []string{"pg"}, Jobs: []string{"migrate"}}
}

func TestLaunchScript(t *testing.T) {
	script, stdin, err := testLaunch().Script()
	if err != nil {
		t.Fatal(err)
	}
	if out, err := exec.Command("sh", "-n", "-c", script).CombinedOutput(); err != nil {
		t.Fatalf("the launch script is not sh: %v %s", err, out)
	}
	if out, err := exec.Command("sh", "-n", "-c", HelperScript).CombinedOutput(); err != nil {
		t.Fatalf("the helper is not sh: %v %s", err, out)
	}
	for _, want := range []string{"--unit=ferrybox-app-42-k3v9q2 ", HelperPath + " deploy shop production 42 k3v9q2", `"id" *: *"owner-0123456789"`} {
		if !strings.Contains(script, want) {
			t.Errorf("the script lacks %q", want)
		}
	}
	// Secrets travel on stdin, never in the script (its command line).
	if strings.Contains(script, "A='x'") || !strings.Contains(string(stdin), "A='x'") {
		t.Error("the .env is in the script, or not on stdin")
	}
	for _, bad := range []func(*Launch){
		func(l *Launch) { l.App = "Shop" },
		func(l *Launch) { l.Run = "x;rm" },
		func(l *Launch) { l.Images = []string{"nginx:1"} },
		func(l *Launch) { l.Images = []string{"$(reboot)@" + digestA} },
		func(l *Launch) { l.Owner.ID = `x" ; reboot ; "` },
		func(l *Launch) { l.Volumes = []string{"a b"} },
	} {
		l := testLaunch()
		bad(&l)
		if _, _, err := l.Script(); err == nil {
			t.Errorf("%+v went through", l)
		}
	}
	back := testLaunch()
	back.Back, back.Version, back.Data = true, nil, nil
	script, _, err = back.Script()
	if err != nil || !strings.Contains(script, "--unit=ferrybox-app-42-k3v9q2-back ") || !strings.Contains(script, " back shop production 42 k3v9q2") {
		t.Fatalf("back: %v\n%s", err, script)
	}
}

func TestPlanEnvQuotes(t *testing.T) {
	env := testLaunch().PlanEnv()
	out, err := exec.Command("sh", "-c", env+"\nprintf '%s|%s|%s' \"$FROM\" \"$IMAGES\" \"$HEALTH_SECONDS\"").Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := string(out); got != "6|ghcr.io/example/shop:1.4@"+digestA+"|120" {
		t.Fatalf("got %q", got)
	}
}

func TestParseLaunch(t *testing.T) {
	cases := map[string]LaunchResult{
		"ferrybox:started\n":            {Started: true},
		"noise\nferrybox:owner Ana's\n": {Code: CodeOtherOwner, Error: "This host is managed by another ferrybox (Ana's)."},
		"ferrybox:noowner\n":            {Code: CodeOtherOwner, Error: "This host is not switched on for apps."},
		"ferrybox:differs\n":            {Code: CodeOtherWriter, Error: "The host has a version of this number that differs from ferrybox's. Nothing was changed."},
	}
	for out, want := range cases {
		got, err := parseLaunch(out)
		if err != nil || got != want {
			t.Errorf("%q: got %+v %v", out, got, err)
		}
	}
	if _, err := parseLaunch("ferrybox:sta"); err == nil {
		t.Error("half an answer went through")
	}
}

type fakeRunner struct {
	out    string
	err    error
	script string
}

func (f *fakeRunner) Run(_ context.Context, _, script string, _ []byte) (string, error) {
	f.script = script
	return f.out, f.err
}

func TestRead(t *testing.T) {
	f := &fakeRunner{out: "ferrybox:units inactive active\nferrybox:state {\"format\":1,\"deployment\":42,\"run\":\"k3v9q2\",\"state\":\"switching\"}\nferrybox:log 12\nhello\n"}
	rd, err := Read(context.Background(), f, "app-1", "shop", "production", 42, "k3v9q2", 0)
	if err != nil {
		t.Fatal(err)
	}
	if !rd.Active || rd.State == nil || rd.State.State != StateSwitching || rd.LogSize != 12 || rd.Log != "hello\n" {
		t.Fatalf("%+v", rd)
	}
	// is-active comes before state.json in the script.
	if a, s := strings.Index(f.script, "is-active"), strings.Index(f.script, "state.json"); a < 0 || s < a {
		t.Fatal("state.json is read before systemctl is-active")
	}
	f.out = "ferrybox:units inactive inactive\nferrybox:state\nferrybox:log 0\n"
	if rd, err = Read(context.Background(), f, "app-1", "shop", "production", 42, "k3v9q2", 0); err != nil || rd.Active || rd.State != nil {
		t.Fatalf("%+v %v", rd, err)
	}
	f.out = "ferrybox:units inactive inactive\n"
	if _, err := Read(context.Background(), f, "app-1", "shop", "production", 42, "k3v9q2", 0); err == nil {
		t.Fatal("a cut answer went through")
	}
}

func TestJudge(t *testing.T) {
	d := Deployment{ID: 42, Run: "k3v9q2", App: "shop", Environment: "production", State: StateSwitching}
	mine := func(s State) *HostState {
		return &HostState{Format: 1, App: "shop", Environment: "production", Deployment: 42, Run: "k3v9q2", State: s, Code: "health"}
	}
	other := &HostState{Format: 1, App: "shop", Environment: "production", Deployment: 41, Run: "aaaaaa", State: StateLive}
	cases := []struct {
		name  string
		rd    Reading
		state State
		code  string
	}{
		{"end", Reading{State: mine(StateWentBack)}, StateWentBack, "health"},
		{"end, unit still ending: not yet", Reading{Active: true, State: mine(StateLive)}, StateSwitching, ""},
		{"goes on", Reading{Active: true, State: mine(StateFetching)}, StateFetching, ""},
		{"helper gone", Reading{State: mine(StateSwitching)}, StateUnknown, CodeHelperGone},
		{"waits for the lock", Reading{Active: true, State: other}, StateWaiting, ""},
		{"other writer", Reading{State: other, Steps: true}, StateUnknown, CodeOtherWriter},
		{"never ran", Reading{State: other}, StateStopped, CodeNoHost},
		{"newer format", Reading{State: &HostState{Format: 2, Deployment: 42, Run: "k3v9q2", State: StateLive}}, StateUnknown, CodeOtherWriter},
		{"nothing yet", Reading{Active: true}, StateWaiting, ""},
		{"nothing, gone", Reading{}, StateUnknown, CodeHelperGone},
	}
	for _, c := range cases {
		o := Judge(d, c.rd)
		if o.State != c.state || o.Code != c.code {
			t.Errorf("%s: got %s %q, want %s %q", c.name, o.State, o.Code, c.state, c.code)
		}
		if o.State == StateUnknown && o.Known == "" {
			t.Errorf("%s: unknown without known", c.name)
		}
	}
}
