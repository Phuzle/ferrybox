package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/docker"
)

func TestDockerCLI(t *testing.T) {
	if _, err := os.Stat("/.dockerenv"); err == nil {
		t.Skip("in a container ferrybox does not watch Docker")
	}
	sock := filepath.Join(shortTempDir(t), "d.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatal(err)
	}
	id := strings.Repeat("ab", 32)
	mux := http.NewServeMux()
	mux.HandleFunc("GET /_ping", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, "OK") })
	mux.HandleFunc("GET /v1.44/version", func(w http.ResponseWriter, _ *http.Request) { io.WriteString(w, `{"Version":"29.0.0"}`) })
	mux.HandleFunc("GET /v1.44/containers/json", func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `[{"Id":"`+id+`","Names":["/web"],"Image":"nginx","State":"running","Status":"Up 1 hour","Ports":[{"IP":"0.0.0.0","PrivatePort":80,"PublicPort":8080,"Type":"tcp"}]},
			{"Id":"`+strings.Repeat("cd", 32)+`","Names":["/job"],"State":"exited","Status":"Exited (3)"}]`)
	})
	mux.HandleFunc("GET /v1.44/containers/{id}/json", func(w http.ResponseWriter, _ *http.Request) {
		io.WriteString(w, `{"State":{"StartedAt":"2026-06-01T10:00:00Z","FinishedAt":"2026-06-01T11:00:00Z","ExitCode":3}}`)
	})
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	defer srv.Close()
	// HOME is empty (TestMain), so there is no Colima to find.
	t.Setenv("COLIMA_HOME", "")
	t.Setenv("DOCKER_HOST", "unix://"+sock)

	ws := shortTempDir(t)
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: ws}, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{&docker.Service{}}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	cli := func(args ...string) (int, string, string) {
		return runCLI(append([]string{"docker", "-workspace", ws}, args...)...)
	}
	resp, err := http.Get("http://" + d.HTTPAddr() + "/v1/docker/containers")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("without a session: %d", resp.StatusCode)
	}

	var code int
	var out, errOut string
	for deadline := time.Now().Add(10 * time.Second); !strings.Contains(out, "web"); time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("no containers: %q %q", out, errOut)
		}
		code, out, errOut = cli("containers")
	}
	if code != exitOK || strings.Contains(out, "job") || !strings.Contains(out, "8080->80 (open to the network)") || !strings.Contains(out, "1 stopped, not shown") {
		t.Errorf("containers: %d %s", code, out)
	}
	if _, out, _ := cli("containers", "-all"); !strings.Contains(out, "stopped (3)") {
		t.Errorf("all: %s", out)
	}
	if code, out, errOut := cli("status"); code != exitOK || !strings.Contains(out, "healthy, for ") || !strings.Contains(out, "29.0.0") {
		t.Errorf("status: %d %s %s", code, out, errOut)
	}
	var diag struct {
		Health, Next string
		Evidence     []docker.Check
	}
	if code, out, _ := cli("diagnose", "-json"); code != exitOK || json.Unmarshal([]byte(out), &diag) != nil || diag.Health != "healthy" || diag.Next == "" || len(diag.Evidence) != 1 {
		t.Errorf("diagnose: %d %s", code, out)
	}
	if code, out, _ := cli("usage"); code != exitOK || !strings.Contains(out, "of one core") {
		t.Errorf("usage: %d %s", code, out)
	}
	if code, out, _ := cli("history"); code != exitOK || out != "Nothing was measured in that time.\n" {
		t.Errorf("history: %d %s", code, out)
	}
	if code, out, errOut := cli("history", "web", "-range", "7d", "-json"); code != exitOK || !strings.Contains(out, `"step": 1800`) {
		t.Errorf("history web: %d %s %s", code, out, errOut)
	}
	for _, c := range []struct {
		args []string
		code int
		say  string
	}{
		{[]string{"history", "nope"}, exitError, "no history of a container"},
		{[]string{"history", "-range", "2h"}, exitUsage, "1h, 24h, 7d, 30d, 1y"},
		{[]string{"history", "a", "b"}, exitUsage, "unexpected"},
		{[]string{"status", "x"}, exitUsage, "unexpected"},
		{[]string{"nope"}, exitUsage, "unknown command"},
		{nil, exitUsage, "diagnose"},
	} {
		if code, _, errOut := cli(c.args...); code != c.code || !strings.Contains(errOut, c.say) {
			t.Errorf("%v: %d %q", c.args, code, errOut)
		}
	}

	// Docker ends: exit code 3, once ferrybox believes it.
	srv.Close()
	for deadline := time.Now().Add(30 * time.Second); code != exitUnhealthy; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("still %d: %s", code, out)
		}
		code, out, _ = cli("diagnose")
	}
	if !strings.Contains(out, "Checked:") || !strings.Contains(out, "Affected: ") || !strings.Contains(out, "Next: ") {
		t.Errorf("diagnose: %s", out)
	}
	if code, out, _ := cli("containers"); code != exitOK || !strings.Contains(out, "This is the list from ") {
		t.Errorf("containers: %d %s", code, out)
	}
}

func TestDockerNotRunning(t *testing.T) {
	for _, name := range []string{"status", "diagnose", "containers", "usage", "history"} {
		if code, _, errOut := runCLI("docker", "-workspace", shortTempDir(t), name); code != exitError || !strings.HasPrefix(errOut, "ferrybox docker "+name+": ") {
			t.Errorf("%s: %d %q", name, code, errOut)
		}
	}
}

func TestWriteDocker(t *testing.T) {
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	var b strings.Builder
	writeDockerStatus(&b, docker.Status{Health: docker.Unreachable, Since: now.Add(-3 * time.Minute), Why: "The way is broken", Provider: "colima", Profile: "work",
		Machine: &docker.Machine{CPUs: 4, CPU: 12.4, Memory: 8e9, MemoryUsed: 3e9}, At: now.Add(-4 * time.Minute)}, now)
	for _, want := range []string{"unreachable, but still running, for 3m", "The way is broken", "Colima, profile work", "4m ago", "12% of 4", "3 GB of 8 GB"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("no %q in\n%s", want, b.String())
		}
	}
	b.Reset()
	v := func(f float64) *float64 { return &f }
	s := docker.Series{From: now, Step: 10, CPU: make([]*float64, 48), Memory: make([]*float64, 48), NetIn: make([]*float64, 48), NetOut: make([]*float64, 48)}
	s.CPU[2], s.CPU[3], s.Memory[3], s.NetIn[3] = v(10), v(20), v(5e6), v(2000)
	writeHistory(&b, s, false)
	lines := strings.Split(strings.TrimSpace(b.String()), "\n")
	if len(lines) != 25 || !strings.Contains(lines[2], "15.0%") || !strings.Contains(lines[2], "5 MB") || !strings.Contains(lines[2], "2 kB/s") || strings.Contains(lines[1], "%") {
		t.Errorf("history:\n%s", b.String())
	}
}
