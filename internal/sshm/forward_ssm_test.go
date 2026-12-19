package sshm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/db"
)

// fakeSSMMain makes the test binary a fake aws (FB_FAKE_AWS) or a fake
// session-manager-plugin (FB_FAKE_PLUGIN).
//
// The fake aws checks `ssm start-session --profile p --target i-…
// --document-name d --parameters json`, then starts session-manager-plugin
// found on its PATH, as the real one does. Profile "expired" fails the way
// an expired SSO sign-in does. The fake plugin listens on localPortNumber
// and relays each connection to 127.0.0.1:portNumber (standing in for the
// instance or the remote host).
func fakeSSMMain() (int, bool) {
	switch {
	case os.Getenv("FB_FAKE_PLUGIN") != "":
		return fakePlugin(os.Args[1:]), true
	case os.Getenv("FB_FAKE_AWS") != "":
		return fakeAWS(os.Args[1:]), true
	}
	return 0, false
}

func fakeAWS(args []string) int {
	if p := os.Getenv("FB_FAKE_AWS_LOG"); p != "" {
		f, _ := os.OpenFile(p, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
		fmt.Fprintln(f, strings.Join(args, " "))
		f.Close()
	}
	if len(args) != 10 || args[0] != "ssm" || args[1] != "start-session" || args[2] != "--profile" || args[4] != "--target" ||
		args[6] != "--document-name" || args[8] != "--parameters" {
		fmt.Fprintf(os.Stderr, "fake aws: unexpected %q\n", args)
		return 2
	}
	if args[3] == "expired" {
		fmt.Fprintln(os.Stderr, "\nError when retrieving token from sso: Token has expired and refresh failed")
		return 255
	}
	var params map[string][]string
	if err := json.Unmarshal([]byte(args[9]), &params); err != nil {
		fmt.Fprintln(os.Stderr, "fake aws: parameters:", err)
		return 2
	}
	if (args[7] == "AWS-StartPortForwardingSessionToRemoteHost") != (len(params["host"]) == 1) {
		fmt.Fprintln(os.Stderr, "fake aws: document and host disagree")
		return 2
	}
	plugin, err := exec.LookPath("session-manager-plugin")
	if err != nil {
		fmt.Fprintln(os.Stderr, "SessionManagerPlugin is not found. Please refer to SessionManager Documentation here")
		return 255
	}
	cmd := exec.Command(plugin, params["localPortNumber"][0], params["portNumber"][0])
	cmd.Env = append(os.Environ(), "FB_FAKE_PLUGIN=1")
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	fmt.Println("\nStarting session with SessionId: fake-0123456789")
	if err := cmd.Run(); err != nil {
		return 1
	}
	return 0
}

func fakePlugin(args []string) int {
	ln, err := net.Listen("tcp", "127.0.0.1:"+args[0])
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}
	fmt.Printf("Port %s opened for sessionId fake-0123456789.\nWaiting for connections...\n", args[0])
	for {
		c, err := ln.Accept()
		if err != nil {
			return 1
		}
		go func() {
			defer c.Close()
			up, err := net.Dial("tcp", "127.0.0.1:"+args[1])
			if err != nil {
				return
			}
			defer up.Close()
			go io.Copy(up, c)
			io.Copy(c, up)
		}()
	}
}

