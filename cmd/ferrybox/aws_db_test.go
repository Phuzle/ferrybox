package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/cloud/aws"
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

	os.WriteFile(rds, []byte("expired"), 0o600)
	if code, _, errOut := runCLI("aws", "db", "ls", "dev"); code != exitError || !strings.Contains(errOut, "aws status dev") {
		t.Errorf("expired: %d %q", code, errOut)
	}
}
