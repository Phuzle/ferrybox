package aws

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const lockConfig = `[sso-session alpha]
sso_start_url = https://alpha.awsapps.com/start
sso_region = eu-west-1

[sso-session beta]
sso_start_url = https://beta.awsapps.com/start
sso_region = eu-west-1

[profile a1]
sso_session = alpha
sso_account_id = 111111111111
sso_role_name = Admin

[profile a2]
sso_session = alpha
sso_account_id = 222222222222
sso_role_name = Admin

[profile a3]
sso_session = alpha
sso_account_id = 333333333333
sso_role_name = ReadOnly

[profile b1]
sso_session = beta
sso_account_id = 444444444444
sso_role_name = Admin

[profile b2]
sso_session = beta
sso_account_id = 555555555555
sso_role_name = Admin

[profile chained]
role_arn = arn:aws:iam::111111111111:role/Deploy
source_profile = a1

[profile loop]
role_arn = arn:aws:iam::111111111111:role/Deploy
source_profile = loop

[profile plain]
region = eu-west-1
`

func lockHome(t *testing.T) Paths {
	t.Helper()
	p := Paths{Home: t.TempDir()}
	os.MkdirAll(filepath.Join(p.Home, ".aws"), 0o700)
	if err := os.WriteFile(p.ConfigPath(), []byte(lockConfig), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestTokenOf(t *testing.T) {
	a := &CLI{Paths: lockHome(t)}
	for profile, want := range map[string]string{"a1": "alpha", "b2": "beta", "chained": "alpha", "loop": "", "plain": "", "nope": ""} {
		if got := a.tokenOf(profile); got != want {
			t.Errorf("tokenOf(%s) = %q, want %q", profile, got, want)
		}
	}
}

// syncBuffer is a log destination safe for the goroutines writing to it.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.String()
}

// The real-machine bug (T-60): several aws processes renewing one expired
// SSO token at once. The fake aws fails a call that overlaps another on
// its sso-session, as a rotated refresh token would: every profile's
// whoami and a databases list run together, none overlaps on a session,
// and the two sessions still run side by side.
func TestOneSessionAtATime(t *testing.T) {
	p := lockHome(t)
	cli, log := fakeAWS(t, p)
	t.Setenv("FAKE_STATE", t.TempDir())
	t.Setenv("FAKE_SLOW", "0.2")
	var logs syncBuffer
	s := &Sessions{Paths: p, AWSPath: cli.Path, log: slog.New(slog.NewTextHandler(&logs, nil))}
	d := &Databases{Paths: p, AWSPath: cli.Path}

	ctx := context.Background()
	var st Status
	var stErr, dbErr error
	var wg sync.WaitGroup
	wg.Go(func() { st, stErr = s.Status(ctx, "", Refresh) })
	wg.Go(func() { _, dbErr = d.List(ctx, "a2", "", false) })
	// The renewal Check runs for an expiring token goes through the same
	// lock: here, a refresh of one profile at the same time.
	wg.Go(func() { s.identity(ctx, "a3", Refresh) })
	wg.Wait()
	if stErr != nil || dbErr != nil {
		t.Fatalf("status: %v; databases: %v", stErr, dbErr)
	}
	b, _ := os.ReadFile(log)
	if strings.Contains(string(b), "overlap") {
		t.Errorf("two aws calls ran at once on one sso-session:\n%s", b)
	}
	for _, ps := range st.Profiles {
		switch ps.Profile {
		case "a1", "a2", "a3", "b1", "b2", "chained":
			if !ps.Healthy {
				t.Errorf("%s: %+v", ps.Profile, ps)
			}
		}
	}
	peak := 0
	for _, l := range strings.Split(string(b), "\n") {
		if n, ok := strings.CutPrefix(l, "peak "); ok {
			v, _ := strconv.Atoi(strings.TrimSpace(n))
			peak = max(peak, v)
		}
	}
	if peak < 2 {
		t.Errorf("alpha and beta never ran side by side (peak %d):\n%s", peak, b)
	}
	if strings.Contains(logs.String(), "aws failed") {
		t.Errorf("logged failures:\n%s", logs.String())
	}
}

func TestScrub(t *testing.T) {
	tok := strings.Join([]string{"eyJ", "fake", "access"}, "-")
	key := "ASIA" + strings.Repeat("Z", 16)
	in := strings.Join([]string{
		"token " + tok + " leaked",
		`{"accessToken": "abc123", "refreshToken":"def456", "clientSecret": "ghi"}`,
		"host:5432/?Action=connect&X-Amz-Credential=" + key + "%2F20261219&X-Amz-Security-Token=IQoJb3&X-Amz-Signature=0123abcd",
		"aws_secret_access_key = wJalrXUtnFEMI",
		`{"SessionId": "me-0abc", "TokenValue": "AAEAAfake", "StreamUrl": "wss://ssmmessages"}`,
	}, "\n")
	out := scrub(in, []string{tok})
	for _, bad := range []string{tok, "abc123", "def456", "ghi\"", "IQoJb3", "0123abcd", key, "wJalrXUtnFEMI", "AAEAAfake"} {
		if strings.Contains(out, bad) {
			t.Errorf("%q left in:\n%s", bad, out)
		}
	}
	if !strings.Contains(out, "Action=connect") || !strings.Contains(out, "leaked") || !strings.Contains(out, "me-0abc") {
		t.Errorf("too much hidden:\n%s", out)
	}
	// Scrub is scrub without names to hide: patterns only.
	if got := Scrub("x-amz-security-token=IQoJb3 " + key); strings.Contains(got, "IQoJb3") || strings.Contains(got, key) {
		t.Errorf("Scrub left a secret: %s", got)
	}
}
