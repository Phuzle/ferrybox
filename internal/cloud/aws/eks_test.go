package aws

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/kube"
)

// eksService is a Databases with the fake aws, and a kube.Service with the
// fake kubectl reading <home>/.kube/config.
func eksService(t *testing.T) (*Databases, string, *clock) {
	t.Helper()
	cli, log := rdsCLI(t)
	t.Setenv("FAKE_EKS", filepath.Join(t.TempDir(), "eks"))
	kubectl, _ := filepath.Abs(filepath.Join("..", "..", "kube", "testdata", "fake-kubectl.sh"))
	t.Setenv("FAKE_READY_DIR", t.TempDir())
	file := filepath.Join(cli.Paths.Home, ".kube", "config")
	k := &kube.Service{Paths: kube.Paths{Home: cli.Paths.Home, Env: file}, KubectlPath: func() string { return kubectl }}
	clk := &clock{now: time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)}
	return &Databases{Paths: cli.Paths, AWSPath: cli.Path, Now: clk.Now, Kube: k}, log, clk
}

func TestClusters(t *testing.T) {
	cli, log := rdsCLI(t)
	cs, err := cli.Clusters(context.Background(), "dev", "")
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, c := range cs {
		names = append(names, c.Name)
	}
	if strings.Join(names, " ") != "analytics-eks orders-eks search-eks" {
		t.Errorf("names: %v", names)
	}
	o, _ := FindCluster(cs, "orders-eks")
	if o.Version != "1.31" || o.PlatformVersion != "eks.12" || o.Status != "ACTIVE" || o.Region != "eu-west-1" ||
		o.Endpoint != "https://ABCD1234.gr7.eu-west-1.eks.amazonaws.com" || o.Created != "2025-03-01T10:00:00.123000+00:00" {
		t.Errorf("orders: %+v", o)
	}
	if s, _ := FindCluster(cs, "search-eks"); s.Created != "2025-01-01T10:00:00Z" {
		t.Errorf("epoch createdAt: %+v", s)
	}
	if a, _ := FindCluster(cs, "analytics-eks"); a.Status != "CREATING" || a.Endpoint != "" {
		t.Errorf("creating: %+v", a)
	}
	logged, _ := os.ReadFile(log)
	if !strings.Contains(string(logged), "eks list-clusters --profile dev --output json --no-cli-pager\n") ||
		!strings.Contains(string(logged), "eks describe-cluster --name orders-eks --profile dev") {
		t.Errorf("aws runs:\n%s", logged)
	}
	t.Setenv("FAKE_EKS", filepath.Join(t.TempDir(), "eks"))
	os.WriteFile(os.Getenv("FAKE_EKS"), []byte("expired"), 0o600)
	if _, err := cli.Clusters(context.Background(), "dev", ""); !errors.Is(err, ErrSignedOut) {
		t.Errorf("signed out: %v", err)
	}
	for _, bad := range []string{"", "-x", "a b", "a/b", strings.Repeat("a", 101)} {
		if ValidClusterName(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestMatchContexts(t *testing.T) {
	cs := []Cluster{
		{Name: "orders-eks", ARN: "arn:aws:eks:eu-west-1:1:cluster/orders-eks", Endpoint: "https://A.eks.amazonaws.com", Region: "eu-west-1"},
		{Name: "by-arn", ARN: "arn:aws:eks:eu-west-1:1:cluster/by-arn", Region: "eu-west-1"},
		{Name: "by-name", ARN: "x", Region: "us-east-1"},
		{Name: "none", ARN: "y", Region: "us-east-1"},
	}
	v := kube.View{Contexts: []kube.Context{
		{Name: "old", Server: "https://a.eks.amazonaws.com/"},
		{Name: "cur", Server: "https://A.eks.amazonaws.com", Current: true},
		{Name: "arn-ctx", Cluster: "arn:aws:eks:eu-west-1:1:cluster/by-arn"},
		{Name: "named", EKSCluster: "by-name", Region: "us-east-1"},
		{Name: "named-other-region", EKSCluster: "none", Region: "eu-west-1"},
	}}
	MatchContexts(cs, v)
	want := []string{"cur", "arn-ctx", "named", ""}
	for i, c := range cs {
		if c.Context != want[i] {
			t.Errorf("%s: context %q, want %q", c.Name, c.Context, want[i])
		}
	}
}

func TestAddToKubeconfig(t *testing.T) {
	s, log, clk := eksService(t)
	file := s.Kube.File()
	c := Cluster{Name: "orders-eks", ARN: "arn:aws:eks:eu-west-1:111111111111:cluster/orders-eks", Region: "eu-west-1"}
	// No file yet: nothing to back up.
	res, err := AddToKubeconfig(context.Background(), s.cli(), file, "dev", c, "", clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	if res.Backup != "" || res.Context != c.ARN || res.File != file || !strings.Contains(res.Output, "Added new context") {
		t.Errorf("first add: %+v", res)
	}
	before, _ := os.ReadFile(file)
	res, err = AddToKubeconfig(context.Background(), s.cli(), file, "dev", c, "orders", clk.Now())
	if err != nil {
		t.Fatal(err)
	}
	if res.Context != "orders" || res.Backup == "" || filepath.Dir(res.Backup) != kube.BackupDir(file) {
		t.Errorf("second add: %+v", res)
	}
	if got, _ := os.ReadFile(res.Backup); string(got) != string(before) {
		t.Errorf("backup holds %q, want %q", got, before)
	}
	logged, _ := os.ReadFile(log)
	if !strings.Contains(string(logged), "eks update-kubeconfig --name orders-eks --region eu-west-1 --profile dev --alias orders --kubeconfig "+file) {
		t.Errorf("aws runs:\n%s", logged)
	}
	// kubectl sees the new context and its profile.
	v, err := s.Kube.View(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if k, ok := v.Find("orders"); !ok || k.Profile != "dev" || k.EKSCluster != "orders-eks" || !k.Current {
		t.Errorf("context: %+v %v", k, ok)
	}
	if _, err := AddToKubeconfig(context.Background(), s.cli(), file, "dev", c, "-bad", clk.Now()); err == nil {
		t.Error("bad alias accepted")
	}
	if got := CommandLine([]string{"aws", "eks", "update-kubeconfig", "--kubeconfig", "/a b/config"}); got != "aws eks update-kubeconfig --kubeconfig '/a b/config'" {
		t.Errorf("command line: %s", got)
	}
}

func TestClustersRoutes(t *testing.T) {
	s, log, clk := eksService(t)
	file := s.Kube.File()
	calls := func(what string) int {
		b, _ := os.ReadFile(log)
		return strings.Count(string(b), what)
	}
	do := func(h http.Handler, method, path string) (int, map[string]any) {
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
		var out map[string]any
		body, _ := io.ReadAll(rec.Body)
		json.Unmarshal(body, &out)
		return rec.Code, out
	}
	web := api.NewHTTPHandler(nil, s.Routes()...)
	sock := api.NewHandler(nil, s.Routes()...)

	code, out := do(web, "GET", "/v1/aws/clusters?profile=dev")
	if code != 200 || out["kubeconfig"] != file || len(out["clusters"].([]any)) != 3 {
		t.Fatalf("list: %d %v", code, out)
	}
	for _, c := range out["clusters"].([]any) {
		if c.(map[string]any)["context"] != nil {
			t.Errorf("in kubeconfig before any add: %v", c)
		}
	}
	// Cached like the databases.
	do(web, "GET", "/v1/aws/clusters?profile=dev")
	if n := calls("list-clusters"); n != 1 {
		t.Errorf("cached: %d calls", n)
	}

	// The dashboard: a confirm first, nothing run.
	code, out = do(web, "POST", "/v1/aws/clusters/orders-eks/kubeconfig?profile=dev")
	token, _ := out["confirm"].(string)
	if code != 409 || token == "" || out["file"] != file || out["backup_dir"] != kube.BackupDir(file) ||
		out["command"] != "aws eks update-kubeconfig --name orders-eks --region eu-west-1 --profile dev --kubeconfig "+file {
		t.Fatalf("confirm: %d %v", code, out)
	}
	if calls("update-kubeconfig") != 0 {
		t.Error("ran before the confirm")
	}
	// A token for another alias does not do.
	if code, out = do(web, "POST", "/v1/aws/clusters/orders-eks/kubeconfig?profile=dev&alias=x&confirm="+token); code != 409 || out["confirm"] != nil {
		t.Errorf("token for something else: %d %v", code, out)
	}
	code, out = do(web, "POST", "/v1/aws/clusters/orders-eks/kubeconfig?profile=dev")
	token, _ = out["confirm"].(string)
	code, out = do(web, "POST", "/v1/aws/clusters/orders-eks/kubeconfig?profile=dev&confirm="+token)
	if code != 200 || out["context"] != "arn:aws:eks:eu-west-1:111111111111:cluster/orders-eks" || out["cluster"] != "orders-eks" {
		t.Fatalf("add: %d %v", code, out)
	}
	if code, _ = do(web, "POST", "/v1/aws/clusters/orders-eks/kubeconfig?profile=dev&confirm="+token); code != 409 {
		t.Errorf("token used twice: %d", code)
	}
	// The list now links it to its context (the view was forgotten).
	code, out = do(web, "GET", "/v1/aws/clusters?profile=dev")
	found := false
	for _, c := range out["clusters"].([]any) {
		m := c.(map[string]any)
		if m["name"] == "orders-eks" {
			found = m["context"] == "arn:aws:eks:eu-west-1:111111111111:cluster/orders-eks"
		}
	}
	if !found {
		t.Errorf("not linked: %v", out)
	}
	// The socket runs at once (the CLI asked already).
	if code, out = do(sock, "POST", "/v1/aws/clusters/search-eks/kubeconfig?profile=dev"); code != 200 || out["backup"] == nil {
		t.Errorf("socket add: %d %v", code, out)
	}
	if code, _ = do(sock, "POST", "/v1/aws/clusters/nope/kubeconfig?profile=dev"); code != 404 {
		t.Errorf("unknown cluster: %d", code)
	}
	if code, _ = do(sock, "POST", "/v1/aws/clusters/a%20b/kubeconfig?profile=dev"); code != 400 {
		t.Errorf("bad name: %d", code)
	}
	if code, _ = do(sock, "POST", "/v1/aws/clusters/orders-eks/kubeconfig?profile=dev&alias=-x"); code != 400 {
		t.Errorf("bad alias: %d", code)
	}
	// Signed out: 409 aws_signed_out.
	clk.set(clk.Now().Add(time.Hour))
	os.WriteFile(os.Getenv("FAKE_EKS"), []byte("expired"), 0o600)
	if code, out = do(web, "GET", "/v1/aws/clusters?profile=dev"); code != 409 || out["code"] != CodeSignedOut {
		t.Errorf("signed out: %d %v", code, out)
	}
	// Forget drops the cached clusters too.
	os.WriteFile(os.Getenv("FAKE_EKS"), []byte("ok"), 0o600)
	clk.set(clk.Now().Add(time.Hour))
	do(web, "GET", "/v1/aws/clusters?profile=dev")
	n := calls("list-clusters")
	s.Forget([]string{"dev"})
	do(web, "GET", "/v1/aws/clusters?profile=dev")
	if calls("list-clusters") != n+1 {
		t.Error("Forget kept the clusters")
	}
}
