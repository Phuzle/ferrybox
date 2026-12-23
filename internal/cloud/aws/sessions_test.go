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
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/history/historytest"
	"github.com/Phuzle/ferrybox/internal/notify"
)

const sessionsConfig = `[sso-session corp]
sso_start_url = https://corp.awsapps.com/start
sso_region = eu-west-1

[profile dev]
sso_session = corp
sso_account_id = 111111111111
sso_role_name = Admin

[profile ops]
sso_session = corp
sso_account_id = 222222222222
sso_role_name = ReadOnly

[profile legacy]
sso_start_url = https://x.awsapps.com/start
sso_region = eu-west-1
sso_account_id = 111111111111
sso_role_name = Admin

[profile plain]
region = eu-west-1
`

func sessionsHome(t *testing.T) Paths {
	t.Helper()
	p := Paths{Home: t.TempDir()}
	os.MkdirAll(filepath.Join(p.Home, ".aws"), 0o700)
	if err := os.WriteFile(p.ConfigPath(), []byte(sessionsConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRoleCachePath(t *testing.T) {
	p := sessionsHome(t)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	// The names botocore gives them: sha1 of Python's
	// json.dumps(args, sort_keys=True, separators=(",", ":")).
	for name, want := range map[string]string{
		"dev":    "d7467b2ce0aaa46d5fc3753e3bbaaf372cba5c68.json",
		"legacy": "7b9e57193522b688423bcdee498626b85bce7ca1.json",
		"plain":  "",
	} {
		prof, _ := c.Profile(name)
		if got := filepath.Base(p.RoleCachePath(prof)); want != "" && got != want || want == "" && p.RoleCachePath(prof) != "" {
			t.Errorf("%s: %s, want %s", name, p.RoleCachePath(prof), want)
		}
	}
	dev, _ := c.Profile("dev")
	if dev.TokenKey() != "corp" {
		t.Errorf("dev token key %q", dev.TokenKey())
	}
	if legacy, _ := c.Profile("legacy"); legacy.TokenKey() != "https://x.awsapps.com/start" {
		t.Errorf("legacy token key %q", legacy.TokenKey())
	}

	// Only the expiry is read.
	if e, err := p.RoleExpiry(dev); err != nil || !e.IsZero() {
		t.Errorf("no cache: %v %v", e, err)
	}
	secret := strings.Join([]string{"fake", "secret", "key"}, "-")
	os.MkdirAll(filepath.Dir(p.RoleCachePath(dev)), 0o700)
	os.WriteFile(p.RoleCachePath(dev), []byte(`{"ProviderType":"sso","Credentials":{"AccessKeyId":"AKIA","SecretAccessKey":"`+secret+`","SessionToken":"`+secret+`","Expiration":"2026-12-18T13:00:00Z"}}`), 0o600)
	if e, err := p.RoleExpiry(dev); err != nil || !e.Equal(time.Date(2026, 12, 18, 13, 0, 0, 0, time.UTC)) {
		t.Errorf("expiry %v %v", e, err)
	}
	os.WriteFile(p.RoleCachePath(dev), []byte(`{"Credentials":{"SecretAccessKey":"`+secret), 0o600)
	if _, err := p.RoleExpiry(dev); err == nil || strings.Contains(err.Error(), secret) {
		t.Errorf("broken cache: %v", err)
	}
}

func TestWhoAmI(t *testing.T) {
	p := sessionsHome(t)
	cli, log := fakeAWS(t, p)
	sts := filepath.Join(t.TempDir(), "sts")
	t.Setenv("FAKE_STS", sts)
	id, err := cli.WhoAmI(context.Background(), "dev")
	if err != nil || id.Account != "111111111111" || id.Role() != "Admin" {
		t.Fatalf("ok: %+v %v", id, err)
	}
	os.WriteFile(sts, []byte("expired"), 0o600)
	if _, err := cli.WhoAmI(context.Background(), "dev"); !errors.Is(err, ErrSignedOut) || !strings.Contains(err.Error(), "Token has expired") {
		t.Errorf("expired: %v", err)
	}
	os.WriteFile(sts, []byte("fail"), 0o600)
	if _, err := cli.WhoAmI(context.Background(), "dev"); err == nil || errors.Is(err, ErrSignedOut) {
		t.Errorf("fail: %v", err)
	}
	if _, err := cli.WhoAmI(context.Background(), "-dev"); err == nil {
		t.Error("an option as a profile name")
	}
	logged, _ := os.ReadFile(log)
	if !strings.Contains(string(logged), "sts get-caller-identity --profile dev --output json") {
		t.Errorf("aws runs:\n%s", logged)
	}
	if (Identity{ARN: "arn:aws:iam::1:user/me"}).Role() != "" {
		t.Error("a user has no role")
	}
}

// clock is a fake clock.
type clock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *clock) Now() time.Time { c.mu.Lock(); defer c.mu.Unlock(); return c.now }
func (c *clock) set(t time.Time) {
	c.mu.Lock()
	c.now = t
	c.mu.Unlock()
}

func stsCalls(t *testing.T, log string) int {
	t.Helper()
	b, _ := os.ReadFile(log)
	return strings.Count(string(b), "sts get-caller-identity")
}

func TestSessionsStatus(t *testing.T) {
	p := sessionsHome(t)
	cli, log := fakeAWS(t, p)
	t.Setenv("FAKE_STS", filepath.Join(t.TempDir(), "sts"))
	t0 := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	clk := &clock{now: t0}
	writeToken(t, p, "corp", fakeToken(), t0.Add(30*time.Minute).Format(time.RFC3339))
	if err := p.SaveSettings(Settings{DefaultProfile: "ops"}); err != nil {
		t.Fatal(err)
	}
	s := &Sessions{Paths: p, AWSPath: cli.Path, Now: clk.Now}
	ctx := context.Background()

	// Cached runs nothing before the first check.
	st, err := s.Status(ctx, "", Cached)
	if err != nil || len(st.Profiles) != 4 || stsCalls(t, log) != 0 || st.Profiles[0].Healthy || !st.Profiles[0].CheckedAt.IsZero() {
		t.Fatalf("cached: %+v %v (%d calls)", st, err, stsCalls(t, log))
	}
	st, err = s.Status(ctx, "", Normal)
	if err != nil || stsCalls(t, log) != 3 { // plain has nothing to check
		t.Fatalf("normal: %v, %d calls", err, stsCalls(t, log))
	}
	byName := map[string]ProfileStatus{}
	for _, ps := range st.Profiles {
		byName[ps.Profile] = ps
	}
	dev := byName["dev"]
	if !dev.Healthy || dev.Account != "111111111111" || dev.Role != "Admin" || dev.SignInExpiresIn == nil || *dev.SignInExpiresIn != 1800 || dev.RoleExpiresIn != nil {
		t.Errorf("dev: %+v", dev)
	}
	if !byName["ops"].Default || byName["dev"].Default || byName["plain"].Healthy || byName["plain"].Error == "" {
		t.Errorf("ops %+v plain %+v", byName["ops"], byName["plain"])
	}
	if st.WarnMinutes != 15 {
		t.Errorf("warn %d", st.WarnMinutes)
	}
	b, _ := json.Marshal(st)
	if strings.Contains(string(b), fakeToken()) {
		t.Error("token in the status")
	}

	// Within the TTL nothing runs; a refresh runs once RecheckAfter passed.
	clk.set(t0.Add(time.Minute))
	s.Status(ctx, "", Normal)
	s.Status(ctx, "", Cached)
	if n := stsCalls(t, log); n != 3 {
		t.Errorf("within the TTL: %d calls", n)
	}
	s.Status(ctx, "dev", Refresh)
	if n := stsCalls(t, log); n != 4 {
		t.Errorf("refresh one: %d calls", n)
	}
	clk.set(t0.Add(time.Minute + 5*time.Second))
	s.Status(ctx, "dev", Refresh)
	if n := stsCalls(t, log); n != 4 {
		t.Errorf("refresh within RecheckAfter: %d calls", n)
	}
	clk.set(t0.Add(7 * time.Minute))
	s.Status(ctx, "", Normal)
	if n := stsCalls(t, log); n != 7 {
		t.Errorf("after the TTL: %d calls", n)
	}
	// The background check asks only about SSO profiles.
	cfg, _ := os.ReadFile(p.ConfigPath())
	os.WriteFile(p.ConfigPath(), append(cfg, "\n[profile proc]\ncredential_process = /bin/false\n"...), 0o600)
	clk.set(t0.Add(13 * time.Minute))
	s.status(ctx, "", Normal, true)
	if n := stsCalls(t, log); n != 10 {
		t.Errorf("background: %d calls", n)
	}
	s.Status(ctx, "proc", Normal)
	if n := stsCalls(t, log); n != 11 {
		t.Errorf("proc asked: %d calls", n)
	}

	// A gone sign-in is reported as such.
	os.WriteFile(os.Getenv("FAKE_STS"), []byte("expired"), 0o600)
	clk.set(t0.Add(time.Hour))
	st, _ = s.Status(ctx, "dev", Refresh)
	if len(st.Profiles) != 1 || !st.Profiles[0].NeedsSignIn || st.Profiles[0].Healthy || *st.Profiles[0].SignInExpiresIn != -1800 {
		t.Errorf("expired: %+v", st.Profiles)
	}
	if _, err := s.Status(ctx, "nope", Cached); err == nil {
		t.Error("unknown profile")
	}
}

// Refreshes at once share one aws run per profile; when the one asking
// gives up, a waiting one asks again.
func TestSessionsRefreshTogether(t *testing.T) {
	p := sessionsHome(t)
	cli, log := fakeAWS(t, p)
	t.Setenv("FAKE_STS", filepath.Join(t.TempDir(), "sts"))
	gate := filepath.Join(t.TempDir(), "gate")
	t.Setenv("FAKE_STS_GATE", gate)
	t0 := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	clk := &clock{now: t0}
	writeToken(t, p, "corp", fakeToken(), t0.Add(time.Hour).Format(time.RFC3339))
	s := &Sessions{Paths: p, AWSPath: cli.Path, Now: clk.Now}
	waitCalls := func(n int) {
		t.Helper()
		for deadline := time.Now().Add(10 * time.Second); stsCalls(t, log) < n; {
			if time.Now().After(deadline) {
				t.Fatalf("waiting for %d aws calls: %d", n, stsCalls(t, log))
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	var wg sync.WaitGroup
	results := make([]Status, 5)
	for i := range results {
		wg.Go(func() { results[i], _ = s.Status(context.Background(), "dev", Refresh) })
	}
	waitCalls(1)
	time.Sleep(300 * time.Millisecond) // the others are waiting, not running aws
	os.WriteFile(gate, nil, 0o600)
	wg.Wait()
	if n := stsCalls(t, log); n != 1 {
		t.Errorf("5 refreshes at once: %d aws calls", n)
	}
	for _, st := range results {
		if len(st.Profiles) != 1 || !st.Profiles[0].Healthy {
			t.Errorf("shared answer: %+v", st.Profiles)
		}
	}

	// The first asker is cancelled: the one waiting runs aws itself.
	os.Remove(gate)
	clk.set(t0.Add(time.Minute))
	ctx, cancel := context.WithCancel(context.Background())
	first := make(chan error, 1)
	go func() { _, err := s.Status(ctx, "dev", Refresh); first <- err }()
	waitCalls(2)
	second := make(chan Status, 1)
	go func() { st, _ := s.Status(context.Background(), "dev", Refresh); second <- st }()
	time.Sleep(100 * time.Millisecond)
	cancel()
	if err := <-first; !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: %v", err)
	}
	waitCalls(3)
	os.WriteFile(gate, nil, 0o600)
	if st := <-second; len(st.Profiles) != 1 || !st.Profiles[0].Healthy {
		t.Errorf("after the first gave up: %+v", st.Profiles)
	}
}

// poster records events and dismissals.
type poster struct {
	mu        sync.Mutex
	events    []notify.Event
	dismissed []string
}

func (p *poster) Post(_ context.Context, e notify.Event) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.events = append(p.events, e)
	return nil
}

func (p *poster) DismissKey(_ context.Context, key string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.dismissed = append(p.dismissed, key)
	return nil
}

func (p *poster) kinds() []notify.Kind {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []notify.Kind
	for _, e := range p.events {
		out = append(out, e.Kind)
	}
	return out
}

func TestSessionsAlerts(t *testing.T) {
	p := sessionsHome(t)
	cli, log := fakeAWS(t, p)
	sts := filepath.Join(t.TempDir(), "sts")
	t.Setenv("FAKE_STS", sts)
	t0 := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	clk := &clock{now: t0}
	expires := t0.Add(time.Hour)
	writeToken(t, p, "corp", fakeToken(), expires.Format(time.RFC3339))
	notes := &poster{}
	var signedIn [][]string
	hist := &historytest.Log{}
	s := &Sessions{Paths: p, AWSPath: cli.Path, Now: clk.Now, Notify: notes, History: hist,
		OnSignIn: func(ps []string) { signedIn = append(signedIn, ps) }}
	ctx := context.Background()
	check := func(at time.Duration) {
		clk.set(t0.Add(at))
		s.Check(ctx)
	}

	check(0)
	check(30 * time.Minute)
	if len(notes.kinds()) != 0 || stsCalls(t, log) != 0 || len(signedIn) != 0 {
		t.Fatalf("far from expiry: %v, %d calls, %v", notes.kinds(), stsCalls(t, log), signedIn)
	}

	// 10 minutes left: aws is asked once (it cannot renew), then the alert.
	os.WriteFile(sts, []byte("expired"), 0o600)
	check(50 * time.Minute)
	check(51 * time.Minute)
	if k := notes.kinds(); !slices.Equal(k, []notify.Kind{notify.AWSSessionExpiring}) || stsCalls(t, log) != 1 {
		t.Fatalf("expiring: %v, %d calls", k, stsCalls(t, log))
	}
	e := notes.events[0]
	if e.Key != "aws:session:expiring:corp" || !strings.Contains(e.Body, "10 minutes") || !strings.Contains(e.Body, "dev and ops") || e.Link != "/aws/sso/corp" {
		t.Errorf("event %+v", e)
	}
	// At expiry: the "expired" alert, once.
	check(61 * time.Minute)
	check(70 * time.Minute)
	if k := notes.kinds(); !slices.Equal(k, []notify.Kind{notify.AWSSessionExpiring, notify.AWSSessionExpired}) {
		t.Fatalf("expired: %v", k)
	}
	// Posting "expired" dismissed the "expiring" row.
	if !slices.Equal(notes.dismissed, []string{"aws:session:expiring:corp"}) {
		t.Fatalf("expired dismissed %v", notes.dismissed)
	}
	notes.dismissed = nil

	// A new sign-in: forwards resume, the alert goes.
	writeToken(t, p, "corp", fakeToken(), t0.Add(4*time.Hour).Format(time.RFC3339))
	check(71 * time.Minute)
	if len(signedIn) != 1 || !slices.Equal(signedIn[0], []string{"dev", "ops"}) || !slices.Equal(notes.dismissed, []string{"aws:session:expiring:corp", "aws:session:expired:corp", "aws:session:corp"}) {
		t.Fatalf("sign-in: %v, dismissed %v", signedIn, notes.dismissed)
	}

	// Near the new expiry aws renews the token: no alert, and OnSignIn.
	os.WriteFile(sts, []byte("refresh "+t0.Add(12*time.Hour).Format(time.RFC3339)), 0o600)
	check(4*time.Hour - 5*time.Minute)
	if len(notes.kinds()) != 2 || len(signedIn) != 2 {
		t.Fatalf("renewed: %v, %v", notes.kinds(), signedIn)
	}
	if st, _ := p.Token("corp", clk.Now()); !st.ExpiresAt.Equal(t0.Add(12 * time.Hour)) {
		t.Errorf("token now expires %v", st.ExpiresAt)
	}

	// With no early alert, only the expiry alerts.
	p.SaveSettings(Settings{WarnMinutes: -1})
	os.WriteFile(sts, []byte("expired"), 0o600)
	check(12*time.Hour - 5*time.Minute)
	if len(notes.kinds()) != 2 {
		t.Errorf("warn off: %v", notes.kinds())
	}
	check(12*time.Hour + time.Minute)
	if k := notes.kinds(); len(k) != 3 || k[2] != notify.AWSSessionExpired {
		t.Errorf("warn off, expired: %v", k)
	}
	for _, e := range notes.events {
		if strings.Contains(fmt.Sprint(e), fakeToken()) {
			t.Error("token in an alert")
		}
	}
	// The timeline has each end and the new sign-in, not the renewal.
	if got := hist.Take(); !slices.Equal(got, []string{"sign-in failed corp: AWS sign-in ended", "sign-in ok corp: Signed in to AWS", "sign-in failed corp: AWS sign-in ended"}) {
		t.Errorf("timeline: %q", got)
	}
}

// A sign-in that expired long before the daemon started alerts nothing; a
// recent one does. The token is renewed through a profile with a role,
// not one kept only for aws sso login.
func TestSessionsAlertsAtStart(t *testing.T) {
	p := Paths{Home: t.TempDir()}
	os.MkdirAll(filepath.Join(p.Home, ".aws"), 0o700)
	cfg := "[profile login]\nsso_session = corp\n\n" + sessionsConfig
	if err := os.WriteFile(p.ConfigPath(), []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	cli, log := fakeAWS(t, p)
	sts := filepath.Join(t.TempDir(), "sts")
	os.WriteFile(sts, []byte("expired"), 0o600)
	t.Setenv("FAKE_STS", sts)
	t0 := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	clk := &clock{now: t0}
	newSessions := func() (*Sessions, *poster) {
		notes := &poster{}
		return &Sessions{Paths: p, AWSPath: cli.Path, Now: clk.Now, Notify: notes}, notes
	}
	ctx := context.Background()

	// Expired three days ago: no alert, at start or later.
	writeToken(t, p, "corp", fakeToken(), t0.Add(-72*time.Hour).Format(time.RFC3339))
	s, notes := newSessions()
	s.Check(ctx)
	clk.set(t0.Add(time.Minute))
	s.Check(ctx)
	if k := notes.kinds(); len(k) != 0 || stsCalls(t, log) != 0 {
		t.Fatalf("old expiry: %v, %d calls", k, stsCalls(t, log))
	}

	// Expired 10 minutes before the start: aws is asked through dev, then
	// the alert, once.
	writeToken(t, p, "corp", fakeToken(), t0.Add(-10*time.Minute).Format(time.RFC3339))
	s, notes = newSessions()
	s.Check(ctx)
	clk.set(t0.Add(2 * time.Minute))
	s.Check(ctx)
	if k := notes.kinds(); !slices.Equal(k, []notify.Kind{notify.AWSSessionExpired}) || stsCalls(t, log) != 1 {
		t.Fatalf("recent expiry: %v, %d calls", k, stsCalls(t, log))
	}
	if b, _ := os.ReadFile(log); !strings.Contains(string(b), "sts get-caller-identity --profile dev ") {
		t.Errorf("renewed through: %s", b)
	}
}

func TestSettings(t *testing.T) {
	p := Paths{Home: t.TempDir()}
	if s, err := p.LoadSettings(); err != nil || s.Warn() != DefaultWarn || s.DefaultProfile != "" {
		t.Errorf("defaults: %+v %v", s, err)
	}
	if err := p.SaveSettings(Settings{DefaultProfile: "dev", WarnMinutes: 30}); err != nil {
		t.Fatal(err)
	}
	if s, _ := p.LoadSettings(); s.DefaultProfile != "dev" || s.Warn() != 30*time.Minute {
		t.Errorf("saved: %+v", s)
	}
	if fi, err := os.Stat(p.SettingsPath()); err != nil || fi.Mode().Perm() != 0o600 && runtime.GOOS != "windows" {
		t.Errorf("mode: %v %v", fi, err)
	}
	if err := p.SaveSettings(Settings{DefaultProfile: "a'b"}); err == nil {
		t.Error("a quote in the profile")
	}
	if l, _ := EnvLines("dev", false); l != "export AWS_PROFILE='dev';\n" {
		t.Errorf("sh %q", l)
	}
	if l, _ := EnvLines("dev", true); l != "setenv AWS_PROFILE 'dev';\n" {
		t.Errorf("csh %q", l)
	}
	if _, err := EnvLines("$(x)", false); err == nil {
		t.Error("shell in the profile")
	}
}

func TestSessionsAPI(t *testing.T) {
	p := sessionsHome(t)
	cli, log := fakeAWS(t, p)
	t.Setenv("FAKE_STS", filepath.Join(t.TempDir(), "sts"))
	s := &Sessions{Paths: p, AWSPath: cli.Path}
	for _, r := range s.Routes() {
		if r.SocketOnly {
			t.Errorf("%s: SocketOnly", r.Pattern)
		}
	}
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
	if code, body := do("GET", "/v1/aws/status", ""); code != 200 || !strings.Contains(body, `"profile":"dev"`) || stsCalls(t, log) != 0 {
		t.Errorf("status: %d %s (%d calls)", code, body, stsCalls(t, log))
	}
	if code, body := do("POST", "/v1/aws/status/refresh", `{"profile":"dev"}`); code != 200 || !strings.Contains(body, `"account":"111111111111"`) || stsCalls(t, log) != 1 {
		t.Errorf("refresh: %d %s", code, body)
	}
	if code, body := do("GET", "/v1/aws/status?profile=dev", ""); code != 200 || !strings.Contains(body, `"healthy":true`) {
		t.Errorf("status after refresh: %d %s", code, body)
	}
	if code, _ := do("PUT", "/v1/aws/settings", `{"default_profile":"nope"}`); code != 400 {
		t.Errorf("unknown default: %d", code)
	}
	if code, body := do("PUT", "/v1/aws/settings", `{"default_profile":"ops","warn_minutes":20}`); code != 200 || !strings.Contains(body, `"ops"`) {
		t.Errorf("settings: %d %s", code, body)
	}
	// A change keeps the fields it leaves out.
	if code, body := do("PUT", "/v1/aws/settings", `{"default_profile":"dev"}`); code != 200 || !strings.Contains(body, `"warn_minutes":20`) || !strings.Contains(body, `"dev"`) {
		t.Errorf("default only: %d %s", code, body)
	}
	if code, body := do("PUT", "/v1/aws/settings", `{"default_profile":""}`); code != 200 || strings.Contains(body, "default_profile") || !strings.Contains(body, `"warn_minutes":20`) {
		t.Errorf("clear default: %d %s", code, body)
	}
	if code, body := do("GET", "/v1/aws/settings", ""); code != 200 || !strings.Contains(body, `"warn_minutes":20`) {
		t.Errorf("get settings: %d %s", code, body)
	}
}

// Before a check answers, a profile's account and role come from its
// config (the dashboard groups profiles by account with them).
func TestConfigIdentity(t *testing.T) {
	for _, c := range []struct {
		p             Profile
		account, role string
	}{
		{Profile{AccountID: "111111111111", RoleName: "ReadOnly"}, "111111111111", "ReadOnly"},
		{Profile{RoleARN: "arn:aws:iam::222222222222:role/ops/Deploy"}, "222222222222", "Deploy"},
		{Profile{RoleARN: "arn:aws:iam::222222222222:user/ci"}, "", ""},
		{Profile{}, "", ""},
	} {
		if a, r := configIdentity(c.p); a != c.account || r != c.role {
			t.Errorf("%+v: %q %q", c.p, a, r)
		}
	}
}

// A sign-in's alerts open its SSO session's page, or a legacy start URL's
// one profile's page (notify.Page knows both).
func TestSignInLink(t *testing.T) {
	for _, c := range []struct {
		key  string
		g    tokenProfiles
		want string
	}{
		{"corp", tokenProfiles{names: []string{"dev", "ops"}, session: true}, "/aws/sso/corp"},
		{"my corp", tokenProfiles{names: []string{"dev"}, session: true}, "/aws/sso/my%20corp"},
		{"https://x.awsapps.com/start", tokenProfiles{names: []string{"legacy"}}, "/aws/sessions/legacy"},
		{"https://x.awsapps.com/start", tokenProfiles{names: []string{"a", "b"}}, "/aws/sessions"},
	} {
		if got := signInLink(c.key, &c.g); got != c.want {
			t.Errorf("signInLink(%q, %+v) = %q, want %q", c.key, c.g, got, c.want)
		}
		if got := notify.Page(notify.Event{Kind: notify.AWSSessionExpired, Link: c.want}); got != c.want {
			t.Errorf("notify.Page(%q) = %q", c.want, got)
		}
	}
}
