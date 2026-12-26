package main

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/docker"
)

func TestDockerCleanupCLI(t *testing.T) {
	const (
		path = "/v1/docker/cleanup"
		web  = `{"id":"image:sha256:1","group":"images","name":"web:1","size":536870912,"about":true,"final":false}`
		self = `{"id":"image:sha256:2","group":"images","name":"box:1","size":1048576,"about":true,"kept":"Part of ferrybox","final":false}`
		old  = `{"id":"container:3","group":"containers","name":"old","note":"From db:16","size":1024,"final":true}`
		data = `{"id":"volume:shop_pgdata","group":"volumes","name":"shop_pgdata","project":"shop","probably":"a PostgreSQL database","size":1073741824,"final":true}`
		ask  = `409 {"error":"This frees about 1.5 GB.","code":"confirm_needed","confirm":"tok","items":[%s],"size":1610612736,"about":true,"lost":[%s]}`
		run  = `202 {"id":"j1","state":"checking","items":[{"id":"image:sha256:1","name":"web:1","state":"waiting"}]}`
	)
	hex := strings.Repeat("ab", 32)
	at := time.Now().Add(-90 * time.Second).UTC().Format(time.RFC3339)
	list := `200 {"at":"` + at + `","groups":[{"id":"images","size":537919488,"about":true,"items":[` + web + "," + self + `]},{"id":"containers","size":1024,"items":[` + old + `]},` +
		`{"id":"volumes","size":1073741824,"items":[` + data + `,{"id":"volume:` + hex + `","group":"volumes","name":"abababababab","note":"Without a name","size":0,"unknown":true,"final":true}]}]}`
	lost := `"All data in the volume shop_pgdata."`
	done := `200 {"id":"j1","state":"done","ended":"2026-12-26T10:00:00Z","freed":1610612736,"measured":true,"items":[{"id":"image:sha256:1","name":"web:1","state":"removed"},{"id":"volume:shop_pgdata","name":"shop_pgdata","state":"skipped","why":"The container new uses it now."}]}`
	c := &cannedDocker{answer: map[string][]string{
		"GET " + path:              {list},
		"GET " + path + "/jobs/j1": {`200 {"id":"j1","state":"freeing","items":[{"name":"web:1","state":"freeing"}]}`, `200 {"id":"j1","state":"measuring"}`, done},
	}}
	ws := shortTempDir(t)
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{c}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	oldPoll, oldIn, oldTTY := dockerRunPoll, keysStdin, stdinIsTTY
	t.Cleanup(func() { dockerRunPoll, keysStdin, stdinIsTTY = oldPoll, oldIn, oldTTY })
	dockerRunPoll = time.Millisecond
	stdinIsTTY = func() bool { return false }
	cli := func(args string) (int, string, string, string) {
		var out, errOut bytes.Buffer
		code := runDocker(append([]string{"-workspace", ws, "cleanup"}, strings.Fields(args)...), &out, &errOut)
		return code, out.String(), strings.TrimPrefix(errOut.String(), readingSays+"\n"), strings.Join(c.took(), "\n")
	}
	check := func(args string, wantCode int, wantOut, wantErr string, wantAsked ...string) {
		t.Helper()
		code, out, errOut, asked := cli(args)
		if code != wantCode || out != wantOut || errOut != wantErr {
			t.Errorf("%s: %d\n%s\n%s\nwant %d\n%s\n%s", args, code, out, errOut, wantCode, wantOut, wantErr)
		}
		if asked != strings.Join(wantAsked, "\n") {
			t.Errorf("%s asked:\n%s", args, asked)
		}
	}
	// answers are typed one after the other: each question reads its own line.
	type_ := func(s string) { keysStdin = iotest.OneByteReader(strings.NewReader(s)) }
	post := func(token string, ids ...string) string {
		for i := range ids {
			ids[i] = `"` + ids[i] + `"`
		}
		if token != "" {
			token = "?confirm=" + token
		}
		return "POST " + path + token + ` {"ids":[` + strings.Join(ids, ",") + `]}`
	}
	job := "GET " + path + "/jobs/j1"

	code, out, _, _ := cli("")
	for _, want := range []string{"Images nothing uses: 2, about 513 MB (Docker downloads", "  web:1  512 MB", "Part of ferrybox: free leaves it", "Stopped containers: 1, 1 KB",
		"shop_pgdata   1 GB       -  probably a PostgreSQL database; project shop", "abababababab  not known  -  Without a name", "Read 1m ago. Images and the build cache share parts"} {
		if code != exitOK || !strings.Contains(out, want) {
			t.Errorf("the list: %d, no %q in\n%s", code, want, out)
		}
	}
	if _, out, errOut, asked := cli("-json -fresh"); !strings.Contains(out, `"unknown": true`) || errOut != "" || asked != "GET "+path+"?fresh=1" {
		t.Errorf("json: %s %s %s", out, errOut, asked)
	}

	// Nothing goes without saying what, and without a yes.
	check("free", exitUsage, "", "ferrybox docker cleanup free: say what to free, with -cache, -images, -containers or -volume\n")
	check("free -y", exitUsage, "", "ferrybox docker cleanup free: say what to free, with -cache, -images, -containers or -volume\n")
	check("free -images", exitError, "", "ferrybox docker cleanup free: this needs a yes, so without a terminal it needs -y\n")
	check("free -y -images -volume nope", exitError, "", "ferrybox docker cleanup free: there is no unused volume nope, so nothing was freed\n", "GET "+path)
	check("free -y -volume shop", exitError, "", "ferrybox docker cleanup free: there is no unused volume shop, so nothing was freed\n", "GET "+path)
	check("free -y -cache", exitOK, "Nothing to free.\n", "", "GET "+path)

	// -y takes the images, not ferrybox's own and no volume.
	c.answer["POST "+path] = []string{fmt.Sprintf(ask, web, ""), run}
	check("free -y -images", exitOK, "Skipped shop_pgdata: The container new uses it now.\nFreed 1.5 GB: 1 removed, 1 skipped.\n", "Looking at what is still unused\nFreeing\nAsking Docker how much came free\n",
		"GET "+path, post("", "image:sha256:1"), post("tok", "image:sha256:1"), job, job, job)

	stdinIsTTY = func() bool { return true }
	const volume = "Free the volume shop_pgdata (1 GB, probably a PostgreSQL database)? Its data cannot be brought back. [y/N] "
	goes := "This goes:\n  image   web:1        512 MB\n  volume  shop_pgdata  1 GB\nIt cannot be brought back:\n  All data in the volume shop_pgdata.\nFree about 1.5 GB? [y/N] "
	c.answer["POST "+path] = []string{fmt.Sprintf(ask, web+","+data, lost)}
	type_("y\nn\n")
	check("free -images -volume shop_pgdata", exitError, "", volume+goes, "GET "+path, post("", "image:sha256:1", "volume:shop_pgdata"))
	// No to the volume: the rest is asked about without it.
	c.answer["POST "+path] = []string{fmt.Sprintf(ask, old, "")}
	type_("\n\n")
	check("free -containers -volume shop_pgdata", exitError, "", volume+"This goes:\n  container  old  1 KB\nFree about 1.5 GB? [y/N] ", "GET "+path, post("", "container:3"))
	c.answer["POST "+path] = []string{fmt.Sprintf(ask, web+","+data, lost), `409 {"error":"that confirmation is unknown","code":"confirm_stale"}`}
	type_("y\ny\n")
	check("free -images -volume shop_pgdata", exitError, "", volume+goes+"ferrybox docker cleanup free: that confirmation is unknown\n", "GET "+path, post("", "image:sha256:1", "volume:shop_pgdata"), post("tok", "image:sha256:1", "volume:shop_pgdata"))

	// By the 12 digits of the list, but not by fewer; failed and cancelled.
	c.answer["POST "+path] = []string{fmt.Sprintf(ask, data, lost), run}
	c.answer[job] = []string{`200 {"id":"j1","state":"failed","ended":"2026-12-26T10:00:00Z","freed":5,"error":"Docker stopped answering.","items":[{"name":"abababababab","state":"failed","why":"Not known."},{"name":"x","state":"left"}]}`}
	check("free -y -volume abababababab", exitError, "Nothing was freed: 1 failed, 1 not reached.\n", "Looking at what is still unused\nFailed abababababab: Not known.\nDocker stopped answering.\n",
		"GET "+path, post("", "volume:"+hex), post("tok", "volume:"+hex), job)
	check("free -y -volume ababababab", exitError, "", "ferrybox docker cleanup free: there is no unused volume ababababab, so nothing was freed\n", "GET "+path)

	c.answer["POST "+path] = []string{fmt.Sprintf(ask, web, ""), run}
	if code, out, errOut, _ := cli("free -y -json -images"); code != exitError || errOut != "" || !strings.Contains(out, `"state": "failed"`) {
		t.Errorf("json: %d %s %s", code, out, errOut)
	}
	c.answer["GET "+path] = []string{`200 {"at":"` + at + `","groups":[]}`}
	check("", exitOK, "Nothing to free: Docker keeps nothing that is not in use.\n", "", "GET "+path)
	c.answer["GET "+path] = []string{`503 {"error":"The way is broken.","code":"unavailable"}`}
	check("", exitError, "", "ferrybox docker cleanup: The way is broken.\n", "GET "+path)

	d.Shutdown(context.Background())
	for _, args := range []string{"", "free -y -cache"} {
		if code, _, errOut, _ := cli(args); code != exitError || !strings.Contains(errOut, "ferrybox is not running") {
			t.Errorf("%s without a daemon: %d %q", args, code, errOut)
		}
	}
}