func TestParseSSMForward(t *testing.T) {
	f, err := ParseSSMForward("acme-dev", "i-0123456789abcdef0", "15432:db.internal:5432")
	if err != nil {
		t.Fatal(err)
	}
	if f.Via != ViaSSM || f.Kind != "L" || f.String() != "-L 15432:db.internal:5432 via SSM i-0123456789abcdef0" {
		t.Errorf("forward %+v %s", f, f)
	}
	want := []string{"ssm", "start-session", "--profile", "acme-dev", "--target", "i-0123456789abcdef0",
		"--document-name", "AWS-StartPortForwardingSessionToRemoteHost", "--parameters", `{"host":["db.internal"],"localPortNumber":["15432"],"portNumber":["5432"]}`}
	if got := ssmArgs(f); !slices.Equal(got, want) {
		t.Errorf("args\n%q\nwant\n%q", got, want)
	}
	// A region goes to aws as --region; only on SSM forwards, and checked.
	r, err := AddForwardRequest{Via: ViaSSM, Host: "acme-dev", Instance: "i-0123456789abcdef0", Spec: "15432:db.internal:5432", Region: "eu-west-1"}.Parse()
	if err != nil {
		t.Fatal(err)
	}
	if got := ssmArgs(r); !slices.Equal(got[:6], []string{"ssm", "start-session", "--profile", "acme-dev", "--region", "eu-west-1"}) {
		t.Errorf("region args %q", got)
	}
	if _, err := (AddForwardRequest{Via: ViaSSM, Host: "acme-dev", Instance: "i-0123456789abcdef0", Spec: "15432:db.internal:5432", Region: "eu-west-1;x"}).Parse(); err == nil {
		t.Error("bad region accepted")
	}
	if _, err := (AddForwardRequest{Host: "vps", Kind: "L", Spec: "8080:localhost:80", Region: "eu-west-1"}).Parse(); err == nil {
		t.Error("region on an ssh forward accepted")
	}
	for _, target := range []string{"localhost", "127.0.0.1", "i-0123456789abcdef0"} {
		f, _ := ParseSSMForward("p", "i-0123456789abcdef0", "8080:"+target+":80")
		if doc, params := f.ssmDocument(); doc != "AWS-StartPortForwardingSession" || params != `{"localPortNumber":["8080"],"portNumber":["80"]}` {
			t.Errorf("%s: %s %s", target, doc, params)
		}
	}
	for _, c := range [][3]string{
		{"p", "i-xyz", "1:h:2"},
		{"p", "", "1:h:2"},
		{"bad profile", "i-0123456789abcdef0", "1:h:2"},
		{"p", "i-0123456789abcdef0", "0.0.0.0:1:h:2"},
		{"p", "i-0123456789abcdef0", "[::1]:1:h:2"},     // loopback, but not where the plugin listens
		{"p", "i-0123456789abcdef0", "127.0.0.2:1:h:2"}, // likewise
		{"p", "i-0123456789abcdef0", "1:h"},
	} {
		if _, err := ParseSSMForward(c[0], c[1], c[2]); err == nil {
			t.Errorf("accepted %q", c)
		}
	}
	for _, req := range []AddForwardRequest{
		{Host: "p", Kind: "D", Spec: "1080", Via: ViaSSM, Instance: "i-0123456789abcdef0"},
		{Host: "p", Kind: "L", Spec: "1:h:2", Via: "k8s"},
		{Host: "web", Kind: "L", Spec: "1:h:2", Instance: "i-0123456789abcdef0"},
	} {
		if f, err := req.Parse(); err == nil {
			t.Errorf("accepted %+v -> %+v", req, f)
		}
	}
	if f, err := (AddForwardRequest{Host: "p", Spec: "1:h:2", Via: ViaSSM, Instance: "mi-0123456789abcdef0", Off: true}).Parse(); err != nil || f.Enabled {
		t.Errorf("ssm request without a kind: %+v %v", f, err)
	}
}

func TestSSMError(t *testing.T) {
	if err := ssmError(errors.New("exit status 255: Error when retrieving token from sso: Token has expired and refresh failed")); !errors.Is(err, ErrNeedsAWSSignIn) {
		t.Errorf("expired: %v", err)
	}
	if err := ssmError(errors.New("exit status 254: TargetNotConnected")); errors.Is(err, ErrNeedsAWSSignIn) {
		t.Errorf("not a sign-in error: %v", err)
	}
	if ssmError(nil) != nil {
		t.Error("nil")
	}
}

func TestSSMForwardStore(t *testing.T) {
	r := db.NewRegistry()
	RegisterForwardMigrations(r)
	d, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), "x.db"), r)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	st := NewForwardStore(d.DB)
	ctx := context.Background()
	f, _ := ParseSSMForward("acme-dev", "i-0123456789abcdef0", "15432:db.internal:5432")
	saved, err := st.Add(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	got, _ := st.Get(ctx, saved.ID)
	if got.Via != ViaSSM || got.Instance != "i-0123456789abcdef0" || got.Host != "acme-dev" {
		t.Errorf("read back %+v", got)
	}
	// An ssh forward on the same local port conflicts as usual.
	o, _ := ParseForward("web", "L", "15432:localhost:80")
	if _, err := st.Add(ctx, o); !errors.Is(err, ErrForwardConflict) {
		t.Errorf("conflict: %v", err)
	}
	// The database refuses a kind of forward it does not know.
	if _, err := d.DB.ExecContext(ctx, `UPDATE ssh_forwards SET via = 'k8s'`); err == nil {
		t.Error("via k8s stored")
	}
}

