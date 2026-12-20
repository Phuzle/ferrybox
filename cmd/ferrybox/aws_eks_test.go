package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/kube"
)

// fakeKubectl points kubectl at the fake one and $KUBECONFIG at a temp
// file holding the test kubeconfig (JSON); it returns the file.
func fakeKubectl(t *testing.T) string {
	t.Helper()
	kubectl, _ := filepath.Abs("../../internal/kube/testdata/fake-kubectl.sh")
	old := awsLookPath
	awsLookPath = func(name string) (string, error) {
		if name == "kubectl" {
			return kubectl, nil
		}
		return old(name)
	}
	t.Cleanup(func() { awsLookPath = old })
	file := filepath.Join(t.TempDir(), "kube", "config")
	os.MkdirAll(filepath.Dir(file), 0o700)
	data, err := os.ReadFile("../../internal/kube/testdata/kubeconfig.json")
	if err != nil {
		t.Fatal(err)
	}
	os.WriteFile(file, data, 0o600)
	t.Setenv(kube.ConfigEnv, file)
	t.Setenv("FAKE_READY_DIR", t.TempDir())
	return file
}

func TestAWSEKS(t *testing.T) {
	fakeSSO(t)
	awsFiles(t, testAWSConfig, "")
	t.Setenv("FAKE_EKS", filepath.Join(t.TempDir(), "eks"))
	file := fakeKubectl(t)

	code, out, errOut := runCLI("aws", "eks", "ls", "dev")
	if code != exitOK || !strings.Contains(out, "orders-eks") || !strings.Contains(out, "arn:aws:eks:eu-west-1:111111111111:cluster/orders-eks") ||
		!strings.Contains(out, "no ("+prog+" aws eks add dev search-eks)") || !strings.Contains(out, "CREATING") {
		t.Errorf("ls: %d\n%s%s", code, out, errOut)
	}
	code, out, _ = runCLI("aws", "eks", "ls", "-json", "dev")
	var cs []aws.Cluster
	if err := json.Unmarshal([]byte(out), &cs); code != exitOK || err != nil || len(cs) != 3 {
		t.Errorf("ls -json: %d %v", code, err)
	}

	// add asks first; no is nothing changed.
	before, _ := os.ReadFile(file)
	old := keysStdin
	t.Cleanup(func() { keysStdin = old })
	keysStdin = strings.NewReader("n\n")
	code, out, errOut = runCLI("aws", "eks", "add", "dev", "search-eks")
	if after, _ := os.ReadFile(file); code != exitOK || string(after) != string(before) || !strings.Contains(errOut, "aws eks update-kubeconfig --name search-eks --region eu-west-1 --profile dev --kubeconfig "+file) ||
		!strings.Contains(errOut, "Nothing changed") || !strings.Contains(errOut, kube.BackupDir(file)) {
		t.Errorf("add, no: %d %q %q", code, out, errOut)
	}
	keysStdin = strings.NewReader("y\n")
	code, out, errOut = runCLI("aws", "eks", "add", "-alias", "search", "dev", "search-eks")
	if code != exitOK || !strings.Contains(out, "Added new context search to "+file) || !strings.Contains(out, "The old kubeconfig is in "+kube.BackupDir(file)) {
		t.Fatalf("add: %d %q %q", code, out, errOut)
	}
	backups, _ := os.ReadDir(kube.BackupDir(file))
	if len(backups) != 1 {
		t.Fatalf("backups: %v", backups)
	}
	if b, _ := os.ReadFile(filepath.Join(kube.BackupDir(file), backups[0].Name())); string(b) != string(before) {
		t.Error("the backup is not the old kubeconfig")
	}
	if code, _, errOut = runCLI("aws", "eks", "add", "-y", "dev", "nope"); code != exitError || !strings.Contains(errOut, "no EKS cluster nope") {
		t.Errorf("unknown cluster: %d %q", code, errOut)
	}
	if code, _, _ = runCLI("aws", "eks", "add", "-y", "-alias", "-x", "dev", "orders-eks"); code != exitUsage {
		t.Errorf("bad alias: %d", code)
	}
	os.WriteFile(os.Getenv("FAKE_EKS"), []byte("expired"), 0o600)
	if code, _, errOut = runCLI("aws", "eks", "ls", "dev"); code != exitError || !strings.Contains(errOut, "Sign in again") {
		t.Errorf("signed out: %d %q", code, errOut)
	}
}

