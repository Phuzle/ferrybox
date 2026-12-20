package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

func TestAWSDB(t *testing.T) {
	token := fakeSSO(t)
	awsFiles(t, testAWSConfig, "")
	rds := filepath.Join(t.TempDir(), "rds")
	t.Setenv("FAKE_RDS", rds)
	noToken := func(what string, outs ...string) {
		t.Helper()
		for _, o := range outs {
			if strings.Contains(o, token) {
				t.Errorf("%s printed the token", what)
			}
		}
	}

	code, out, errOut := runCLI("aws", "db", "ls", "dev")
	if code != exitOK || !strings.Contains(out, "billing-aurora-1 (billing-aurora)") || !strings.Contains(out, "orders-pg.c1a2b3c4d5e6.eu-west-1.rds.amazonaws.com:5432") {
		t.Errorf("ls: %d\n%s%s", code, out, errOut)
	}
	code, out, _ = runCLI("aws", "db", "ls", "-json", "dev")
	var dbs []aws.Database
	if err := json.Unmarshal([]byte(out), &dbs); code != exitOK || err != nil || len(dbs) != 5 {
		t.Errorf("ls -json: %d %v", code, err)
	}
	code, out, _ = runCLI("aws", "db", "tunnels", "dev", "billing-aurora")
	if code != exitOK || !strings.Contains(out, "i-0fedcba9876543210") || strings.Index(out, "i-0fedcba9876543210") > strings.Index(out, "bastion-a") {
		t.Errorf("tunnels: %d\n%s", code, out)
	}

	// token: printed on stdout only; -copy hands it to the clipboard on stdin.
	code, out, errOut = runCLI("aws", "db", "token", "-user", "app_user", "dev", "orders-pg")
	if code != exitOK || !strings.HasPrefix(out, "orders-pg.c1a2b3c4d5e6.eu-west-1.rds.amazonaws.com:5432/?Action=connect&DBUser=app_user&") || !strings.Contains(errOut, "did not keep it") {
		t.Errorf("token: %d %q %q", code, out, errOut)
	}
	noToken("token's stderr", errOut)
	var copied string
	old := awsCopy
	awsCopy = func(s string) error { copied = s; return nil }
	t.Cleanup(func() { awsCopy = old })
	code, out, errOut = runCLI("aws", "db", "token", "-copy", "dev", "billing-aurora")
	if code != exitOK || out != "" || !strings.Contains(copied, "DBUser=admin&") || !strings.Contains(errOut, "Copied") {
		t.Errorf("token -copy: %d %q %q %q", code, out, errOut, copied)
	}
	noToken("token -copy", out, errOut)
	if code, _, _ := runCLI("aws", "db", "token", "-user", "x;y", "dev", "orders-pg"); code != exitUsage {
		t.Errorf("bad user: %d", code)
	}
	if code, _, errOut := runCLI("aws", "db", "token", "dev", "nope"); code != exitError || !strings.Contains(errOut, "no database nope") {
		t.Errorf("unknown db: %d %q", code, errOut)
	}
	// DocumentDB (and Neptune) have no IAM tokens: refused before aws runs.
	before, _ := os.ReadFile(os.Getenv("FAKE_LOG"))
	if code, out, errOut := runCLI("aws", "db", "token", "dev", "docs"); code != exitError || out != "" ||
		!strings.Contains(errOut, "docs is DocumentDB (engine docdb): no IAM database tokens; sign in with its password") {
		t.Errorf("DocumentDB token: %d %q %q", code, out, errOut)
	}
	if after, _ := os.ReadFile(os.Getenv("FAKE_LOG")); strings.Contains(string(after[len(before):]), "generate-db-auth-token") {
		t.Errorf("aws ran for a DocumentDB token:\n%s", after[len(before):])
	}
	logged, _ := os.ReadFile(os.Getenv("FAKE_LOG"))
	noToken("aws argv", string(logged))

	// tunnel: saved as an SSM forward (the daemon is not running here).
	ws := shortTempDir(t)
	code, out, errOut = runCLI("aws", "db", "tunnel", "-workspace", ws, "dev", "orders-pg")
	if code != exitOK || !strings.Contains(out, "Saved forward 1: dev -L 5432:orders-pg.c1a2b3c4d5e6.eu-west-1.rds.amazonaws.com:5432 via SSM i-0123456789abcdef0") || !strings.Contains(out, "through i-0123456789abcdef0 (bastion-a)") || !strings.Contains(out, "aws db token dev orders-pg") {
		t.Errorf("tunnel: %d\n%s%s", code, out, errOut)
	}
	// The profile says us-east-1, the endpoint eu-west-1: said, and the
	// forward runs in the database's region.
	if !strings.Contains(errOut, "orders-pg is in eu-west-1, not us-east-1") {
		t.Errorf("tunnel region note: %q", errOut)
	}
	if _, out, _ := runCLI("forwards", "-workspace", ws, "ls"); !strings.Contains(out, "via SSM i-0123456789abcdef0") {
		t.Errorf("forwards ls: %s", out)
	}
	if _, out, _ := runCLI("forwards", "-workspace", ws, "ls", "-json"); !strings.Contains(out, `"region":"eu-west-1"`) && !strings.Contains(out, `"region": "eu-west-1"`) {
		t.Errorf("forwards ls -json: no region: %s", out)
	}
	code, out, _ = runCLI("aws", "db", "tunnel", "-workspace", ws, "-via", "i-0fedcba9876543210", "-port", "13306", "-off", "dev", "billing-aurora")
	if code != exitOK || !strings.Contains(out, "13306:billing-aurora.cluster-c1a2b3c4d5e6.eu-west-1.rds.amazonaws.com:3306") {
		t.Errorf("tunnel -via: %d\n%s", code, out)
	}
	// new-db has no endpoint and no VPC: nothing to pick, the list is shown.
	if code, _, errOut := runCLI("aws", "db", "tunnel", "-workspace", ws, "dev", "new-db"); code != exitError || !strings.Contains(errOut, "-via") || !strings.Contains(errOut, "bastion-a") {
		t.Errorf("tunnel new-db: %d %q", code, errOut)
	}
	// -region other than the profile's: the forward carries the region, so
	// it is not refused.
	code, out, errOut = runCLI("aws", "db", "tunnel", "-workspace", ws, "-region", "eu-west-1", "-port", "15432", "-off", "dev", "orders-pg")
	if code != exitOK || !strings.Contains(out, "15432:orders-pg.c1a2b3c4d5e6.eu-west-1.rds.amazonaws.com:5432") || !strings.Contains(errOut, "the tunnel runs in eu-west-1") {
		t.Errorf("tunnel -region: %d\n%s%s", code, out, errOut)
	}
	if code, _, _ := runCLI("aws", "db", "tunnel", "-workspace", ws, "-via", "i-nope", "dev", "orders-pg"); code != exitUsage {
		t.Errorf("bad -via: %d", code)
	}

	// -aws-profile: the tunnel runs as another profile than the one the
	// database is listed with (e.g. a read-only one).
	code, out, errOut = runCLI("aws", "db", "tunnel", "-workspace", ws, "-aws-profile", "ferry-ops", "-port", "25432", "-off", "dev", "orders-pg")
	if code != exitOK || !strings.Contains(out, "Saved forward 4: ferry-ops -L 25432:orders-pg") || !strings.Contains(out, "as AWS profile ferry-ops") ||
		!strings.Contains(out, "aws db token dev orders-pg") {
		t.Errorf("tunnel -aws-profile: %d\n%s%s", code, out, errOut)
	}
	// Again with another profile: the same tunnel changes profile.
	code, out, errOut = runCLI("aws", "db", "tunnel", "-workspace", ws, "-aws-profile", "dev", "-port", "25432", "dev", "orders-pg")
	if code != exitOK || !strings.Contains(out, "Forward 4 now runs as AWS profile dev.") || strings.Contains(out, "Saved forward") {
		t.Errorf("tunnel -aws-profile again: %d\n%s%s", code, out, errOut)
	}
	if _, out, _ := runCLI("forwards", "-workspace", ws, "ls"); !strings.Contains(out, "4   dev ") && !strings.Contains(out, "4  dev ") {
		t.Errorf("forwards ls after the change:\n%s", out)
	}
	for _, bad := range [][]string{{"-aws-profile", "-x"}, {"-aws-profile", "a b"}} {
		if code, _, _ := runCLI(append(append([]string{"aws", "db", "tunnel", "-workspace", ws}, bad...), "dev", "orders-pg")...); code != exitUsage {
			t.Errorf("tunnel %v: %d", bad, code)
		}
	}
	if code, _, errOut := runCLI("aws", "db", "tunnel", "-workspace", ws, "-aws-profile", "nope", "dev", "orders-pg"); code != exitError || !strings.Contains(errOut, `no AWS profile "nope"`) {
		t.Errorf("tunnel -aws-profile nope: %d %q", code, errOut)
	}
	// fbx forwards profile does the same by id; only for SSM forwards.
	if code, out, errOut := runCLI("forwards", "-workspace", ws, "profile", "4", "ferry-ops"); code != exitOK || !strings.Contains(out, "Forward 4 now runs as AWS profile ferry-ops.") {
		t.Errorf("forwards profile: %d %q %q", code, out, errOut)
	}
	runCLI("forwards", "-workspace", ws, "add", "web", "-L", "18080:localhost:80", "-off")
	if code, _, errOut := runCLI("forwards", "-workspace", ws, "profile", "5", "dev"); code != exitError || !strings.Contains(errOut, "not an SSM forward") {
		t.Errorf("forwards profile of an ssh forward: %d %q", code, errOut)
	}
	if code, _, _ := runCLI("forwards", "-workspace", ws, "profile", "4", "-bad"); code != exitUsage {
		t.Errorf("forwards profile -bad: %d", code)
	}

	// url (T-79): the connection URL through the open tunnel, a password
	// placeholder, how the database signs in on stderr.
	code, out, errOut = runCLI("aws", "db", "url", "-workspace", ws, "dev", "orders-pg")
	if code != exitOK || out != "postgresql://postgres:<password>@localhost:5432/orders?sslmode=require\n" ||
		!strings.Contains(errOut, "IAM token from") || !strings.Contains(errOut, "aws db token -copy dev orders-pg") ||
		!strings.Contains(errOut, "not localhost") || !strings.Contains(errOut, "ferrybox is not running") {
		t.Errorf("url: %d %q %q", code, out, errOut)
	}
	code, out, errOut = runCLI("aws", "db", "url", "-docker", "-workspace", ws, "dev", "orders-pg")
	if code != exitOK || out != "postgresql://postgres:<password>@host.docker.internal:5432/orders?sslmode=require\n" || !strings.Contains(errOut, "not host.docker.internal") {
		t.Errorf("url -docker: %d %q %q", code, out, errOut)
	}
	// Aurora MySQL with IAM authentication off: password only, 127.0.0.1.
	runCLI("aws", "db", "tunnel", "-workspace", ws, "-via", "i-0fedcba9876543210", "-port", "23306", "dev", "billing-aurora-1")
	code, out, errOut = runCLI("aws", "db", "url", "-workspace", ws, "dev", "billing-aurora-1")
	if code != exitOK || out != "mysql://admin:<password>@127.0.0.1:23306?ssl-mode=REQUIRED\n" || !strings.Contains(errOut, "IAM database authentication is off") || strings.Contains(errOut, "IAM token") {
		t.Errorf("url mysql: %d %q %q", code, out, errOut)
	}
	// A tunnel that is off, and none at all: said, with what to run.
	if code, out, errOut := runCLI("aws", "db", "url", "-workspace", ws, "dev", "billing-aurora"); code != exitError || out != "" || !strings.Contains(errOut, "on localhost:13306 is off") || !strings.Contains(errOut, "forwards on 2") {
		t.Errorf("url, tunnel off: %d %q %q", code, out, errOut)
	}
	if code, out, errOut := runCLI("aws", "db", "url", "-workspace", ws, "dev", "docs"); code != exitError || out != "" || !strings.Contains(errOut, "no tunnel to docs") || !strings.Contains(errOut, "aws db tunnel dev docs") {
		t.Errorf("url, no tunnel: %d %q %q", code, out, errOut)
	}
	if code, _, _ := runCLI("aws", "db", "url", "dev"); code != exitUsage {
		t.Errorf("url, one argument: %d", code)
	}

	os.WriteFile(rds, []byte("expired"), 0o600)
	if code, _, errOut := runCLI("aws", "db", "ls", "dev"); code != exitError || !strings.Contains(errOut, "aws status dev") {
		t.Errorf("expired: %d %q", code, errOut)
	}
}