// Ctrl-C leaves what was not reached.
func TestFollowCleanupCancel(t *testing.T) {
	c := &cannedDocker{answer: map[string][]string{
		"POST /v1/docker/cleanup/jobs/j1/cancel": {"200 {}"},
		"GET /v1/docker/cleanup/jobs/j1":         {`200 {"id":"j1","state":"freeing"}`, `200 {"id":"j1","state":"cancelled","ended":"2026-12-26T10:00:00Z"}`},
	}}
	ws := shortTempDir(t)
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{c}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	oldWS, oldPoll := dockerWorkspace, dockerRunPoll
	t.Cleanup(func() { dockerWorkspace, dockerRunPoll = oldWS, oldPoll })
	dockerWorkspace, dockerRunPoll = ws, 50*time.Millisecond
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	var bar bytes.Buffer
	job, err := followCleanup(ctx, docker.CleanupJob{ID: "j1", State: docker.CleanFreeing, Items: []docker.CleanupResult{{Name: "web:1", State: docker.ItemFreeing}}}, &cleanupProgress{w: &bar, tty: true})
	if err != nil || job.State != "cancelled" {
		t.Errorf("%+v %v", job, err)
	}
	n := 0
	for _, a := range c.took() {
		if strings.HasPrefix(a, "POST") {
			n++
		}
	}
	if n != 1 || !strings.HasSuffix(bar.String(), "\r\x1b[K") {
		t.Errorf("cancelled %d times, %q", n, bar.String())
	}
	var out bytes.Buffer
	writeFreed(&out, io.Discard, job)
	if out.String() != "Nothing was freed.\n" {
		t.Errorf("%q", out.String())
	}
}
