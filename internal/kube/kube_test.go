package kube

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// fakeKube writes the test kubeconfig (JSON) into a temp folder and returns
// a Service whose kubectl is the fake one.
func fakeKube(t *testing.T) (*Service, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fakes")
	}
	home := t.TempDir()
	cfg := filepath.Join(home, ".kube", "config")
	os.MkdirAll(filepath.Dir(cfg), 0o700)
	data, err := os.ReadFile(filepath.Join("testdata", "kubeconfig.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfg, data, 0o600); err != nil {
		t.Fatal(err)
	}
	kubectl, _ := filepath.Abs(filepath.Join("testdata", "fake-kubectl.sh"))
	log := filepath.Join(t.TempDir(), "log")
	t.Setenv("FAKE_LOG", log)
	t.Setenv("FAKE_READY_DIR", t.TempDir())
	s := &Service{Paths: Paths{Home: home, Env: cfg}, KubectlPath: func() string { return kubectl }, CheckTimeout: time.Second}
	return s, log
}

func setReady(t *testing.T, ctx, mode string) {
	t.Helper()
	name := strings.NewReplacer("/", "_", ":", "_").Replace(ctx)
	if err := os.WriteFile(filepath.Join(os.Getenv("FAKE_READY_DIR"), name), []byte(mode), 0o600); err != nil {
		t.Fatal(err)
	}
}

const ordersCtx = "arn:aws:eks:eu-west-1:111111111111:cluster/orders-eks"

func TestParseView(t *testing.T) {
	data, _ := os.ReadFile(filepath.Join("testdata", "kubeconfig.json"))
	v, err := ParseView(data)
	if err != nil {
		t.Fatal(err)
	}
	if v.Current != ordersCtx || len(v.Contexts) != 3 {
		t.Fatalf("view: %+v", v)
	}
	orders, _ := v.Find(ordersCtx)
	if !orders.Current || orders.Profile != "dev" || orders.EKSCluster != "orders-eks" || orders.Region != "eu-west-1" ||
		orders.Namespace != "shop" || orders.Server != "https://ABCD1234.gr7.eu-west-1.eks.amazonaws.com" {
		t.Errorf("orders: %+v", orders)
	}
	// AWS_PROFILE in the exec's env, --flag=value args.
	pay, _ := v.Find("prod-payments")
	if pay.Current || pay.Profile != "prod" || pay.EKSCluster != "payments-eks" || pay.Region != "us-east-1" || pay.User != "payments-user" {
		t.Errorf("payments: %+v", pay)
	}
	kind, _ := v.Find("kind-local")
	if kind.Profile != "" || kind.EKSCluster != "" || kind.Health.State != HealthUnknown {
		t.Errorf("kind: %+v", kind)
	}
	if _, err := ParseView([]byte("nope")); err == nil {
		t.Error("bad JSON parsed")
	}
}

