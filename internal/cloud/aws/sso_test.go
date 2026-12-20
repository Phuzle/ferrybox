package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSSOSessions(t *testing.T) {
	c, err := Load(fakeHome(t))
	if err != nil {
		t.Fatal(err)
	}
	got := c.SSOSessions()
	if len(got) != 1 || got[0].Name != "corp" || got[0].Region != "eu-west-1" || got[0].StartURL != "https://example.awsapps.com/start" ||
		!slices.Equal(got[0].Scopes, []string{"sso:account:access"}) || got[0].Owner != OwnerYours {
		t.Errorf("sessions: %+v", got)
	}
	if _, ok := c.SSOSession("nope"); ok {
		t.Error("missing session found")
	}
}

func TestSetSSOSession(t *testing.T) {
	f := Parse("config", ConfigKind, []byte("[default]\nregion = x\n"))
	s := SSOSession{Name: "ferry", StartURL: "https://fake.awsapps.com/start", Region: "eu-west-1"}
	if err := f.SetSSOSession(s); err != nil {
		t.Fatal(err)
	}
	want := "[default]\nregion = x\n\n" + Marker + "\n[sso-session ferry]\nsso_start_url = https://fake.awsapps.com/start\nsso_region = eu-west-1\nsso_registration_scopes = sso:account:access\n"
	if string(f.Bytes()) != want {
		t.Errorf("new session:\n%s", f.Bytes())
	}
	// Changing it touches only the changed line.
	s.Region, s.Scopes = "us-east-1", []string{"sso:account:access", "codewhisperer:completions"}
	f.SetSSOSession(s)
	if !strings.Contains(string(f.Bytes()), "sso_region = us-east-1\nsso_registration_scopes = sso:account:access,codewhisperer:completions\n") {
		t.Errorf("update:\n%s", f.Bytes())
	}
	for _, bad := range []SSOSession{
		{Name: "a b", StartURL: s.StartURL, Region: s.Region},
		{Name: "a", StartURL: "http://plain.example", Region: s.Region},
		{Name: "a", StartURL: "https://x.example\n[evil]", Region: s.Region},
		{Name: "a", StartURL: s.StartURL, Region: "Europe"},
		{Name: "a", StartURL: s.StartURL, Region: s.Region, Scopes: []string{"a,b"}},
	} {
		if err := f.SetSSOSession(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	if err := Parse("c", CredentialsKind, nil).SetSSOSession(s); err == nil {
		t.Error("session written to credentials")
	}
}

func TestSetRoleProfile(t *testing.T) {
	f, _ := parseFile(t, "config.in", ConfigKind)
	r := RoleProfile{Name: "acme-dev-ReadOnly", Session: "corp", AccountID: "111111111111", RoleName: "ReadOnly", Region: "eu-west-1"}
	if err := f.SetRoleProfile(r); err != nil {
		t.Fatal(err)
	}
	if !strings.HasSuffix(string(f.Bytes()), "\n"+Marker+"\n[profile acme-dev-ReadOnly]\nsso_session = corp\nsso_account_id = 111111111111\nsso_role_name = ReadOnly\nregion = eu-west-1\n") {
		t.Errorf("new profile:\n%s", f.Bytes())
	}
	// "old" is ferrybox's: updated. "dev" is yours: refused.
	if err := f.SetRoleProfile(RoleProfile{Name: "old", Session: "corp", AccountID: "111111111111", RoleName: "Developer"}); err != nil {
		t.Errorf("update ferrybox's: %v", err)
	}
	before := string(f.Bytes())
	if err := f.SetRoleProfile(RoleProfile{Name: "dev", Session: "corp", AccountID: "111111111111", RoleName: "Developer"}); !errors.Is(err, ErrYours) {
		t.Errorf("overwrote yours: %v", err)
	}
	if string(f.Bytes()) != before {
		t.Error("refused edit changed the file")
	}
	for _, bad := range []RoleProfile{
		{Name: "a]b", Session: "corp", AccountID: "111111111111", RoleName: "R"},
		{Name: "a", Session: "corp", AccountID: "1111", RoleName: "R"},
		{Name: "a", Session: "corp", AccountID: "111111111111", RoleName: "R R"},
		{Name: "a", Session: "corp", AccountID: "111111111111", RoleName: "R", Region: "x"},
	} {
		if err := f.SetRoleProfile(bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestDefaultProfileName(t *testing.T) {
	for _, c := range []struct {
		a    Account
		want string
	}{
		{Account{ID: "222222222222", Name: "Acme Prod"}, "acme-prod-Admin"},
		{Account{ID: "222222222222", Name: " (weird) / name "}, "weird-name-Admin"},
		{Account{ID: "222222222222"}, "222222222222-Admin"},
	} {
		if got := DefaultProfileName(c.a, "Admin"); got != c.want {
			t.Errorf("%+v: %q, want %q", c.a, got, c.want)
		}
	}
}

func TestStale(t *testing.T) {
	c, _ := Load(fakeHome(t))
	accts := []Account{{ID: "111111111111", Roles: []string{"ReadOnly"}}}
	stale := c.Stale("corp", accts)
	if len(stale) != 1 || stale[0].Name != "dev" {
		t.Errorf("stale: %+v", stale)
	}
	accts[0].Roles = append(accts[0].Roles, "Developer")
	if len(c.Stale("corp", accts)) != 0 {
		t.Error("role is back, still stale")
	}
}

func fakeToken() string { return strings.Join([]string{"fake", "sso", "token", "x1"}, "-") }

func writeToken(t *testing.T, p Paths, session, token string, expires string) {
	t.Helper()
	os.MkdirAll(filepath.Dir(p.TokenPath(session)), 0o700)
	if err := os.WriteFile(p.TokenPath(session), []byte(fmt.Sprintf(`{"accessToken":%q,"expiresAt":%q,"refreshToken":"r"}`, token, expires)), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestToken(t *testing.T) {
	p := Paths{Home: t.TempDir()}
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	if st, err := p.Token("corp", now); err != nil || st.SignedIn {
		t.Errorf("no cache: %+v %v", st, err)
	}
	if filepath.Base(p.TokenPath("corp")) != "ee0bfd2552fbd840c02cc48b6e823320543c450f.json" { // sha1("corp"), as the AWS CLI names it
		t.Errorf("cache name %s", p.TokenPath("corp"))
	}
	for expires, want := range map[string]bool{"2026-12-18T13:00:00Z": true, "2026-12-18T13:00:00UTC": true, "2026-12-18T11:00:00Z": false, "garbage": false} {
		writeToken(t, p, "corp", fakeToken(), expires)
		st, err := p.Token("corp", now)
		if err != nil || st.SignedIn != want {
			t.Errorf("expires %s: %+v %v", expires, st, err)
		}
		if b, _ := json.Marshal(st); strings.Contains(string(b), fakeToken()) {
			t.Error("token in status")
		}
	}
	tok, _ := p.readToken("corp")
	b, _ := json.Marshal(tok)
	if s := fmt.Sprintf("%v %+v %#v %s", tok, tok, tok, b); strings.Contains(s, fakeToken()) {
		t.Errorf("token prints: %s", s)
	}
	os.WriteFile(p.TokenPath("corp"), []byte(`{"accessToken": "`+fakeToken()), 0o600)
	if _, err := p.Token("corp", now); err == nil || strings.Contains(err.Error(), fakeToken()) {
		t.Errorf("broken cache: %v", err)
	}
}

// fakeAWS sets up the fake aws CLI; it returns the CLI and the log of the
// arguments it was run with.
func fakeAWS(t *testing.T, p Paths) (*CLI, string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("shell-script fakes")
	}
	dir, _ := filepath.Abs(filepath.Join("testdata", "sso"))
	log := filepath.Join(t.TempDir(), "log")
	t.Setenv("FAKE_LOG", log)
	t.Setenv("FAKE_DIR", dir)
	t.Setenv("FAKE_TOKEN", fakeToken())
	t.Setenv("FAKE_EXPIRES", time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	t.Setenv("FAKE_CACHE", p.TokenPath("corp"))
	return &CLI{Paths: p, Path: filepath.Join(dir, "fake-aws.sh")}, log
}

func TestLoginAndAccounts(t *testing.T) {
	p := fakeHome(t)
	a, log := fakeAWS(t, p)
	ctx := context.Background()

	if _, err := a.Accounts(ctx, "corp"); !errors.Is(err, ErrSignedOut) {
		t.Errorf("before login: %v", err)
	}
	var out strings.Builder
	st, err := a.Login(ctx, "corp", &out)
	if err != nil || !st.SignedIn || !strings.Contains(out.String(), "ABCD-EFGH") {
		t.Fatalf("login: %+v %v %q", st, err, out.String())
	}
	accts, err := a.Accounts(ctx, "corp")
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(accts)
	want := `[{"id":"222222222222","name":"Acme Prod","email":"prod@example.com","roles":["AdministratorAccess"]},{"id":"111111111111","name":"acme-dev","email":"dev@example.com","roles":["Developer","ReadOnly"]}]`
	if string(b) != want {
		t.Errorf("accounts:\n%s\nwant\n%s", b, want)
	}
	logged, _ := os.ReadFile(log)
	if strings.Contains(string(logged), fakeToken()) || strings.Count(string(logged), "list-account-roles") != 2 {
		t.Errorf("aws runs:\n%s", logged)
	}

	// A token aws refuses: signed out, and the refused token is not in the error.
	other := strings.Join([]string{"old", "fake", "token"}, "-")
	writeToken(t, p, "corp", other, time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	_, err = a.Accounts(ctx, "corp")
	if !errors.Is(err, ErrSignedOut) || strings.Contains(err.Error(), other) || !strings.Contains(err.Error(), Hidden) {
		t.Errorf("refused token: %v", err)
	}
	if _, err := a.Accounts(ctx, "nope"); err == nil || !strings.Contains(err.Error(), "no sso-session") {
		t.Errorf("unknown session: %v", err)
	}

	// A login that leaves no new token is an error.
	t.Setenv("FAKE_CACHE", filepath.Join(t.TempDir(), "elsewhere.json"))
	if _, err := a.Login(ctx, "corp", &out); err == nil {
		t.Error("login without a new token succeeded")
	}
	if _, err := a.Login(ctx, "bad name", &out); err == nil {
		t.Error("bad session name")
	}
}

// Quoted profile names are the same profile, as botocore (shlex) reads them.
func TestQuotedProfileNames(t *testing.T) {
	f := Parse("config", ConfigKind, []byte("[profile \"dev\"]\nregion = a\n[profile 'my ops']\nregion = b\n[profile \"broken]\nregion = c\n[profile a b]\n"))
	if s := f.Profile("dev"); s == nil || s.Name != "dev" {
		t.Errorf("quoted dev: %+v", s)
	}
	if s := f.Section("profile dev"); s == nil || s.Line != 1 {
		t.Errorf("Section(profile dev): %+v", s)
	}
	if s := f.Profile("my ops"); s == nil {
		t.Error("quoted name with a space")
	}
	for _, s := range f.Sections[2:] {
		if s.Name != "" {
			t.Errorf("[%s] read as profile %q", s.Header, s.Name)
		}
	}
	if err := f.SetRoleProfile(RoleProfile{Name: "dev", Session: "corp", AccountID: "111111111111", RoleName: "R"}); !errors.Is(err, ErrYours) {
		t.Errorf("wrote over [profile \"dev\"]: %v", err)
	}
	two := Parse("config", ConfigKind, []byte("[profile dev]\n[profile \"dev\"]\n"))
	if len(two.Warnings) != 1 || !strings.Contains(two.Warnings[0], "appears more than once") {
		t.Errorf("dev twice: %q", two.Warnings)
	}
}

func TestSSOSessionOwnership(t *testing.T) {
	// The user's own block: not changed.
	f := Parse("config", ConfigKind, []byte("[sso-session corp]\n  sso_start_url = https://example.awsapps.com/start\n  sso_region = eu-west-1\n"))
	s := SSOSession{Name: "corp", StartURL: "https://fake.awsapps.com/start", Region: "us-east-1"}
	if err := f.SetSSOSession(s); !errors.Is(err, ErrYours) {
		t.Errorf("changed the user's session: %v", err)
	}
	// ferrybox's own block, written with every setting indented the same:
	// the keys are replaced in place, none is appended twice.
	f = Parse("config", ConfigKind, []byte(Marker+"\n[sso-session corp]\n  sso_start_url = https://example.awsapps.com/start\n  sso_region = eu-west-1\n  sso_registration_scopes = sso:account:access\n"))
	if err := f.SetSSOSession(s); err != nil {
		t.Fatal(err)
	}
	want := Marker + "\n[sso-session corp]\n  sso_start_url = https://fake.awsapps.com/start\n  sso_region = us-east-1\n  sso_registration_scopes = sso:account:access\n"
	if got := string(f.Bytes()); got != want || len(Parse("c", ConfigKind, f.Bytes()).Warnings) != 0 {
		t.Errorf("same-indent session:\n%s", got)
	}
	for _, bad := range []string{"--debug", "-x", "_a"} {
		if err := (SSOSession{Name: bad, StartURL: s.StartURL, Region: s.Region}).Validate(); err == nil {
			t.Errorf("session name %q accepted", bad)
		}
	}
}

func TestCheckRoleProfiles(t *testing.T) {
	p := fakeHome(t) // credentials.in has [default] and [legacy]; config.in has dev (yours), old (ferrybox's)
	c, _ := Load(p)
	r := func(name, acct, role string) RoleProfile {
		return RoleProfile{Name: name, Session: "corp", AccountID: acct, RoleName: role}
	}
	if err := c.CheckRoleProfiles([]RoleProfile{r("a-Admin", "111111111111", "Admin"), r("a-Admin", "222222222222", "Admin")}, false); err == nil || !strings.Contains(err.Error(), "wanted for both") {
		t.Errorf("duplicate names: %v", err)
	}
	if err := c.CheckRoleProfiles([]RoleProfile{r("legacy", "111111111111", "Admin")}, true); !errors.Is(err, ErrYours) {
		t.Errorf("credentials-only profile: %v", err)
	}
	if err := c.CheckRoleProfiles([]RoleProfile{r("dev", "111111111111", "Developer")}, true); !errors.Is(err, ErrYours) {
		t.Errorf("config profile: %v", err)
	}
	// "old" is ferrybox's, with no account yet: a repoint without -name is refused.
	if err := c.CheckRoleProfiles([]RoleProfile{r("old", "111111111111", "Developer")}, false); !errors.Is(err, ErrRepoint) {
		t.Errorf("repoint: %v", err)
	}
	if err := c.CheckRoleProfiles([]RoleProfile{r("old", "111111111111", "Developer")}, true); err != nil {
		t.Errorf("repoint by name: %v", err)
	}
	if err := c.CheckRoleProfiles([]RoleProfile{r("new-one", "111111111111", "Developer")}, false); err != nil {
		t.Errorf("new: %v", err)
	}
}

func TestAccountsThrottled(t *testing.T) {
	p := fakeHome(t)
	a, log := fakeAWS(t, p)
	old := rolesRetries
	rolesRetries = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { rolesRetries = old })
	if _, err := a.Login(context.Background(), "corp", io.Discard); err != nil {
		t.Fatal(err)
	}
	counter := filepath.Join(t.TempDir(), "n")
	t.Setenv("FAKE_THROTTLE_ACCOUNT", "222222222222")
	t.Setenv("FAKE_THROTTLE_FILE", counter)

	// Throttled twice: the retries get it.
	os.WriteFile(counter, []byte("2"), 0o600)
	accts, err := a.Accounts(context.Background(), "corp")
	if err != nil || accts[0].Error != "" || len(accts[0].Roles) != 1 {
		t.Fatalf("after retries: %+v %v", accts, err)
	}
	// Throttled for good: that account reports it, the others are listed.
	os.WriteFile(counter, []byte("9"), 0o600)
	accts, err = a.Accounts(context.Background(), "corp")
	if err != nil || !strings.Contains(accts[0].Error, "TooManyRequestsException") || len(accts[1].Roles) != 2 {
		t.Errorf("throttled: %+v %v", accts, err)
	}
	logged, _ := os.ReadFile(log)
	// Each listing: account 222 three times (two retries), account 111 once.
	if n := strings.Count(string(logged), "list-account-roles"); n != 4+4 {
		t.Errorf("%d list-account-roles runs", n)
	}
}

// inputs are the input files the fake aws was handed, from its log: file
// mode, folder mode and path of each.
func inputs(t *testing.T, log string) [][3]string {
	t.Helper()
	b, _ := os.ReadFile(log)
	var out [][3]string
	for _, l := range strings.Split(string(b), "\n") {
		if f := strings.Fields(l); len(f) == 4 && f[0] == "input" {
			out = append(out, [3]string{f[1], f[2], f[3]})
		}
	}
	return out
}

// The token goes to aws in a private file (0600, in a fresh 0700 folder
// under TempDir), never on /dev/stdin, which aws-cli 2.43 cannot read; the
// file is gone once aws exits.
func TestAccountsInputFile(t *testing.T) {
	p := fakeHome(t)
	a, log := fakeAWS(t, p)
	if _, err := a.Login(context.Background(), "corp", io.Discard); err != nil {
		t.Fatal(err)
	}

	// The fake refuses /dev/stdin as aws-cli 2.43 does, so the old way fails.
	cmd := exec.Command(a.Path, "sso", "list-accounts", "--region", "eu-west-1", "--cli-input-json", "file:///dev/stdin")
	cmd.Stdin = strings.NewReader(`{"accessToken":"x"}`)
	if out, err := cmd.CombinedOutput(); err == nil || !strings.Contains(string(out), "Invalid JSON received") {
		t.Fatalf("fake aws took /dev/stdin: %v %s", err, out)
	}

	for _, tmp := range []string{filepath.Join(t.TempDir(), "ws", "tmp"), ""} {
		os.Remove(log)
		a.TempDir = tmp
		if _, err := a.Accounts(context.Background(), "corp"); err != nil {
			t.Fatalf("TempDir %q: %v", tmp, err)
		}
		in := inputs(t, log)
		if len(in) != 3 { // list-accounts, then the roles of two accounts
			t.Fatalf("TempDir %q: %d input files: %v", tmp, len(in), in)
		}
		want := tmp
		if want == "" {
			want = os.TempDir()
		}
		for _, f := range in {
			if f[0] != "600" || f[1] != "700" {
				t.Errorf("modes %s %s, want 600 700", f[0], f[1])
			}
			if filepath.Dir(filepath.Dir(f[2])) != filepath.Clean(want) {
				t.Errorf("input %s not in %s", f[2], want)
			}
			if _, err := os.Stat(filepath.Dir(f[2])); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("input folder left: %s (%v)", f[2], err)
			}
		}
		if tmp != "" {
			fi, err := os.Stat(tmp)
			if err != nil || fi.Mode().Perm() != 0o700 {
				t.Errorf("TempDir: %v %v", fi.Mode(), err)
			}
			if left, _ := os.ReadDir(tmp); len(left) != 0 {
				t.Errorf("left in TempDir: %v", left)
			}
		}
		if b, _ := os.ReadFile(log); strings.Contains(string(b), fakeToken()) {
			t.Error("token in aws's arguments")
		}
	}

	// Cancelled while aws runs, and aws not answering: the file goes too.
	a.TempDir = filepath.Join(t.TempDir(), "tmp")
	t.Setenv("FAKE_INPUT_HANG", "1")
	old := ssoTimeout
	t.Cleanup(func() { ssoTimeout = old })
	for _, how := range []string{"cancel", "timeout"} {
		os.Remove(log)
		ctx, cancel := context.WithCancel(context.Background())
		ssoTimeout = time.Minute
		if how == "timeout" {
			ssoTimeout = 300 * time.Millisecond
		} else {
			go func() {
				for len(inputs(t, log)) == 0 {
					time.Sleep(20 * time.Millisecond)
				}
				cancel()
			}()
		}
		start := time.Now()
		_, err := a.Accounts(ctx, "corp")
		cancel()
		if err == nil || time.Since(start) > 10*time.Second {
			t.Fatalf("%s: %v after %v", how, err, time.Since(start))
		}
		if how == "timeout" && !errNoAnswer(err) {
			t.Errorf("timeout: %v", err)
		}
		in := inputs(t, log)
		if len(in) == 0 {
			t.Fatalf("%s: aws never got its input", how)
		}
		for _, f := range in {
			if _, err := os.Stat(filepath.Dir(f[2])); !errors.Is(err, os.ErrNotExist) {
				t.Errorf("%s: input folder left: %s", how, f[2])
			}
		}
	}

	// Folders a crashed run left are cleaned at start.
	stale := filepath.Join(a.TempDir, inputPrefix+"123")
	os.MkdirAll(stale, 0o700)
	keep := filepath.Join(a.TempDir, "other")
	os.MkdirAll(keep, 0o700)
	CleanInputs(a.TempDir)
	if _, err := os.Stat(stale); !errors.Is(err, os.ErrNotExist) {
		t.Error("stale input folder kept")
	}
	if _, err := os.Stat(keep); err != nil {
		t.Error("CleanInputs removed another folder")
	}
}