// fakeSSMSetup returns a Forwards whose aws is the fake, and the folder its
// PATH has session-manager-plugin in.
func fakeSSMSetup(t *testing.T) *Forwards {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("unix process groups and symlinks")
	}
	bin := t.TempDir()
	if err := os.Symlink(os.Args[0], filepath.Join(bin, "session-manager-plugin")); err != nil {
		t.Fatal(err)
	}
	log := filepath.Join(t.TempDir(), "aws.log")
	t.Setenv("FB_FAKE_AWS_LOG", log)
	return &Forwards{
		SSH:        "/nonexistent/ssh", // SSM forwards never run ssh
		AWS:        func() string { return os.Args[0] },
		AWSEnv:     func() []string { return append(os.Environ(), "FB_FAKE_AWS=1", "PATH="+bin) },
		MinBackoff: 50 * time.Millisecond, MaxBackoff: 200 * time.Millisecond,
		Network: func() string { return "" },
	}
}

func TestSSMForwardRuns(t *testing.T) {
	svc := fakeSSMSetup(t)
	c := forwardsDaemon(t, svc)
	ctx := context.Background()

	// The "instance" side: a server that answers "pong <line>".
	target, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer target.Close()
	go func() {
		for {
			conn, err := target.Accept()
			if err != nil {
				return
			}
			go func() {
				defer conn.Close()
				buf := make([]byte, 64)
				n, _ := conn.Read(buf)
				fmt.Fprintf(conn, "pong %s", buf[:n])
			}()
		}
	}()
	tport := target.Addr().(*net.TCPAddr).Port
	port := freePort(t)
	var added AddForwardResponse
	req := AddForwardRequest{Host: "acme-dev", Kind: "L", Spec: fmt.Sprintf("%d:db.internal:%d", port, tport), Via: ViaSSM, Instance: "i-0123456789abcdef0"}
	if err := c.Do(ctx, http.MethodPost, "/v1/forwards", req, &added); err != nil {
		t.Fatal(err)
	}
	st := waitFor(t, svc, added.Forward.ID, "connected", func(f ForwardStatus) bool { return f.State == StateConnected })
	if st.Via != ViaSSM || st.Instance != "i-0123456789abcdef0" {
		t.Errorf("status %+v", st)
	}
	conn, err := net.Dial("tcp", "127.0.0.1:"+strconv.Itoa(port))
	if err != nil {
		t.Fatal(err)
	}
	conn.Write([]byte("hi"))
	conn.SetReadDeadline(time.Now().Add(5 * time.Second))
	got, _ := io.ReadAll(conn)
	conn.Close()
	if string(got) != "pong hi" {
		t.Errorf("through the forward: %q", got)
	}

	// Off stops aws and the plugin (one process group): the port is free.
	var sw ForwardStatus
	if err := c.Do(ctx, http.MethodPost, fmt.Sprintf("/v1/forwards/%d/off", added.Forward.ID), nil, &sw); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(10 * time.Second)
	for {
		ln, err := net.Listen("tcp", "127.0.0.1:"+strconv.Itoa(port))
		if err == nil {
			ln.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("the plugin still holds the port after off")
		}
		time.Sleep(50 * time.Millisecond)
	}

	// An expired sign-in shows needs-aws-sign-in and keeps retrying.
	req = AddForwardRequest{Host: "expired", Spec: fmt.Sprintf("%d:localhost:22", freePort(t)), Via: ViaSSM, Instance: "i-0123456789abcdef0"}
	if err := c.Do(ctx, http.MethodPost, "/v1/forwards", req, &added); err != nil {
		t.Fatal(err)
	}
	st = waitFor(t, svc, added.Forward.ID, "needs sign-in", func(f ForwardStatus) bool { return f.State == StateNeedsAWSSignIn && f.Retries >= 2 })
	if !strings.Contains(st.LastError, "Token has expired") {
		t.Errorf("last error %q", st.LastError)
	}
	logged, _ := os.ReadFile(os.Getenv("FB_FAKE_AWS_LOG"))
	if !strings.Contains(string(logged), "--profile acme-dev --target i-0123456789abcdef0 --document-name AWS-StartPortForwardingSessionToRemoteHost") {
		t.Errorf("aws runs:\n%s", logged)
	}
}

