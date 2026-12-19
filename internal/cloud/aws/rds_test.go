package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
)

func rdsCLI(t *testing.T) (*CLI, string) {
	t.Helper()
	p := sessionsHome(t)
	cli, log := fakeAWS(t, p)
	t.Setenv("FAKE_RDS", filepath.Join(t.TempDir(), "rds"))
	return cli, log
}

func TestDatabases(t *testing.T) {
	cli, log := rdsCLI(t)
	dbs, err := cli.Databases(context.Background(), "dev", "")
	if err != nil {
		t.Fatal(err)
	}
	var ids []string
	for _, d := range dbs {
		ids = append(ids, d.Kind+":"+d.ID)
	}
	if got := strings.Join(ids, " "); got != "cluster:billing-aurora cluster:docs instance:billing-aurora-1 instance:new-db instance:orders-pg" {
		t.Errorf("order: %s", got)
	}
	cl, _ := FindDatabase(dbs, "billing-aurora")
	if cl.VPC != "vpc-0ddd3333eeee4444f" || cl.Port != 3306 || !cl.IAMAuth || cl.Reader == "" || cl.Region() != "eu-west-1" || cl.DBName != "billing" {
		t.Errorf("cluster: %+v", cl)
	}
	pg, _ := FindDatabase(dbs, "ORDERS-PG")
	if pg.Host != "orders-pg.c1a2b3c4d5e6.eu-west-1.rds.amazonaws.com" || pg.Port != 5432 || pg.MasterUser != "postgres" || pg.VPC != "vpc-0aaa1111bbbb2222c" || pg.EngineVersion != "16.4" {
		t.Errorf("orders-pg: %+v", pg)
	}
	if m, _ := FindDatabase(dbs, "billing-aurora-1"); m.Cluster != "billing-aurora" {
		t.Errorf("member: %+v", m)
	}
	if n, _ := FindDatabase(dbs, "new-db"); n.Host != "" {
		t.Errorf("creating: %+v", n)
	}
	for _, d := range dbs {
		if d.IAMToken != (d.ID != "docs") {
			t.Errorf("%s (%s): IAMToken %v", d.ID, d.Engine, d.IAMToken)
		}
	}
	// DocumentDB is listed, has its region and port, and gets no token.
	docs, _ := FindDatabase(dbs, "docs")
	if docs.Engine != "docdb" || docs.Port != 27017 || docs.Region() != "eu-west-1" {
		t.Errorf("docs: %+v", docs)
	}
	if _, err := MakeToken(context.Background(), cli, "dev", docs, ""); !errors.Is(err, ErrNoIAMToken) || !strings.Contains(err.Error(), "DocumentDB") {
		t.Errorf("token for DocumentDB: %v", err)
	}
	for engine, want := range map[string]bool{"postgres": true, "aurora-mysql": true, "docdb": false, "neptune": false, "DocDB": false} {
		if ok, _ := TokenEngine(engine); ok != want {
			t.Errorf("TokenEngine(%s) = %v", engine, ok)
		}
	}
	if _, err := cli.Databases(context.Background(), "dev", "eu-west-2"); err != nil {
		t.Fatal(err)
	}
	logged, _ := os.ReadFile(log)
	if !strings.Contains(string(logged), "rds describe-db-instances --profile dev --output json --no-cli-pager\n") ||
		!strings.Contains(string(logged), "rds describe-db-clusters --profile dev --output json --no-cli-pager --region eu-west-2") {
		t.Errorf("aws runs:\n%s", logged)
	}

	os.WriteFile(os.Getenv("FAKE_RDS"), []byte("expired"), 0o600)
	if _, err := cli.Databases(context.Background(), "dev", ""); !errors.Is(err, ErrSignedOut) {
		t.Errorf("expired: %v", err)
	}
	for _, bad := range [][2]string{{"-dev", ""}, {"dev", "--debug"}, {"dev", "eu west 1"}} {
		if _, err := cli.Databases(context.Background(), bad[0], bad[1]); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestSSMInstancesAndPick(t *testing.T) {
	cli, log := rdsCLI(t)
	ins, err := cli.SSMInstances(context.Background(), "dev", "", "vpc-0ddd3333eeee4444f")
	if err != nil {
		t.Fatal(err)
	}
	// Offline agents and hybrid nodes are left out; the database's VPC first.
	if len(ins) != 2 || ins[0].ID != "i-0fedcba9876543210" || !ins[0].SameVPC || ins[1].Name != "bastion-a" || ins[1].SameVPC || ins[0].Platform != "Ubuntu" {
		t.Errorf("instances: %+v", ins)
	}
	logged, _ := os.ReadFile(log)
	if !strings.Contains(string(logged), "ec2 describe-instances --filters Name=instance-id,Values=i-0123456789abcdef0,i-0fedcba9876543210 Name=instance-state-name,Values=running --profile dev") {
		t.Errorf("aws runs:\n%s", logged)
	}

	d := Database{ID: "orders-pg", VPC: "vpc-0aaa1111bbbb2222c", Host: "orders-pg.x.eu-west-1.rds.amazonaws.com", Port: 5432}
	ins, _ = cli.SSMInstances(context.Background(), "dev", "", d.VPC)
	if got, err := PickTunnel(d, ins, ""); err != nil || got.ID != "i-0123456789abcdef0" {
		t.Errorf("pick: %+v %v", got, err)
	}
	if got, err := PickTunnel(d, ins, "i-0fedcba9876543210"); err != nil || got.ID != "i-0fedcba9876543210" {
		t.Errorf("via: %+v %v", got, err)
	}
	if _, err := PickTunnel(d, ins, "i-0aaaaaaaaaaaaaaaa"); err == nil {
		t.Error("an offline instance picked")
	}
	if _, err := PickTunnel(Database{ID: "x", VPC: "vpc-other"}, ins, ""); err == nil || !strings.Contains(err.Error(), "-via") {
		t.Errorf("no instance in the VPC: %v", err)
	}
	two := []Instance{{ID: "i-1", SameVPC: true}, {ID: "i-2", SameVPC: true}}
	if _, err := PickTunnel(d, two, ""); err == nil {
		t.Error("two in the VPC: picked one")
	}
	if spec, err := TunnelSpec(d, 0); err != nil || spec != "5432:orders-pg.x.eu-west-1.rds.amazonaws.com:5432" {
		t.Errorf("spec %q %v", spec, err)
	}
	if spec, _ := TunnelSpec(d, 15432); spec != "15432:orders-pg.x.eu-west-1.rds.amazonaws.com:5432" {
		t.Errorf("spec %q", spec)
	}
	if _, err := TunnelSpec(Database{ID: "new", Status: "creating"}, 0); err == nil {
		t.Error("no endpoint")
	}
}

func TestDBAuthToken(t *testing.T) {
	cli, log := rdsCLI(t)
	d := Database{ID: "orders-pg", Host: "orders-pg.c1a2b3c4d5e6.eu-central-1.rds.amazonaws.com", Port: 5432, MasterUser: "postgres", IAMAuth: true}
	tok, err := cli.DBAuthToken(context.Background(), "dev", d, "app_user")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(tok.Reveal(), d.Host+":5432/?Action=connect&DBUser=app_user") || !strings.Contains(tok.Reveal(), "eu-central-1") {
		t.Errorf("token %q", tok.Reveal())
	}
	// It does not print, log or marshal.
	b, _ := json.Marshal(map[string]any{"t": tok})
	if s := fmt.Sprintf("%v %+v %#v %s", tok, tok, tok, b); strings.Contains(s, fakeToken()) || strings.Contains(s, "X-Amz") {
		t.Errorf("token prints: %s", s)
	}
	logged, _ := os.ReadFile(log)
	if strings.Contains(string(logged), fakeToken()) || !strings.Contains(string(logged), "--region eu-central-1") {
		t.Errorf("aws runs:\n%s", logged)
	}
	for _, user := range []string{"", "-x", "a b", "x;y"} {
		if _, err := cli.DBAuthToken(context.Background(), "dev", d, user); err == nil {
			t.Errorf("user %q accepted", user)
		}
	}
	if _, err := cli.DBAuthToken(context.Background(), "dev", Database{ID: "new", Status: "creating"}, "u"); err == nil {
		t.Error("no endpoint")
	}

	resp, err := MakeToken(context.Background(), cli, "dev", Database{ID: "b", Host: "b.cluster-x.eu-west-1.rds.amazonaws.com", Port: 3306, MasterUser: "admin"}, "")
	if err != nil || resp.User != "admin" || resp.ExpiresIn != 900 || !strings.Contains(resp.Warning, "IAM database authentication is off") {
		t.Errorf("make: %+v %v", resp, err)
	}
	if _, err := MakeToken(context.Background(), cli, "dev", Database{ID: "b", Host: "h", Port: 1}, ""); err == nil {
		t.Error("no user")
	}
}

func TestValidDB(t *testing.T) {
	for id, ok := range map[string]bool{"orders-pg": true, "a": true, "1db": false, "a--b": false, "a-": false, "a_b": false, strings.Repeat("a", 64): false} {
		if (ValidDBID(id) == nil) != ok {
			t.Errorf("id %q: %v", id, ValidDBID(id))
		}
	}
	for r, ok := range map[string]bool{"": true, "eu-west-1": true, "us-gov-west-1": true, "cn-north-1": true, "EU-west-1": false, "--region": false} {
		if (ValidRegion(r) == nil) != ok {
			t.Errorf("region %q", r)
		}
	}
	if endpointRegion("x.cluster-ro-abc.ap-southeast-2.rds.amazonaws.com") != "ap-southeast-2" || endpointRegion("db.example.com") != "" {
		t.Error("endpoint region")
	}
}

func TestDatabasesService(t *testing.T) {
	cli, log := rdsCLI(t)
	clk := &clock{now: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
	s := &Databases{Paths: cli.Paths, AWSPath: cli.Path, Now: clk.Now}
	calls := func(what string) int {
		b, _ := os.ReadFile(log)
		return strings.Count(string(b), what)
	}
	ctx := context.Background()

	// Many asking at once: one aws call.
	os.WriteFile(os.Getenv("FAKE_RDS"), []byte("slow"), 0o600)
	var wg sync.WaitGroup
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, err := s.List(ctx, "dev", "", false); err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	if n := calls("describe-db-instances"); n != 1 {
		t.Errorf("concurrent: %d calls", n)
	}
	os.WriteFile(os.Getenv("FAKE_RDS"), []byte("ok"), 0o600)
	s.List(ctx, "dev", "", false)
	s.List(ctx, "dev", "", true) // within MinAgain
	if n := calls("describe-db-instances"); n != 1 {
		t.Errorf("cached: %d calls", n)
	}
	clk.set(clk.Now().Add(20 * time.Second))
	s.List(ctx, "dev", "", true)
	if n := calls("describe-db-instances"); n != 2 {
		t.Errorf("refresh: %d calls", n)
	}
	clk.set(clk.Now().Add(2 * time.Minute))
	s.List(ctx, "dev", "", false)
	if n := calls("describe-db-instances"); n != 3 {
		t.Errorf("after the TTL: %d calls", n)
	}
	// A caller that gives up does not cancel the call for the others.
	clk.set(clk.Now().Add(2 * time.Minute))
	os.WriteFile(os.Getenv("FAKE_RDS"), []byte("slow"), 0o600)
	short, cancel := context.WithTimeout(ctx, 100*time.Millisecond)
	if _, err := s.List(short, "dev", "", false); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("gave up: %v", err)
	}
	cancel()
	if dbs, err := s.List(ctx, "dev", "", false); err != nil || len(dbs) != 5 || calls("describe-db-instances") != 4 {
		t.Errorf("after one gave up: %d %v, %d calls", len(dbs), err, calls("describe-db-instances"))
	}

	// Routes: lists on HTTP, the token on the socket only, for good (lead
	// decision 2026-12-19: the browser never gets a token).
	tokenRoute := false
	for _, r := range s.Routes() {
		if want := strings.Contains(r.Pattern, "/token"); r.SocketOnly != want {
			t.Errorf("%s: SocketOnly %v", r.Pattern, r.SocketOnly)
		}
		tokenRoute = tokenRoute || r.Pattern == "POST /v1/aws/databases/{id}/token"
	}
	if !tokenRoute {
		t.Error("no POST /v1/aws/databases/{id}/token route")
	}
	rec := httptest.NewRecorder()
	api.NewHTTPHandler(nil, s.Routes()...).ServeHTTP(rec, httptest.NewRequest("POST", "/v1/aws/databases/orders-pg/token", strings.NewReader(`{"profile":"dev"}`)))
	if rec.Code != http.StatusNotFound {
		t.Errorf("token route over HTTP: %d, want 404", rec.Code)
	}
	os.WriteFile(os.Getenv("FAKE_RDS"), []byte("ok"), 0o600)
	mux := http.NewServeMux()
	for _, r := range s.Routes() {
		mux.Handle(r.Pattern, r.Handler)
	}
	srv := httptest.NewServer(mux)
	defer srv.Close()
	do := func(method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, srv.URL+path, strings.NewReader(body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, strings.NewReplacer(" ", "", "\n", "").Replace(string(b))
	}
	if code, body := do("GET", "/v1/aws/databases?profile=dev", ""); code != 200 || !strings.Contains(body, `"id":"orders-pg"`) || strings.Contains(body, fakeToken()) {
		t.Errorf("list: %d %s", code, body)
	}
	if code, _ := do("GET", "/v1/aws/databases?profile=-x", ""); code != 400 {
		t.Errorf("bad profile: %d", code)
	}
	if code, body := do("GET", "/v1/aws/databases/orders-pg/tunnels?profile=dev", ""); code != 200 || !strings.Contains(body, `"id":"i-0123456789abcdef0","name":"bastion-a"`) || !strings.Contains(body, `"same_vpc":true`) {
		t.Errorf("tunnels: %d %s", code, body)
	}
	if code, _ := do("GET", "/v1/aws/databases/nope/tunnels?profile=dev", ""); code != 404 {
		t.Errorf("unknown db: %d", code)
	}
	code, body := do("POST", "/v1/aws/databases/orders-pg/token", `{"profile":"dev","user":"app_user"}`)
	var tr TokenResponse
	json.Unmarshal([]byte(body), &tr)
	if code != 200 || !strings.HasPrefix(tr.Token, "orders-pg.c1a2b3c4d5e6.eu-west-1.rds.amazonaws.com:5432/?Action=connect&DBUser=app_user&") || tr.ExpiresIn != 900 || tr.User != "app_user" {
		t.Errorf("token: %d %s", code, body)
	}
	if code, _ := do("POST", "/v1/aws/databases/orders-pg/token", `{"profile":"dev","user":"a b"}`); code != 400 {
		t.Errorf("bad user: %d", code)
	}
	if code, body := do("POST", "/v1/aws/databases/docs/token", `{"profile":"dev"}`); code != 400 || !strings.Contains(body, "DocumentDB") {
		t.Errorf("DocumentDB token: %d %s", code, body)
	}
	clk.set(clk.Now().Add(time.Hour))
	os.WriteFile(os.Getenv("FAKE_RDS"), []byte("expired"), 0o600)
	if code, body := do("GET", "/v1/aws/databases?profile=dev", ""); code != 409 || !strings.Contains(body, `"code":"aws_signed_out"`) || strings.Contains(body, fakeToken()) {
		t.Errorf("expired: %d %s", code, body)
	}
	// The tunnels answer names the region forwards must run in.
	os.WriteFile(os.Getenv("FAKE_RDS"), []byte("ok"), 0o600)
	clk.set(clk.Now().Add(time.Hour))
	if code, body := do("GET", "/v1/aws/databases/orders-pg/tunnels?profile=dev", ""); code != 200 || !strings.Contains(body, `"region":"eu-west-1"`) {
		t.Errorf("tunnels region: %d %s", code, body)
	}
}

// TestDatabasesCache: waiters get the answer they waited for, errors are
// kept for MinAgain, and the cache is bounded.
func TestDatabasesCache(t *testing.T) {
	clk := &clock{now: time.Date(2026, 12, 19, 12, 0, 0, 0, time.UTC)}
	s := &Databases{Now: clk.Now}
	var calls atomic.Int32
	release := make(chan struct{})
	fail := func(ctx context.Context, a *answer) {
		calls.Add(1)
		<-release
		a.err = ErrSignedOut
	}
	ctx := context.Background()
	var wg sync.WaitGroup
	errs := make(chan error, 5)
	for range 5 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, err := s.get(ctx, "k", false, fail)
			errs <- err
		}()
	}
	for s.running("k") == false {
		time.Sleep(time.Millisecond)
	}
	time.Sleep(20 * time.Millisecond) // the others are waiting
	close(release)
	wg.Wait()
	close(errs)
	for err := range errs {
		if !errors.Is(err, ErrSignedOut) {
			t.Errorf("waiter: %v", err)
		}
	}
	if n := calls.Load(); n != 1 {
		t.Errorf("signed out, 5 at once: %d aws calls", n)
	}
	// The error is kept for MinAgain, then asked again.
	if _, err := s.get(ctx, "k", false, fail); !errors.Is(err, ErrSignedOut) || calls.Load() != 1 {
		t.Errorf("cached error: %v, %d calls", err, calls.Load())
	}
	clk.set(clk.Now().Add(DefaultListMinAgain))
	if _, err := s.get(ctx, "k", false, fail); !errors.Is(err, ErrSignedOut) || calls.Load() != 2 {
		t.Errorf("after MinAgain: %v, %d calls", err, calls.Load())
	}
	// Bounded: many keys keep at most maxAnswers entries.
	ok := func(ctx context.Context, a *answer) {}
	for i := range maxAnswers * 2 {
		clk.set(clk.Now().Add(time.Millisecond))
		s.get(ctx, fmt.Sprint("p", i), false, ok)
	}
	s.mu.Lock()
	n := len(s.answers)
	s.mu.Unlock()
	if n > maxAnswers {
		t.Errorf("cache holds %d answers, want at most %d", n, maxAnswers)
	}
}
