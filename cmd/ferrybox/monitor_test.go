package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/monitor"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

func TestHostsMonitorCLI(t *testing.T) {
	const now = `{"host":"web1","state":"ok","since":"2026-12-01T10:00:00Z","heard":"2026-12-26T11:59:30Z","os":"Ubuntu 26.04 LTS","cores":4,"version":"v0.9.0","own":{"cpu":0.08,"memory":9437184,"disk":3145728},
"now":{"at":"2026-12-26T11:59:30Z","cpu":12.5,"load":0.5,"memory":2147483648,"memory_total":8589934592,"swap_total":0,"disks":[{"mount":"/","size":107374182400,"used":96636764160,"per_day":2147483648,"full_in_days":5}],"net_in":2048},
"containers":[{"name":"api","cpu":3,"memory":104857600,"limit":209715200,"kills":3,"running":true}],"reason":"","fix":""}`
	const steps = `"steps":[{"id":"check","text":"Check the server","state":"done"},{"id":"copy","text":"Copy the program and check it","state":"running"}]`
	c := &cannedDocker{answer: map[string][]string{
		"GET /v1/monitor/web1":         {"200 " + now},
		"GET /v1/monitor/web3":         {`200 {"host":"web3","state":"left","code":"no_seat","version":"v0.9.0","others":[{"user":"ops","seen":"2026-12-26T11:55:00Z"},{"seen":null,"old":true}],"reason":"It takes no rules.","fix":"Switch it on again."}`},
		"GET /v1/monitor/web3/check":   {`200 {"can":true,"joins":true,"installed":"v0.9.1","os":"Debian 13","arch":"arm64","kernel":"7.0","root":"free","user":"ana","size":6291456,"others":[{"user":"ops","seen":"2026-12-26T11:55:00Z"}],"files":[]}`},
		"DELETE /v1/monitor/web3":      {`202 {"id":"j3","kind":"off","state":"done","steps":[]}`},
		"GET /v1/monitor/web2":         {`404 {"error":"web2 is not monitored.","code":"not_monitored"}`},
		"GET /v1/monitor/web1/check":   {`200 {"can":true,"os":"Ubuntu 26.04 LTS","arch":"arm64","kernel":"7.0","root":"password","user":"ana","size":6291456,"files":[{"path":"/usr/local/bin/ferrybox-probe","what":"the program"},{"path":"/etc/systemd/system/ferrybox-health.timer","what":"health"}]}`},
		"GET /v1/monitor/old/check":    {`200 {"can":false,"code":"os","reason":"old runs CentOS 7.","files":[]}`},
		"POST /v1/monitor/web1":        {`202 {"id":"j1","kind":"on","state":"running",` + steps + `}`},
		"DELETE /v1/monitor/web1":      {`202 {"id":"j2","kind":"off","state":"done","steps":[]}`},
		"GET /v1/monitor/web1/job":     {`200 {"id":"j1","kind":"on","state":"running",` + steps + `,"prompt":{"id":"p1","text":"The password of ana on web1, for sudo.","expires":"2026-12-26T12:10:00Z"}}`, `200 {"id":"j1","kind":"on","state":"done",` + steps + `}`},
		"POST /v1/prompts/p1/answer":   {"204"},
		"GET /v1/monitor/web1/events":  {`200 {"events":[{"id":"oom:api","kind":"oom","at":"2026-12-26T10:00:00Z","times":["2026-12-26T10:00:00Z","2026-12-26T09:00:00Z","2026-12-26T08:00:00Z"],"container":"api","limit":209715200},{"id":"b","kind":"boot","at":"2026-12-26T07:00:00Z","ended":"2026-12-26T07:03:00Z","times":[],"clean":true}]}`},
		"GET /v1/monitor/web1/history": {`200 {"from":"2026-12-25T12:00:00Z","step":300,"cpu":[1,null,3],"cpu_max":[10,null,30],"memory":[1024,null,2048],"load":[1,null,1],"read":[],"write":[],"net_in":[],"net_out":[]}`},
	}}
	ws := shortTempDir(t)
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{c}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	oldWS, oldPoll, oldTTY, oldNow, oldIn := hostsWorkspace, monitorPoll, stdinIsTTY, hostsNow, keysStdin
	t.Cleanup(func() {
		hostsWorkspace, monitorPoll, stdinIsTTY, hostsNow, keysStdin = oldWS, oldPoll, oldTTY, oldNow, oldIn
	})
	tty := false
	monitorPoll, stdinIsTTY = time.Millisecond, func() bool { return tty }
	hostsNow = func() time.Time { return time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC) }
	hostsWorkspace = ws

	check := func(do func(args []string, stdout, stderr *bytes.Buffer) int, args string, wantCode int, wantAsked string, says ...string) string {
		t.Helper()
		var out, errOut bytes.Buffer
		code := do(strings.Fields(args), &out, &errOut)
		all := out.String() + errOut.String()
		if code != wantCode {
			t.Errorf("%s: %d\n%s", args, code, all)
		}
		for _, say := range says {
			if !strings.Contains(all, say) {
				t.Errorf("%s does not say %q:\n%s", args, say, all)
			}
		}
		if asked := strings.Join(c.took(), "\n"); asked != wantAsked {
			t.Errorf("%s asked:\n%s\nwant\n%s", args, asked, wantAsked)
		}
		return all
	}
	mon := func(args []string, stdout, stderr *bytes.Buffer) int { return hostsMonitor(args, stdout, stderr) }
	use := func(args []string, stdout, stderr *bytes.Buffer) int { return hostsUsageCmd(args, stdout, stderr) }

	check(mon, "web1", exitOK, "GET /v1/monitor/web1", "30 seconds ago", "0.08% of one core, 9.0 MiB")
	check(mon, "web1 status -json", exitOK, "GET /v1/monitor/web1", `"full_in_days": 5`)
	check(mon, "web2 status", exitError, "GET /v1/monitor/web2", "web2 is not monitored.")
	check(mon, "web1 maybe", exitUsage, "", "on, off or status")
	check(mon, "web1 off -health", exitUsage, "")
	check(mon, "old on -y", exitError, "GET /v1/monitor/old/check", "old runs CentOS 7.")
	if all := check(mon, "web1 on", exitError, "GET /v1/monitor/web1/check", "/usr/local/bin/ferrybox-probe", "6.0 MiB", "needs -y", "password of ana"); strings.Contains(all, "health.timer") {
		t.Error("it shows a part that is not installed")
	}
	oldSecret := monitorSecret
	t.Cleanup(func() { monitorSecret = oldSecret })
	monitorSecret = func(io.Writer, string) ([]byte, error) { return []byte("sesame"), nil }
	tty, keysStdin = true, strings.NewReader("no\n")
	check(mon, "web1 on", exitError, "GET /v1/monitor/web1/check", "Nothing was changed.")
	all := check(mon, "web1 on -y", exitOK, `GET /v1/monitor/web1/check
POST /v1/monitor/web1 {}
GET /v1/monitor/web1/job
POST /v1/prompts/p1/answer {"answer":"sesame"}
GET /v1/monitor/web1/job
GET /v1/monitor/web1`, "- Copy the program and check it", "web1 is monitored now")
	if strings.Contains(all, "sesame") {
		t.Error("the password is shown")
	}
	tty = false
	check(mon, "web1 off", exitError, "GET /v1/monitor/web1", "needs -y")
	check(mon, "web1 off -y", exitOK, "GET /v1/monitor/web1\nDELETE /v1/monitor/web1?history=keep", "not monitored any more")
	check(mon, "-y web1 off -forget -delete-history", exitOK, "DELETE /v1/monitor/web1?forget=1&history=remove")

	// Others are there too.
	check(mon, "web3", exitOK, "GET /v1/monitor/web3", "no place of their own", "2 other ferryboxes (ops, last there 5 minutes ago; an older version)", "It takes no rules.")
	if all := check(mon, "web3 on", exitError, "GET /v1/monitor/web3/check", "Also monitored by 1 other ferrybox (ops, last there 5 minutes ago)", "there already (v0.9.1), and stays as it is"); strings.Contains(all, "large") {
		t.Error("it tells the size of a program that it does not send")
	}
	check(mon, "web3 off -y", exitOK, "GET /v1/monitor/web3\nDELETE /v1/monitor/web3?history=keep")
	check(mon, "web3 off -y -everyone", exitOK, "GET /v1/monitor/web3\nDELETE /v1/monitor/web3?everyone=1&history=keep")
	check(mon, "web3 off -y -everyone -forget", exitUsage, "")
	check(mon, "web3 on -everyone", exitUsage, "")
	tty = true
	keysStdin = strings.NewReader("no\nno\n")
	check(mon, "web3 off", exitError, "GET /v1/monitor/web3", "Take your alert rules off web3? The program stays")
	keysStdin = strings.NewReader("no\n")
	check(mon, "web3 off -everyone", exitError, "GET /v1/monitor/web3", "for everybody?", "no alerts and no new figures")
	tty = false

	check(use, "web1 -range 7d", exitOK, "GET /v1/monitor/web1\nGET /v1/monitor/web1/events?range=7d\nGET /v1/monitor/web1/history?range=7d",
		"CPU          12.5%", "2.0%", "30.0%", "THE LAST 7D", "/     90.0 GiB  100.0 GiB  2.0 GiB  5 days", "api        3.0%", "api was ended because memory ran out, 3 times (its limit is 200.0 MiB)", "The server was restarted, and was off for 3m")
	check(use, "web1 -container api -json", exitOK, "GET /v1/monitor/web1\nGET /v1/monitor/web1/events?range=24h\nGET /v1/monitor/web1/history?container=api&range=24h", `"cpu_max"`)
	check(use, "web1 -now", exitError, "POST /v1/monitor/web1/collect")
	// A hint when a monitored host is removed.
	if got := monitoredOf([]string{"web1", "web2"}); len(got) != 1 || got[0] != "web1" {
		t.Errorf("%v", got)
	}
}

