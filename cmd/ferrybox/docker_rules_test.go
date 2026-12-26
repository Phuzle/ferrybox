package main

import (
	"bytes"
	"context"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
)

func TestDockerRulesCLI(t *testing.T) {
	// The times as this computer's zone has them.
	local := func(at string) string {
		v, err := time.Parse(time.RFC3339, at)
		if err != nil {
			t.Fatal(err)
		}
		return v.Local().Format("Jan 2 15:04")
	}
	const night = `{"id":"a1","kind":"schedule","on":true,"built_in":false,"text":"Stop shop at 10 pm every day, start it at 6 am","settings":{"project":"shop","days":"daily","stop_at":"22:00","start_at":"06:00"},` +
		`"last":{"at":"2026-12-25T22:00:00Z","result":"did","text":"Stopped api and web"},"stopped":["api","web"]`
	const tests = `{"id":"tests","kind":"tests","on":false,"built_in":true,"text":"Stop test containers after 2 h without activity","settings":{"hours":2,"cooldown":30},"last":null,"stopped":[]`
	c := &cannedDocker{answer: map[string][]string{
		"GET /v1/docker/rules":          {`200 {"health":"unreachable","rules":[` + night + `},` + tests + `}]}`},
		"GET /v1/docker/rules/a1":       {`200 ` + night + `,"log":[{"at":"2026-12-25T22:00:00Z","result":"did","text":"Stopped api and web"},{"at":"2026-12-24T22:00:00Z","result":"skipped","text":"Nothing to stop: it was off already"}]}`},
		"GET /v1/docker/rules/tests":    {`200 ` + tests + `,"log":[]}`},
		"PATCH /v1/docker/rules/tests":  {`200 ` + strings.Replace(tests, `"on":false`, `"on":true`, 1) + `,"log":[]}`},
		"DELETE /v1/docker/rules/a1":    {"204"},
		"DELETE /v1/docker/rules/tests": {`409 {"error":"This rule is part of ferrybox. Turn it off instead.","code":"built_in"}`},
		"POST /v1/docker/rules":         {`201 {"id":"b2","kind":"idle","on":true,"text":"Stop docs after 4 h without activity","settings":{"project":"docs","hours":4,"cooldown":30},"stopped":[],"log":[]}`},
		"POST /v1/docker/rules/preview": {
			`200 {"text":"Stop docs after 4 h without activity","from":"2026-12-19T12:00:00Z","measured":true,"total":3,"runs":[{"at":"2026-12-26T02:00:00Z","text":"Stop site: no activity for 4 h"}],"spared":["docs-db"],"note":"By the minute."}`,
			`200 {"text":"T","from":"2026-12-19T12:00:00Z","measured":true,"total":0,"runs":[],"spared":[],"note":"N."}`,
			`200 {"text":"T","from":"2026-12-19T12:00:00Z","measured":false,"total":0,"runs":[],"spared":[],"note":"N."}`},
		"PUT /v1/docker/containers/web/protected": {`200 {"name":"web","protected":true}`, `200 {"name":"web","protected":false}`},
	}}
	ws := shortTempDir(t)
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{c}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	old := dockerWorkspace
	t.Cleanup(func() { dockerWorkspace = old })

	check := func(args string, wantCode int, wantOut, wantErr string, wantAsked ...string) {
		t.Helper()
		var out, errOut bytes.Buffer
		code := runDocker(append([]string{"-workspace", ws}, strings.Fields(args)...), &out, &errOut)
		if code != wantCode || out.String() != wantOut || errOut.String() != wantErr {
			t.Errorf("%s: %d\n%s\n%s\nwant %d\n%s\n%s", args, code, out.String(), errOut.String(), wantCode, wantOut, wantErr)
		}
		if asked := c.took(); strings.Join(asked, "\n") != strings.Join(wantAsked, "\n") {
			t.Errorf("%s asked:\n%s", args, strings.Join(asked, "\n"))
		}
	}
	const at = "/v1/docker/rules"
	list := "ID     STATE  RULE                                             LAST\n" +
		"a1     on     Stop shop at 10 pm every day, start it at 6 am   " + local("2026-12-25T22:00:00Z") + ": Stopped api and web\n" +
		"tests  off    Stop test containers after 2 h without activity  never did anything\n" +
		"\nDocker does not answer, so rules about containers wait.\n"
	check("rules", exitOK, list, "", "GET "+at)
	check("rules ls", exitOK, list, "", "GET "+at)
	check("rules show a1", exitOK, "ID                a1\nRule              Stop shop at 10 pm every day, start it at 6 am\nState             on\nWill start again  api, web\n\n"+
		""+local("2026-12-25T22:00:00Z")+"  Stopped api and web\n"+local("2026-12-24T22:00:00Z")+"  Nothing to stop: it was off already (skipped)\n", "", "GET "+at+"/a1")
	check("rules show tests", exitOK, "ID     tests\nRule   Stop test containers after 2 h without activity\nState  off\nPause  30 min before it does something to the same container again\n\nIt has not done anything yet.\n", "", "GET "+at+"/tests")
	check("rules on nope tests", exitError, "tests is on: Stop test containers after 2 h without activity\n", "ferrybox docker rules on: There is no container here.\n",
		"PATCH "+at+`/nope {"on":true}`, "PATCH "+at+`/tests {"on":true}`)
	check("rules rm a1 tests", exitError, "Deleted a1\n", "ferrybox docker rules rm: This rule is part of ferrybox. Turn it off instead.\n", "DELETE "+at+"/a1", "DELETE "+at+"/tests")
	check("rules add idle -project docs -hours 4", exitOK, "ID     b2\nRule   Stop docs after 4 h without activity\nState  on\nPause  30 min before it does something to the same container again\n", "",
		"POST "+at+` {"kind":"idle","settings":{"project":"docs","hours":4},"on":true}`)
	check("rules preview idle -project docs -hours 4", exitOK, "Stop docs after 4 h without activity\nIt would have done something 3 times since "+local("2026-12-19T12:00:00Z")+":\n  "+local("2026-12-26T02:00:00Z")+"  Stop site: no activity for 4 h\n  and 2 more before that\n"+
		"Leaves alone, as they are protected: docs-db\nBy the minute.\n", "", "POST "+at+`/preview {"kind":"idle","settings":{"project":"docs","hours":4}}`)
	check("rules preview tests", exitOK, "T\nIt would have done nothing since "+local("2026-12-19T12:00:00Z")+".\nN.\n", "", "GET "+at+"/tests", "POST "+at+`/preview {"kind":"tests","settings":{"hours":2,"cooldown":30}}`)
	check("rules preview threshold -all -of cpu -percent 80 -minutes 5 -do limit -cores 1.5", exitOK, "T\nferrybox has not measured anything yet, so it cannot say what this would have done.\nN.\n", "",
		"POST "+at+`/preview {"kind":"threshold","settings":{"all":true,"of":"cpu","percent":80,"minutes":5,"do":"limit","cores":1.5}}`)
	check("rules preview tests -hours 3", exitUsage, "", "ferrybox docker rules preview: a rule you have is tried as it is, without other flags\n")
	check("rules what", exitUsage, "", "ferrybox docker rules: unknown command \"what\"\n")
	check("protect web", exitOK, "web is protected: no rule touches it.\n", "", "PUT /v1/docker/containers/web/protected {\"protected\":true}")
	check("unprotect web", exitOK, "web is not protected: rules may stop, restart or limit it.\n", "", "PUT /v1/docker/containers/web/protected {\"protected\":false}")
	var out, errOut bytes.Buffer
	if code := runDocker([]string{"-workspace", ws, "rules", "-json"}, &out, &errOut); code != exitOK || !strings.HasPrefix(out.String(), "{") {
		t.Errorf("-json: %d %s", code, out.String())
	}
}