func TestKube(t *testing.T) {
	fakeKubectl(t)
	for _, name := range []string{"prod-payments"} {
		os.WriteFile(filepath.Join(os.Getenv("FAKE_READY_DIR"), name), []byte("expired"), 0o600)
	}
	code, out, errOut := runCLI("kube", "contexts")
	if code != exitOK || !strings.Contains(out, "*        arn:aws:eks:eu-west-1:111111111111:cluster/orders-eks") ||
		!strings.Contains(out, "aws-signed-out") || !strings.Contains(out, "Sign in to prod") {
		t.Errorf("contexts: %d\n%s%s", code, out, errOut)
	}
	code, out, _ = runCLI("kube", "contexts", "-json", "-no-health")
	var v kube.View
	if err := json.Unmarshal([]byte(out), &v); code != exitOK || err != nil || len(v.Contexts) != 3 || v.Contexts[0].Health.State != kube.HealthUnknown {
		t.Errorf("contexts -json: %d %v %+v", code, err, v)
	}
	if code, out, errOut = runCLI("kube", "use", "kind-local"); code != exitOK || !strings.Contains(out, "Switched to context kind-local") {
		t.Errorf("use: %d %q %q", code, out, errOut)
	}
	if _, out, _ = runCLI("kube", "contexts", "-no-health"); !strings.Contains(out, "*        kind-local") {
		t.Errorf("after use:\n%s", out)
	}
	if code, _, errOut = runCLI("kube", "use", "nope"); code != exitError || !strings.Contains(errOut, "no context nope") {
		t.Errorf("unknown: %d %q", code, errOut)
	}
	if code, _, _ = runCLI("kube", "use", "a b"); code != exitUsage {
		t.Errorf("bad name: %d", code)
	}
	awsLookPath = func(string) (string, error) { return "", os.ErrNotExist }
	if code, _, errOut = runCLI("kube", "contexts"); code != exitError || !strings.Contains(errOut, kube.Install) {
		t.Errorf("no kubectl: %d %q", code, errOut)
	}
}

func TestForwardsAddKube(t *testing.T) {
	ws := shortTempDir(t)
	cli := func(args ...string) (int, string, string) {
		return runCLI(append([]string{"forwards", "-workspace", ws}, args...)...)
	}
	ctx := "arn:aws:eks:eu-west-1:111111111111:cluster/orders-eks"
	code, out, errOut := cli("add", "-kube", ctx, "-n", "shop", "svc/web", "18080:80")
	if code != exitOK || !strings.Contains(out, "Saved forward 1: "+ctx+" -L 18080:80 to svc/web in shop via kubectl") {
		t.Fatalf("add: %d %q %q", code, out, errOut)
	}
	// Flags after the arguments too.
	if code, out, errOut = cli("add", "pod/api-0", "19000:9000", "-kube", "kind-local", "-off"); code != exitOK || !strings.Contains(out, "Saved forward 2") {
		t.Errorf("flags last: %d %q %q", code, out, errOut)
	}
	if _, out, _ = cli("ls", "-json"); !strings.Contains(out, `"resource": "svc/web"`) || !strings.Contains(out, `"namespace": "shop"`) || !strings.Contains(out, `"via": "kubectl"`) {
		t.Errorf("ls -json:\n%s", out)
	}
	for _, bad := range [][]string{
		{"add", "-kube", ctx, "svc/web"},
		{"add", "-kube", ctx, "deploy/web", "18081:80"},
		{"add", "-kube", ctx, "svc/web", "18081:80", "-L", "1:a:2"},
		{"add", "web", "-L", "18082:localhost:80", "-n", "shop"},
	} {
		if code, _, _ := cli(bad...); code == exitOK {
			t.Errorf("%q accepted", bad)
		}
	}
}
