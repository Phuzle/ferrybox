package sshm

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/notify"
)

const eksContext = "arn:aws:eks:eu-west-1:111111111111:cluster/orders-eks"

func TestParseKubectlForward(t *testing.T) {
	f, err := ParseKubectlForward(eksContext, "shop", "service/web", "8080:80")
	if err != nil {
		t.Fatal(err)
	}
	if f.Via != ViaKubectl || f.Kind != "L" || f.Resource != "svc/web" || f.BindPort != 8080 || f.TargetPort != 80 || f.Host != eksContext {
		t.Errorf("forward %+v", f)
	}
	if got := f.String(); got != "-L 8080:80 to svc/web in shop via kubectl" {
		t.Errorf("String: %s", got)
	}
	want := []string{"port-forward", "--context=" + eksContext, "--namespace=shop", "svc/web", "8080:80"}
	if got := kubectlArgs(f); !slices.Equal(got, want) {
		t.Errorf("args %q", got)
	}
	g, err := ParseKubectlForward("kind-local", "", "pod/api-0", "127.0.0.1:9000:9000")
	if err != nil {
		t.Fatal(err)
	}
	if got := kubectlArgs(g); !slices.Equal(got, []string{"port-forward", "--context=kind-local", "--address=127.0.0.1", "pod/api-0", "9000:9000"}) {
		t.Errorf("args %q", got)
	}
	for _, bad := range [][4]string{
		{"-ctx", "", "svc/web", "8080:80"},
		{"a b", "", "svc/web", "8080:80"},
		{"c", "Shop", "svc/web", "8080:80"},
		{"c", "", "deploy/web", "8080:80"},
		{"c", "", "svc/Web", "8080:80"},
		{"c", "", "web", "8080:80"},
		{"c", "", "svc/web", "8080"},
		{"c", "", "svc/web", "8080:0"},
		{"c", "", "svc/web", "0.0.0.0:8080:80"},
		{"c", "", "svc/web", "8080:x:80"},
	} {
		if _, err := ParseKubectlForward(bad[0], bad[1], bad[2], bad[3]); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	// Through the request: kind L only; namespace and resource only for kubectl.
	r, err := AddForwardRequest{Via: ViaKubectl, Host: eksContext, Namespace: "shop", Resource: "svc/web", Spec: "8080:80"}.Parse()
	if err != nil || r != (Forward{Host: eksContext, Kind: "L", Via: ViaKubectl, Namespace: "shop", Resource: "svc/web", BindPort: 8080, TargetPort: 80, Enabled: true}) {
		t.Errorf("request: %+v %v", r, err)
	}
	for _, bad := range []AddForwardRequest{
		{Via: ViaKubectl, Kind: "R", Host: "c", Resource: "svc/web", Spec: "8080:80"},
		{Via: ViaKubectl, Host: "c", Resource: "svc/web", Spec: "8080:80", Instance: "i-0123456789abcdef0"},
		{Host: "web", Kind: "L", Spec: "8080:localhost:80", Resource: "svc/web"},
		{Via: ViaSSM, Host: "dev", Instance: "i-0123456789abcdef0", Spec: "8080:db:5432", Namespace: "x"},
		{Via: "k8s", Host: "c", Spec: "8080:80"},
	} {
		if _, err := bad.Parse(); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
	if err := dashboardForward(r); err != nil {
		t.Errorf("dashboard refuses a kubectl forward: %v", err)
	}
}

func TestKubectlForwardStore(t *testing.T) {
	path := filepath.Join(t.TempDir(), "x.db")
	ctx := context.Background()
	// A database from before kubectl forwards, with an SSM forward and its log.
	old := db.NewRegistry()
	old.Register(ForwardsDomain, forwardMigrations[:5]...)
	d, err := db.OpenFile(ctx, path, old)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.ExecContext(ctx, `INSERT INTO ssh_forwards (host, kind, bind_port, target_host, target_port, created_at, via, instance)
		VALUES ('dev', 'L', 15432, 'db.internal', 5432, '2026-01-01T00:00:00Z', 'ssm', 'i-0123456789abcdef0')`); err != nil {
		t.Fatal(err)
	}
	if _, err := d.DB.ExecContext(ctx, `INSERT INTO ssh_forward_log (forward_id, at, stream, text) VALUES (1, '2026-01-01T00:00:00.000Z', 'ferrybox', 'hello')`); err != nil {
		t.Fatal(err)
	}
	d.Close()

	r := db.NewRegistry()
	RegisterForwardMigrations(r)
	d, err = db.OpenFile(ctx, path, r)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	st := NewForwardStore(d.DB)
	got, err := st.Get(ctx, 1)
	if err != nil || got.Via != ViaSSM || got.Instance != "i-0123456789abcdef0" || got.Host != "dev" {
		t.Fatalf("SSM forward after the migration: %+v %v", got, err)
	}
	if lg, _ := st.Log(ctx, 1, 0, 10); len(lg.Lines) != 1 {
		t.Errorf("log after the migration: %+v", lg)
	}
	f, _ := ParseKubectlForward(eksContext, "shop", "svc/web", "8080:80")
	saved, err := st.Add(ctx, f)
	if err != nil {
		t.Fatal(err)
	}
	back, _ := st.Get(ctx, saved.ID)
	if back.Via != ViaKubectl || back.Namespace != "shop" || back.Resource != "svc/web" || back.Host != eksContext || back.TargetHost != "" {
		t.Errorf("read back %+v", back)
	}
	// The same local port as another forward conflicts.
	o, _ := ParseForward("web", "L", "8080:localhost:80")
	if _, err := st.Add(ctx, o); !errors.Is(err, ErrForwardConflict) {
		t.Errorf("conflict: %v", err)
	}
	if _, err := st.SetProfile(ctx, saved.ID, "dev"); err == nil {
		t.Error("a profile set on a kubectl forward")
	}
	if _, err := d.DB.ExecContext(ctx, `UPDATE ssh_forwards SET via = 'k8s'`); err == nil {
		t.Error("via k8s stored")
	}
}

// kubeSetup is a Forwards whose kubectl is the fake one, with orders-eks's
// context getting credentials from profile dev.
func kubeSetup(t *testing.T) (*Forwards, string, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fakes")
	}
	kubectl, _ := filepath.Abs(filepath.Join("..", "kube", "testdata", "fake-kubectl.sh"))
	log := filepath.Join(t.TempDir(), "kubectl.log")
	pf := filepath.Join(t.TempDir(), "pf")
	t.Setenv("FAKE_LOG", log)
	t.Setenv("FAKE_PF", pf)
	svc := &Forwards{
		SSH:        "/nonexistent/ssh",
		Kubectl:    func() string { return kubectl },
		MinBackoff: 50 * time.Millisecond, MaxBackoff: 200 * time.Millisecond,
		Network: func() string { return "" },
		KubeContext: func(name string) (KubeInfo, bool) {
			if name == eksContext {
				return KubeInfo{Profile: "dev", Cluster: "orders-eks", Region: "eu-west-1"}, true
			}
			return KubeInfo{}, false
		},
	}
	return svc, log, pf
}

func TestKubectlForwardRuns(t *testing.T) {
	svc, log, pf := kubeSetup(t)
	// Only a sign-in starts a forward waiting for one again here.
	svc.MinBackoff, svc.MaxBackoff = time.Hour, time.Hour
	c := forwardsDaemon(t, svc)
	ctx := context.Background()

	port := freePort(t)
	var added AddForwardResponse
	req := AddForwardRequest{Via: ViaKubectl, Host: eksContext, Namespace: "shop", Resource: "svc/web", Spec: fmt.Sprintf("%d:80", port)}
	if err := c.Do(ctx, http.MethodPost, "/v1/forwards", req, &added); err != nil {
		t.Fatal(err)
	}
	id := added.Forward.ID
	st := waitFor(t, svc, id, "connected", func(f ForwardStatus) bool { return f.State == StateConnected })
	if st.AWSProfile != "dev" || st.KubeCluster != "orders-eks" || st.Resource != "svc/web" {
		t.Errorf("status %+v", st)
	}
	logged, _ := os.ReadFile(log)
	if !strings.Contains(string(logged), fmt.Sprintf("port-forward --context=%s --namespace=shop svc/web %d:80", eksContext, port)) {
		t.Errorf("kubectl runs:\n%s", logged)
	}
	var lg LogResponse
	deadline := time.Now().Add(5 * time.Second)
	for {
		lg, _ = svc.store.Log(ctx, id, 0, 50)
		var lines []string
		for _, l := range lg.Lines {
			lines = append(lines, l.Text)
		}
		all := strings.Join(lines, "\n")
		if strings.Contains(all, "Forwarding from 127.0.0.1:") && strings.Contains(all, "kubeconfig context "+eksContext+" (AWS profile dev)") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("log:\n%s", all)
		}
		time.Sleep(20 * time.Millisecond)
	}
	hist, _ := svc.store.History(ctx, id, 10)
	if len(hist) == 0 || hist[len(hist)-1].Event != HistStarting || hist[len(hist)-1].Profile != "dev" {
		t.Errorf("history: %+v", hist)
	}
	// Activity names it and links its cluster.
	for _, it := range svc.Activity() {
		if it.Ref == fmt.Sprint(id) && (it.Title != "Port-forward to svc/web on orders-eks" || it.Link != "/aws/clusters/orders-eks?profile=dev") {
			t.Errorf("activity: %+v", it)
		}
	}
	var sw ForwardStatus
	if err := c.Do(ctx, http.MethodPost, fmt.Sprintf("/v1/forwards/%d/off", id), nil, &sw); err != nil {
		t.Fatal(err)
	}
	if sw.State != StateOff {
		t.Errorf("off: %s", sw.State)
	}

	// The AWS sign-in its context needs is gone: needs-aws-sign-in, retried;
	// a sign-in of its profile starts it at once.
	os.WriteFile(pf, []byte("expired"), 0o600)
	req.Spec = fmt.Sprintf("%d:80", freePort(t))
	if err := c.Do(ctx, http.MethodPost, "/v1/forwards", req, &added); err != nil {
		t.Fatal(err)
	}
	id = added.Forward.ID
	st = waitFor(t, svc, id, "needs sign-in", func(f ForwardStatus) bool { return f.State == StateNeedsAWSSignIn })
	if !strings.Contains(st.LastError, "SSO Token") {
		t.Errorf("last error %q", st.LastError)
	}
	os.WriteFile(pf, []byte("ok"), 0o600)
	svc.AWSSignedIn([]string{"dev"})
	// (backoff is an hour: only the kick can have started it)
	waitFor(t, svc, id, "connected after the sign-in", func(f ForwardStatus) bool { return f.State == StateConnected })
}