func TestValidContext(t *testing.T) {
	for _, ok := range []string{ordersCtx, "kind-local", "me@cluster", "a_b.c"} {
		if err := ValidContext(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "-x", "a b", "a;b", "a'b", "a\nb", "a$b", strings.Repeat("a", 300)} {
		if ValidContext(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestConfigFileAndBackup(t *testing.T) {
	home := t.TempDir()
	if got := (Paths{Home: home}).ConfigFile(); got != filepath.Join(home, ".kube", "config") {
		t.Errorf("default: %s", got)
	}
	list := "~/a/config" + string(os.PathListSeparator) + "/b/config"
	if got := (Paths{Home: home, Env: list}).ConfigFile(); got != filepath.Join(home, "a", "config") {
		t.Errorf("first of $KUBECONFIG: %s", got)
	}
	file := filepath.Join(home, ".kube", "config")
	now := time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC)
	if b, err := Backup(file, now); err != nil || b != "" {
		t.Errorf("no file: %q %v", b, err)
	}
	os.MkdirAll(filepath.Dir(file), 0o755)
	os.WriteFile(file, []byte("v1"), 0o600)
	b1, err := Backup(file, now)
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".kube", "ferrybox", "backups", "config-20261220T100000Z"); filepath.Base(filepath.Dir(filepath.Dir(b1))) == "" || filepath.Base(b1) != filepath.Base(want) {
		t.Errorf("backup at %s, want like %s", b1, want)
	}
	if filepath.Dir(b1) != BackupDir(file) {
		t.Errorf("backup dir %s, want %s", filepath.Dir(b1), BackupDir(file))
	}
	b2, _ := Backup(file, now)
	if b2 == b1 || !strings.HasSuffix(b2, "-2") {
		t.Errorf("second backup in the same second: %s", b2)
	}
	if got, _ := os.ReadFile(b1); string(got) != "v1" {
		t.Errorf("backup holds %q", got)
	}
	if runtime.GOOS != "windows" {
		fi, _ := os.Stat(b1)
		di, _ := os.Stat(filepath.Dir(b1))
		if fi.Mode().Perm() != 0o600 || di.Mode().Perm() != 0o700 {
			t.Errorf("modes %v %v", fi.Mode(), di.Mode())
		}
	}
}

// waitChecked polls Contexts until no context is checking.
func waitChecked(t *testing.T, s *Service) View {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		v, err := s.Contexts(context.Background(), false)
		if err != nil {
			t.Fatal(err)
		}
		busy := false
		for _, c := range v.Contexts {
			busy = busy || c.Health.State == HealthChecking
		}
		if !busy {
			return v
		}
		if time.Now().After(deadline) {
			t.Fatalf("still checking: %+v", v)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestContextsHealth(t *testing.T) {
	s, log := fakeKube(t)
	setReady(t, "prod-payments", "expired")
	setReady(t, "kind-local", "fail")
	v, err := s.Contexts(context.Background(), false)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range v.Contexts {
		if c.Health.State != HealthChecking {
			t.Errorf("first answer: %s is %s", c.Name, c.Health.State)
		}
	}
	v = waitChecked(t, s)
	want := map[string]string{ordersCtx: HealthOK, "prod-payments": HealthSignedOut, "kind-local": HealthFailing}
	for _, c := range v.Contexts {
		if c.Health.State != want[c.Name] || c.Health.Checked.IsZero() {
			t.Errorf("%s: %+v", c.Name, c.Health)
		}
		if c.Health.State != HealthOK && c.Health.Error == "" {
			t.Errorf("%s: no error", c.Name)
		}
	}
	// Cached: asking again runs no check.
	before, _ := os.ReadFile(log)
	s.Contexts(context.Background(), false)
	after, _ := os.ReadFile(log)
	if n := strings.Count(string(after), "readyz") - strings.Count(string(before), "readyz"); n != 0 {
		t.Errorf("%d checks while cached", n)
	}
	// Stale after HealthTTL; recheck checks every one now.
	setReady(t, "kind-local", "ok")
	s.Contexts(context.Background(), true)
	v = waitChecked(t, s)
	if c, _ := v.Find("kind-local"); c.Health.State != HealthOK {
		t.Errorf("after recheck: %+v", c.Health)
	}
	logged, _ := os.ReadFile(log)
	if !strings.Contains(string(logged), "--context="+ordersCtx+" --request-timeout=1s get --raw=/readyz") {
		t.Errorf("readyz call:\n%s", logged)
	}
	if strings.Contains(string(logged), "--raw config") || strings.Contains(string(logged), "view --raw") {
		t.Error("config view with --raw")
	}
}

func TestBoundedChecks(t *testing.T) {
	s, _ := fakeKube(t)
	s.Workers = 1
	for _, c := range []string{ordersCtx, "prod-payments", "kind-local"} {
		setReady(t, c, "slow")
	}
	start := time.Now()
	s.Contexts(context.Background(), false)
	waitChecked(t, s)
	if d := time.Since(start); d < 2500*time.Millisecond {
		t.Errorf("3 slow checks with 1 worker took %s", d)
	}
}

func TestUseContextAndRoutes(t *testing.T) {
	s, _ := fakeKube(t)
	mux := http.NewServeMux()
	for _, r := range s.Routes() {
		mux.Handle(r.Pattern, r.Handler)
	}
	do := func(method, path, body string) (int, map[string]any) {
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, httptest.NewRequest(method, path, bytes.NewBufferString(body)))
		var out map[string]any
		json.Unmarshal(rec.Body.Bytes(), &out)
		return rec.Code, out
	}
	code, out := do("GET", "/v1/kube/contexts", "")
	if code != 200 || out["current"] != ordersCtx || out["kubectl"] != true || len(out["contexts"].([]any)) != 3 || out["file"] != s.Paths.Env {
		t.Fatalf("contexts: %d %v", code, out)
	}
	if code, out = do("POST", "/v1/kube/current", `{"context":"prod-payments"}`); code != 200 || out["current"] != "prod-payments" {
		t.Fatalf("use: %d %v", code, out)
	}
	v, _ := s.View(context.Background(), false)
	if v.Current != "prod-payments" {
		t.Errorf("current after use: %s", v.Current)
	}
	if code, _ = do("POST", "/v1/kube/current", `{"context":"nope"}`); code != 404 {
		t.Errorf("unknown context: %d", code)
	}
	if code, _ = do("POST", "/v1/kube/current", `{"context":"-bad"}`); code != 400 {
		t.Errorf("bad name: %d", code)
	}
	if code, _ = do("POST", "/v1/kube/current", `{"context":"x","more":1}`); code != 400 {
		t.Errorf("unknown field: %d", code)
	}
	// No kubectl.
	s.KubectlPath = func() string { return "" }
	if code, out = do("GET", "/v1/kube/contexts", ""); code != 200 || out["kubectl"] != false || out["install"] != Install || len(out["contexts"].([]any)) != 0 {
		t.Errorf("no kubectl: %d %v", code, out)
	}
	if code, _ = do("POST", "/v1/kube/current", `{"context":"kind-local"}`); code != 503 {
		t.Errorf("use without kubectl: %d", code)
	}
}

func TestRemoveContext(t *testing.T) {
	s, logFile := fakeKube(t)
	now := time.Date(2026, 12, 18, 9, 0, 0, 0, time.UTC)
	s.Now = func() time.Time { return now }
	// A second context on the payments cluster, with its own user: that
	// cluster stays while either context is there.
	cfg := s.Paths.Env
	data, _ := os.ReadFile(cfg)
	data = bytes.Replace(data, []byte(`    {"name": "prod-payments", "context"`),
		[]byte(`    {"name": "prod-ro", "context": {"cluster": "payments", "user": "kind-local"}},`+"\n"+`    {"name": "prod-payments", "context"`), 1)
	if err := os.WriteFile(cfg, data, 0o600); err != nil {
		t.Fatal(err)
	}
	mux := http.NewServeMux()
	for _, r := range s.Routes() {
		mux.Handle(r.Pattern, r.Handler)
	}
	del := func(name, token string, out any) int {
		t.Helper()
		rec := httptest.NewRecorder()
		path := "/v1/kube/contexts/" + url.PathEscape(name)
		if token != "" {
			path += "?confirm=" + token
		}
		mux.ServeHTTP(rec, httptest.NewRequest("DELETE", path, nil))
		if out != nil {
			if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
				t.Fatalf("%s: %v: %s", name, err, rec.Body)
			}
		}
		return rec.Code
	}
	if code := del("nope", "", nil); code != 404 {
		t.Errorf("unknown: %d", code)
	}
	if code := del("-bad", "", nil); code != 400 {
		t.Errorf("bad name: %d", code)
	}

	// The first request changes nothing and says what goes.
	var ask RemoveConfirm
	if code := del(ordersCtx, "", &ask); code != 409 || ask.Confirm == "" || ask.Cluster != ordersCtx || ask.User != ordersCtx || !ask.Current || ask.File != cfg {
		t.Fatalf("ask: %d %+v", code, ask)
	}
	if got, _ := os.ReadFile(cfg); !bytes.Equal(got, data) {
		t.Fatal("the question changed the file")
	}
	// Its token is for that context only.
	if code := del("prod-payments", ask.Confirm, nil); code != 409 {
		t.Errorf("another context's token: %d", code)
	}
	del(ordersCtx, "", &ask)
	var res RemoveResult
	if code := del(ordersCtx, ask.Confirm, &res); code != 200 || res.Backup == "" {
		t.Fatalf("remove: %d %+v", code, res)
	}
	if got, _ := os.ReadFile(res.Backup); !bytes.Equal(got, data) {
		t.Error("the backup is not the file from before")
	}
	v, err := s.View(context.Background(), true)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok := v.Find(ordersCtx); ok || v.Current != "" || len(v.Contexts) != 3 {
		t.Errorf("after: %+v", v)
	}
	if code := del(ordersCtx, ask.Confirm, nil); code != 404 {
		t.Errorf("again: %d", code)
	}

	// A cluster another context uses stays; so does a user.
	ask = RemoveConfirm{}
	del("prod-ro", "", &ask)
	if ask.Cluster != "" || ask.User != "" || ask.Current {
		t.Errorf("shared parts: %+v", ask)
	}
	// What was shown changed since: the token does not cover it.
	if err := s.UseContext(context.Background(), "prod-ro"); err != nil {
		t.Fatal(err)
	}
	if code := del("prod-ro", ask.Confirm, nil); code != 409 {
		t.Errorf("it became current since: %d", code)
	}
	calls, _ := os.ReadFile(logFile)
	if n := strings.Count(string(calls), "config delete-"); n != 3 {
		t.Errorf("%d delete calls:\n%s", n, calls)
	}
}