// The CLI waits for a new tunnel to connect or fail, and says in plain
// words when AWS refused it.
func TestWaitAndReportTunnel(t *testing.T) {
	denied := "AWS did not allow profile ro (role ReadOnly in account 111111111111) to start this tunnel: it may not use ssm:StartSession on instance i-0123456789abcdef0. A tunnel needs ssm:StartSession on instance i-0123456789abcdef0 and on the document AWS-StartPortForwardingSessionToRemoteHost. Pick a profile whose role allows that."
	states := []sshm.ForwardStatus{
		{Forward: sshm.Forward{ID: 7}, State: sshm.StateStarting},
		{Forward: sshm.Forward{ID: 7}, State: sshm.StateStarting},
		{Forward: sshm.Forward{ID: 7, Host: "ro"}, State: sshm.StateNotAllowed, LastError: denied},
	}
	calls := 0
	list := func(context.Context) ([]sshm.ForwardStatus, error) {
		st := states[min(calls, len(states)-1)]
		calls++
		return []sshm.ForwardStatus{{Forward: sshm.Forward{ID: 3}, State: sshm.StateConnected}, st}, nil
	}
	got := waitForward(context.Background(), list, 7, 10*time.Second)
	if got.State != sshm.StateNotAllowed || calls != 3 {
		t.Fatalf("waited for %+v after %d calls", got, calls)
	}
	var out, errOut strings.Builder
	if code := reportTunnel(got, &out, &errOut); code != exitError || !strings.Contains(errOut.String(), denied) ||
		!strings.Contains(errOut.String(), "forwards profile 7 <aws-profile>") || !strings.Contains(errOut.String(), "does not retry") {
		t.Errorf("not allowed: %d %q %q", code, out.String(), errOut.String())
	}
	// Still starting when the time is up.
	calls = 0
	states = states[:1]
	if got := waitForward(context.Background(), list, 7, 300*time.Millisecond); got.State != sshm.StateStarting {
		t.Errorf("timed out: %+v", got)
	}
	for _, c := range []struct {
		st   sshm.ForwardStatus
		code int
		want string
	}{
		{sshm.ForwardStatus{State: sshm.StateConnected}, exitOK, "Connected."},
		{sshm.ForwardStatus{Forward: sshm.Forward{Host: "dev"}, State: sshm.StateNeedsAWSSignIn}, exitOK, "aws sso login --profile dev"},
		{sshm.ForwardStatus{State: sshm.StateRetrying, LastError: "TargetNotConnected"}, exitOK, "Not connected yet (retrying): TargetNotConnected. ferrybox keeps trying"},
		{sshm.ForwardStatus{Forward: sshm.Forward{ID: 7}, State: sshm.StateNeedsTool, NeedsTool: sshm.SSMPlugin, Install: sshm.SSMPluginInstall}, exitError,
			"It cannot start: session-manager-plugin is not installed. Install it with: brew install --cask session-manager-plugin\nthen try again (ferrybox forwards on 7)"},
	} {
		var out, errOut strings.Builder
		if code := reportTunnel(c.st, &out, &errOut); code != c.code || !strings.Contains(out.String()+errOut.String(), c.want) {
			t.Errorf("%s: %d %q %q", c.st.State, code, out.String(), errOut.String())
		}
	}
}