func TestKubectlForwardNeedsTool(t *testing.T) {
	svc, log, _ := kubeSetup(t)
	svc.Kubectl = func() string { return "" }
	c := forwardsDaemon(t, svc)
	var added AddForwardResponse
	req := AddForwardRequest{Via: ViaKubectl, Host: "kind-local", Resource: "pod/api-0", Spec: fmt.Sprintf("%d:9000", freePort(t))}
	if err := c.Do(context.Background(), http.MethodPost, "/v1/forwards", req, &added); err != nil {
		t.Fatal(err)
	}
	st := waitFor(t, svc, added.Forward.ID, "needs-tool", func(f ForwardStatus) bool { return f.State == StateNeedsTool })
	if st.NeedsTool != Kubectl || st.Install != KubectlInstall || st.AWSProfile != "" {
		t.Errorf("status %+v", st)
	}
	if b, _ := os.ReadFile(log); strings.Contains(string(b), "port-forward") {
		t.Error("kubectl ran while missing")
	}
}

func TestKubectlSignedInAndLink(t *testing.T) {
	mk := func(id int64, host, profile, state string) *runner {
		r := newRunner(Forward{ID: id, Via: ViaKubectl, Host: host})
		r.st.State, r.st.AWSProfile = state, profile
		return r
	}
	s := &Forwards{runners: map[int64]*runner{
		1: mk(1, eksContext, "dev", StateNeedsAWSSignIn),
		2: mk(2, "kind-local", "", StateNeedsAWSSignIn), // no AWS profile
		3: mk(3, "prod-ctx", "prod", StateNeedsAWSSignIn),
	}}
	s.AWSSignedIn([]string{"dev"})
	for id, want := range map[int64]bool{1: true, 2: false, 3: false} {
		if got := len(s.runners[id].kickc) == 1; got != want {
			t.Errorf("forward %d kicked: %v", id, got)
		}
	}
	for info, want := range map[KubeInfo]string{
		{Profile: "dev", Cluster: "orders-eks"}: "/aws/clusters/orders-eks?profile=dev",
		{Profile: "my dev", Cluster: "a_b"}:     "/aws/clusters/a_b?profile=my+dev",
		{Cluster: "orders-eks"}:                 "/aws/clusters",
	} {
		if got := kubeLink(info); got != want {
			t.Errorf("kubeLink(%+v) = %q, want %q", info, got, want)
		}
		if notify.Page(notify.Event{Kind: notify.ForwardDropped, Link: want}) != want {
			t.Errorf("notify.Page does not know %s", want)
		}
	}
	if got := shortContext(eksContext); got != "orders-eks" {
		t.Errorf("shortContext: %s", got)
	}
	if !errors.Is(kubectlError(errors.New("x: Error loading SSO Token: gone")), ErrNeedsAWSSignIn) || errors.Is(kubectlError(errors.New("not found")), ErrNeedsAWSSignIn) {
		t.Error("kubectlError")
	}
}
