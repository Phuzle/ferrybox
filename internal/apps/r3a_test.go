package apps

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

// Third check, group a. Each FAILS while the fault it names is there.

// YAML's other line ends and a byte order mark: compose 5.8.1 reads the
// include in each of these.
func TestR3aIncludeBOMAndLineEnds(t *testing.T) {
	for _, s := range []string{
		"\ufeffinclude: [/etc/x.yaml]\nservices: {}\n",
		"services: {}\u2028include: [/etc/x.yaml]\n",
		"services: {}\u0085include: [/etc/x.yaml]\n",
	} {
		if CheckComposeText(s) == nil {
			t.Errorf("passes: %q", s)
		}
	}
}

// A question mark in a comment or a value is no "? key".
func TestR3aQuestionMarkInText(t *testing.T) {
	for _, s := range []string{
		"services:\n  web:\n    image: a # is this the right one ? yes\n",
		"services:\n  web:\n    image: a\n    environment:\n      TITLE: \"Quoi de neuf ?\"\n      ASK: Ready ? Go\n",
	} {
		if err := CheckComposeText(s); err != nil {
			t.Errorf("refused: %q: %v", s, err)
		}
	}
}

// Host restarted while v2 waited for its health (v1 stopped, v2 up, Caddy
// still on v1). Take: v2 is the current one; Caddy still sends to v1.
func TestR3aTakeLeavesSite(t *testing.T) {
	s := newSim(t)
	s.version(1)
	s.version(2)
	s.current(1)
	s.container(1, "exited")
	s.container(2, "running")
	s.write(s.site(), siteOf(1, ""))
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
	if got := s.read(s.site()); strings.Contains(got, "_v1:") {
		t.Fatalf("%q, record %d, runs %s; Caddy's site:\n%s", d.Error, st.current, s.containers(), got)
	}
}

// 5 was killed in the middle (unknown), 6 waited behind it and was ended by
// ferrybox: Start looks only at 6, and starts v1 beside v2 on one volume.
func TestR3aStartBesideUnknown(t *testing.T) {
	s := newSim(t)
	s.version(1)
	s.version(2)
	s.current(1)
	s.container(1, "exited")
	s.container(2, "running")
	st := testStoreRev2(t)
	ctx := context.Background()
	a, err := st.CreateApp(ctx, App{Name: "shop", Title: "shop", Source: SourceRef{Kind: SourceCompose, Compose: "x"}}, "a")
	if err != nil {
		t.Fatal(err)
	}
	env := a.Environments[0].ID
	for range 3 {
		if _, err := st.AddVersion(ctx, env, Version{Compose: "services: {}"}); err != nil {
			t.Fatal(err)
		}
	}
	_ = st.SetCurrent(ctx, env, 1)
	add := func(to int, state State, code string) {
		if _, err := st.AddDeployment(ctx, env, Deployment{Host: "a", From: 1, To: to, State: state, Code: code}); err != nil {
			t.Fatal(err)
		}
	}
	add(2, StateUnknown, CodeHelperGone)
	add(3, StateStopped, CodeReplaced)
	dm := &Daemon{}
	dm.SetStore(st)
	dm.engine = &Engine{Store: st, Runner: s, OwnerName: "t"}
	o, _ := st.Owner(ctx, "t")
	s.write(s.root+"/owner", `{"id":"`+o.ID+`","name":"x"}`)
	mux := http.NewServeMux()
	for _, rt := range dm.Routes() {
		mux.Handle(rt.Pattern, rt.Handler)
	}
	w := httptest.NewRecorder()
	mux.ServeHTTP(w, httptest.NewRequest("POST", "/v1/apps/shop/environments/production/start", nil))
	t.Logf("start: %d %s", w.Code, w.Body)
	if c := s.containers(); strings.Contains(c, "v1=running") && strings.Contains(c, "v2=running") {
		t.Fatalf("both versions run on one volume: %s", c)
	}
}

// First deployment, killed once Caddy had its site; "back" takes the app
// down but leaves the site, though the environment serves nothing.
func TestR3aBackOfFirstLeavesSite(t *testing.T) {
	s := newSim(t)
	s.version(1)
	s.container(1, "running")
	s.write(s.site(), siteOf(1, ""))
	d := s.env() + "/deployments/5"
	s.write(d+"/steps", "switching||x||\n")
	s.write(d+"/site.none", "")
	s.helper("back", 5, 0, 1, siteOf(1, ""))
	if _, err := os.Stat(s.site()); err == nil {
		t.Fatalf("%s\ncontainers %q; the site stays: %s", s.read(s.env()+"/state.json"), s.containers(), s.read(s.site()))
	}
}