// openTunnel prefers a connected tunnel, then one run as the listing
// profile; a switched-off one is only reported.
func TestOpenTunnel(t *testing.T) {
	d := aws.Database{Host: "db.example", Port: 5432}
	f := func(id int64, host string, on bool, state string) sshm.ForwardStatus {
		return sshm.ForwardStatus{Forward: sshm.Forward{ID: id, Host: host, Via: sshm.ViaSSM, TargetHost: "db.example", TargetPort: 5432, Enabled: on}, State: state}
	}
	all := []sshm.ForwardStatus{f(1, "dev", false, sshm.StateOff), f(2, "ops", true, sshm.StateRetrying), f(3, "dev", true, sshm.StateRetrying), f(4, "ops", true, sshm.StateConnected)}
	if got, _ := openTunnel(all, d, "dev"); got == nil || got.ID != 4 {
		t.Errorf("connected first: %+v", got)
	}
	if got, _ := openTunnel(all[:3], d, "dev"); got == nil || got.ID != 3 {
		t.Errorf("listing profile next: %+v", got)
	}
	if got, off := openTunnel(all[:1], d, "dev"); got != nil || off == nil || off.ID != 1 {
		t.Errorf("only off: %+v %+v", got, off)
	}
	if got, off := openTunnel(all, aws.Database{Host: "other", Port: 5432}, "dev"); got != nil || off != nil {
		t.Errorf("another database: %+v %+v", got, off)
	}
}