func TestSameCommand(t *testing.T) {
	rec := `/opt/homebrew/bin/aws ssm start-session --profile p --target i-0123456789abcdef0`
	for ps, want := range map[string]bool{
		rec: true,
		"/opt/homebrew/Cellar/python@3.12/3.12.7/bin/python3.12 " + rec: true,
		"/opt/homebrew/opt/python@3.12/bin/python3.12 -E -s " + rec:     true,
		"/bin/sh " + rec: true,
		// Homebrew's Python on macOS, as ps shows it running aws:
		"/opt/homebrew/Cellar/python@3.15/3.15.0/Frameworks/Python.framework/Versions/3.15/Resources/Python.app/Contents/MacOS/Python " + rec: true,
		"/usr/local/bin/Python3.12 " + rec:                                                  true,
		"/Applications/Vim.app/Contents/MacOS/Vim " + rec:                                   false,
		"/bin/sh /tmp/other/aws ssm start-session --profile p --target i-0123456789abcdef0": false, // another script
		"/bin/sh " + rec + " --extra":                                                       false,
		"vim " + rec:                                                                        false, // not an interpreter
		"/opt/homebrew/bin/aws ssm start-session --profile q --target i-0":                  false,
		"": false,
	} {
		if got := sameCommand(ps, rec); got != want {
			t.Errorf("%q: %v", ps, got)
		}
	}
	// Recorded by name (an ssh found on PATH): the script's name counts.
	if !sameCommand("/usr/bin/python3 /usr/local/bin/aws ssm x", "aws ssm x") || sameCommand("/usr/bin/python3 /usr/local/bin/notaws ssm x", "aws ssm x") {
		t.Error("by name")
	}
}

func TestSSMBindAndLines(t *testing.T) {
	for _, bind := range []string{"", "localhost:", "LOCALHOST:", "127.0.0.1:"} {
		if _, err := ParseSSMForward("p", "i-0123456789abcdef0", bind+"8080:h:80"); err != nil {
			t.Errorf("bind %q: %v", bind, err)
		}
	}
	var auth int
	ssm := &stderrLines{onAuth: func() { auth++ }, ssm: true}
	ssm.Write([]byte("Starting session with SessionId: x-1\nPort 15432 opened for sessionId x-1.\nWaiting for connections...\nConnection accepted for session [x-1]\nPort 15432 is in use\n"))
	if auth != 1 || !slices.Equal(ssm.lines(), []string{"Port 15432 is in use"}) {
		t.Errorf("ssm lines: auth %d, tail %q", auth, ssm.lines())
	}
	// For ssh, only "Authenticated to" means logged in (T-32).
	auth = 0
	ssh := &stderrLines{onAuth: func() { auth++ }}
	ssh.Write([]byte("Waiting for connections...\n"))
	if auth != 0 {
		t.Error("ssh counted the plugin's line as a login")
	}
	ssh.Write([]byte("Authenticated to web ([1.2.3.4]:22) using \"publickey\".\n"))
	if auth != 1 {
		t.Error("ssh login")
	}
}

// AWSSignedIn kicks only the SSM forwards of those profiles that wait for
// a sign-in.
func TestAWSSignedIn(t *testing.T) {
	mk := func(id int64, via, host, state string) *runner {
		r := newRunner(Forward{ID: id, Via: via, Host: host, Instance: "i-0123456789abcdef0"})
		r.st.State = state
		return r
	}
	s := &Forwards{runners: map[int64]*runner{
		1: mk(1, ViaSSM, "dev", StateNeedsAWSSignIn),
		2: mk(2, ViaSSM, "dev", StateConnected),       // running: leave it
		3: mk(3, ViaSSM, "prod", StateNeedsAWSSignIn), // another profile
		4: mk(4, "", "dev", StateNeedsAWSSignIn),      // an ssh forward to a host named dev
		5: mk(5, ViaSSM, "ops", StateNeedsAWSSignIn),
	}}
	s.AWSSignedIn([]string{"dev", "ops"})
	for id, want := range map[int64]bool{1: true, 2: false, 3: false, 4: false, 5: true} {
		if got := len(s.runners[id].kickc) == 1; got != want {
			t.Errorf("forward %d kicked: %v", id, got)
		}
	}
}