func TestSpark(t *testing.T) {
	f := func(v float64) *float64 { return &v }
	for _, x := range []struct {
		v    []*float64
		want string
	}{{[]*float64{f(0), f(50), nil, f(100)}, "▁▅ █"}, {[]*float64{nil, nil, nil, nil}, "    "}, {[]*float64{f(0), f(0), f(0), f(0)}, "▁▁▁▁"}, {[]*float64{f(1)}, "   █"}, {nil, "    "}} {
		if got := spark(x.v, 4); got != x.want {
			t.Errorf("%q, want %q", got, x.want)
		}
	}
}

func TestMonitorHosts(t *testing.T) {
	home := t.TempDir()
	os.MkdirAll(filepath.Join(home, ".ssh"), 0o700)
	os.WriteFile(filepath.Join(home, ".ssh", "config"), []byte("Host web1\n  HostName 192.0.2.1\n  User ana\nHost web2 *.example\n  Port 2222\n"), 0o600)
	c, err := sshm.Load(sshm.Paths{Home: home})
	if err != nil {
		t.Fatal(err)
	}
	got := monitorHosts(c, "me")
	if len(got) != 2 || got["web1"] != "ana@192.0.2.1:22" || got["web2"] != "me@web2:2222" {
		t.Errorf("%v", got)
	}
}

// The service starts in the daemon before the ssh settings are read.
func TestMonitorInTheDaemon(t *testing.T) {
	s := newMonitor(&sshm.Watcher{}, nil)
	if _, ok := s.SSHHosts(); ok {
		t.Error("it has hosts before the settings are read")
	}
	withNotifications(withHistory([]daemon.Service{s}))
	if s.History == nil || s.Changes == nil {
		t.Error("it is not wired")
	}
	s.History, s.Changes = nil, nil
	ws := daemon.Workspace{Dir: shortTempDir(t)}
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: ws, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{s}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	var list monitor.HostList
	if err := api.NewSocketClient(ws.SocketPath()).Do(context.Background(), "GET", "/v1/monitor", nil, &list); err != nil || list.Hosts == nil || len(list.Hosts) != 0 {
		t.Errorf("%v %+v", err, list)
	}
}
