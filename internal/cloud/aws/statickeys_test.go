package aws

import (
	"bytes"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// Fake keys, built at run time so nothing in the source looks like a key.
func fakeKeyID() string { return "AKIA" + "FAKETEST" + "0000WXYZ" }
func fakeSecret() string {
	return strings.Join([]string{"fake", "Secret", "Value", "0123456789", "abcdefghij"}, "+")
}
func otherSecret() string {
	return strings.Join([]string{"other", "Secret", "Value", "9876543210"}, "+")
}

// ferryBin is the binary the credential_process line runs in these tests.
const ferryBin = "/opt/homebrew/opt/ferrybox/bin/ferrybox"

func keysCredentials() string {
	return `# my keys, keep this comment
[default]
aws_access_key_id = ` + fakeKeyID() + `
aws_secret_access_key = ` + fakeSecret() + `
region = eu-west-1

# about legacy
[legacy]
aws_access_key_id = AKIAOTHERPROFILE0001
aws_secret_access_key = ` + otherSecret() + `
`
}

const keysConfig = `[default]
output = json

[profile admin]
role_arn = arn:aws:iam::111111111111:role/Admin
source_profile = default
`

// movedCredentials is keysCredentials after moving default's keys.
func movedCredentials() string {
	return `# my keys, keep this comment
[default]
region = eu-west-1
credential_process = "` + ferryBin + `" aws credentials default

# about legacy
[legacy]
aws_access_key_id = AKIAOTHERPROFILE0001
aws_secret_access_key = ` + otherSecret() + `
`
}

func newMover(t *testing.T, credentials string) (*KeyMover, store.Store) {
	t.Helper()
	p := deleteHome(t, keysConfig, credentials)
	st, err := store.NewFile(filepath.Join(t.TempDir(), "secrets"))
	if err != nil {
		t.Fatal(err)
	}
	m := &KeyMover{Paths: p, Store: st, Command: CredentialCommand{Binary: ferryBin},
		Now: func() time.Time { return time.Date(2026, 12, 20, 10, 0, 0, 0, time.UTC) }}
	return m, st
}

// noSecret fails if any text holds the secret.
func noSecret(t *testing.T, what string, texts ...string) {
	t.Helper()
	for _, s := range texts {
		if strings.Contains(s, fakeSecret()) || strings.Contains(s, otherSecret()) {
			t.Errorf("%s shows a secret:\n%s", what, s)
		}
		if strings.Contains(s, fakeKeyID()) {
			t.Errorf("%s shows the whole access key id:\n%s", what, s)
		}
	}
}

func jsonText(v any) string { b, _ := json.Marshal(v); return string(b) }

func TestMoveKeys(t *testing.T) {
	m, st := newMover(t, keysCredentials())
	before, _ := os.ReadFile(m.Paths.CredentialsPath())

	p, err := m.PreviewMove("default")
	if err != nil || p.Blocked != "" {
		t.Fatalf("preview: %v %q", err, p.Blocked)
	}
	if p.AccessKeyID != "AKIA…WXYZ" || p.File != m.Paths.CredentialsPath() || p.Store != "file" || p.Confirm == "" {
		t.Errorf("preview: %+v", p)
	}
	if want := `"` + ferryBin + `" aws credentials default`; p.CredentialProcess != want {
		t.Errorf("line %q, want %q", p.CredentialProcess, want)
	}
	if !strings.Contains(strings.Join(p.Warnings, "\n"), "admin use these keys through source_profile") {
		t.Errorf("warnings: %q", p.Warnings)
	}
	noSecret(t, "preview", jsonText(p), p.Diff)
	if !strings.Contains(p.Diff, "- aws_secret_access_key = "+Hidden) || !strings.Contains(p.Diff, "- aws_access_key_id = AKIA…WXYZ") {
		t.Errorf("diff:\n%s", p.Diff)
	}

	if _, _, err := m.Move("default", "wrong"); !errors.Is(err, ErrStale) {
		t.Fatalf("wrong token: %v", err)
	}
	if ids, _ := st.List(); len(ids) != 0 {
		t.Fatalf("a stale move stored %v", ids)
	}

	res, _, err := m.Move("default", p.Confirm)
	if err != nil || !res.Done {
		t.Fatalf("move: %v %+v", err, res)
	}
	noSecret(t, "result", jsonText(res))
	after, _ := os.ReadFile(m.Paths.CredentialsPath())
	if string(after) != movedCredentials() {
		t.Errorf("credentials after the move:\n%s\nwant:\n%s", after, movedCredentials())
	}
	if b, _ := os.ReadFile(res.Backup); !bytes.Equal(b, before) {
		t.Errorf("backup %s differs from the old file", res.Backup)
	}
	if cfg, _ := os.ReadFile(m.Paths.ConfigPath()); string(cfg) != keysConfig {
		t.Errorf("config changed:\n%s", cfg)
	}
	k, err := ReadKeys(st, "default")
	if err != nil || k.AccessKeyID != fakeKeyID() || k.SecretAccessKey != fakeSecret() || k.SessionToken != "" {
		t.Fatalf("stored: %v %v", k, err)
	}
	noSecret(t, "StaticKeys formatting", k.String(), fmtV(k))

	// The history entry: the credentials file, and no secret in it.
	e, err := m.Paths.HistoryEntry(res.History)
	if err != nil || e.Action != "keys.move" || e.File != m.Paths.CredentialsPath() || e.FileKind != "aws-credentials" || e.KeysProfile != "default" {
		t.Fatalf("history: %v %+v", err, e)
	}
	raw, _ := os.ReadFile(filepath.Join(m.Paths.HistoryDir(), res.History+".json"))
	noSecret(t, "history entry", string(raw))

	// The profile now reads its keys through ferrybox.
	c, _ := Load(m.Paths)
	pr, _ := c.Profile("default")
	if pr.Keys != KeysFerrybox || pr.KeysFile != m.Paths.CredentialsPath() || pr.Kind != KindProcess {
		t.Errorf("profile after: %+v", pr)
	}
	if lg, _ := c.Profile("legacy"); lg.Keys != KeysPlaintext {
		t.Errorf("legacy: %+v", lg)
	}
	noSecret(t, "profile JSON", jsonText(c.JSON(pr, true)))

	// Moving again is refused: they are moved.
	if p, _ := m.PreviewMove("default"); !strings.Contains(p.Blocked, "already") {
		t.Errorf("second move: %q", p.Blocked)
	}

	// Put them back: the file gets them, the store item goes.
	rp, err := m.PreviewRestore("default")
	if err != nil || rp.Blocked != "" || rp.AccessKeyID != "AKIA…WXYZ" {
		t.Fatalf("restore preview: %v %+v", err, rp)
	}
	noSecret(t, "restore preview", jsonText(rp), rp.Diff)
	rres, _, err := m.Restore("default", rp.Confirm)
	if err != nil || len(rres.Warnings) != 0 {
		t.Fatalf("restore: %v %+v", err, rres)
	}
	if _, err := st.Get(KeysID("default")); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("store item after restore: %v", err)
	}
	c, _ = Load(m.Paths)
	if pr, _ := c.Profile("default"); pr.Keys != KeysPlaintext {
		t.Errorf("after restore: %+v", pr)
	}
	s := c.Credentials.Profile("default")
	if id, _ := s.Get("aws_access_key_id"); id != fakeKeyID() {
		t.Errorf("restored id %q", id)
	}
	if sk, _ := s.Get("aws_secret_access_key"); sk != fakeSecret() {
		t.Error("restored secret differs")
	}
	if _, ok := s.Get("credential_process"); ok {
		t.Error("credential_process stayed")
	}
	if e, _ := m.Paths.HistoryEntry(rres.History); e.Action != "keys.restore" {
		t.Errorf("restore history: %+v", e)
	}
	list, _ := m.Paths.History()
	for _, e := range list {
		raw, _ := os.ReadFile(filepath.Join(m.Paths.HistoryDir(), e.ID+".json"))
		noSecret(t, "history "+e.ID, string(raw))
	}
}

func fmtV(k StaticKeys) string { return strings.Join([]string{k.GoString(), k.String()}, " ") }

func TestMoveKeysConflictAndReuse(t *testing.T) {
	m, st := newMover(t, keysCredentials())
	before, _ := os.ReadFile(m.Paths.CredentialsPath())
	other, _ := json.Marshal(StaticKeys{Profile: "default", AccessKeyID: "AKIAOTHERKEY00001234", SecretAccessKey: otherSecret()})
	st.Put(KeysID("default"), other)

	p, err := m.PreviewMove("default")
	if err != nil || !strings.Contains(p.Blocked, "already holds other keys") || !strings.Contains(p.Blocked, "AKIA…1234") {
		t.Fatalf("conflict: %v %q", err, p.Blocked)
	}
	noSecret(t, "blocked preview", jsonText(p))
	if _, _, err := m.Move("default", p.Confirm); !errors.Is(err, ErrKeysBlocked) {
		t.Errorf("move over another pair: %v", err)
	}
	if after, _ := os.ReadFile(m.Paths.CredentialsPath()); !bytes.Equal(after, before) {
		t.Error("the file changed")
	}

	// The same pair (an earlier move that did not get to write): reused.
	st.Delete(KeysID("default"))
	same, _ := json.Marshal(StaticKeys{Profile: "default", AccessKeyID: fakeKeyID(), SecretAccessKey: fakeSecret()})
	st.Put(KeysID("default"), same)
	p, _ = m.PreviewMove("default")
	if p.Blocked != "" || !p.Reuse {
		t.Fatalf("reuse: %+v", p)
	}
	if _, _, err := m.Move("default", p.Confirm); err != nil {
		t.Fatal(err)
	}
	if after, _ := os.ReadFile(m.Paths.CredentialsPath()); string(after) != movedCredentials() {
		t.Errorf("after reuse:\n%s", after)
	}

	// Forget refuses while the profile reads them; works once restored.
	if _, err := m.Forget("default"); !errors.Is(err, ErrKeysInUse) {
		t.Errorf("forget in use: %v", err)
	}
}

// badReadStore stores, but reads back something else.
type badReadStore struct{ store.Store }

func (s badReadStore) Get(id string) ([]byte, error) {
	b, err := s.Store.Get(id)
	if err != nil {
		return nil, err
	}
	var k StaticKeys
	json.Unmarshal(b, &k)
	k.SecretAccessKey += "x"
	return json.Marshal(k)
}

func TestMoveKeysReadBackFails(t *testing.T) {
	for _, fail := range []bool{false, true} {
		m, st := newMover(t, keysCredentials())
		before, _ := os.ReadFile(m.Paths.CredentialsPath())
		p, err := m.PreviewMove("default")
		if err != nil || p.Blocked != "" {
			t.Fatal(err, p.Blocked)
		}
		// The move reads back something else, or cannot read at all.
		m.Store = badReadStore{Store: st}
		if fail {
			m.Store = &failAfterPut{Store: st}
		}
		_, _, err = m.Move("default", p.Confirm)
		if err == nil || !strings.Contains(err.Error(), "could not be read back") || !strings.Contains(err.Error(), "nothing was written") {
			t.Fatalf("fail=%v: %v", fail, err)
		}
		noSecret(t, "error", err.Error())
		if after, _ := os.ReadFile(m.Paths.CredentialsPath()); !bytes.Equal(after, before) {
			t.Errorf("fail=%v: the file was written", fail)
		}
		if list, _ := m.Paths.History(); len(list) != 0 {
			t.Errorf("fail=%v: history %v", fail, list)
		}
		if _, err := os.Stat(m.Paths.BackupDir()); err == nil {
			t.Errorf("fail=%v: a backup was made", fail)
		}
	}
}

// failAfterPut reads normally until something is put, then fails.
type failAfterPut struct {
	store.Store
	put bool
}

func (s *failAfterPut) Put(id string, b []byte) error {
	s.put = true
	return s.Store.Put(id, b)
}

func (s *failAfterPut) Get(id string) ([]byte, error) {
	if s.put {
		return nil, errors.New("keychain read failed")
	}
	return s.Store.Get(id)
}

func TestMoveKeysStale(t *testing.T) {
	m, st := newMover(t, keysCredentials())
	p, _ := m.PreviewMove("default")
	os.WriteFile(m.Paths.CredentialsPath(), []byte(keysCredentials()+"\n[new]\nregion = x\n"), 0o600)
	_, fresh, err := m.Move("default", p.Confirm)
	if !errors.Is(err, ErrStale) || fresh.Confirm == "" || fresh.Confirm == p.Confirm {
		t.Fatalf("stale: %v %+v", err, fresh)
	}
	if ids, _ := st.List(); len(ids) != 0 {
		t.Errorf("stored %v", ids)
	}
}

func TestMoveKeysBlocked(t *testing.T) {
	cases := map[string]struct{ cred, profile, want string }{
		"no profile": {keysCredentials(), "nope", ""},
		"no keys":    {"[x]\nregion = a\n", "x", "has no access keys"},
		"sso":        {"[s]\naws_access_key_id = AKIAAAAAAAAAAAAAAAAA\naws_secret_access_key = y\nsso_session = corp\n", "s", "through SSO"},
		"process":    {"[p]\naws_access_key_id = AKIAAAAAAAAAAAAAAAAA\naws_secret_access_key = y\ncredential_process = other\n", "p", "credential_process already"},
		"no secret":  {"[n]\naws_access_key_id = AKIAAAAAAAAAAAAAAAAA\n", "n", "no secret access key"},
		"twice":      {"[d]\naws_access_key_id = AKIAAAAAAAAAAAAAAAAA\naws_secret_access_key = y\naws_secret_access_key = z\n", "d", "more than once"},
		"no binary":  {keysCredentials(), "default", "cannot write a credential_process"},
		"in both":    {keysCredentials(), "both", "in both"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			m, _ := newMover(t, tc.cred)
			if name == "no binary" {
				m.Command, m.CommandErr = CredentialCommand{}, errors.New("a go run binary")
			}
			if name == "in both" {
				os.WriteFile(m.Paths.ConfigPath(), []byte("[profile both]\naws_access_key_id = AKIAAAAAAAAAAAAAAAAA\naws_secret_access_key = q\n"), 0o600)
				os.WriteFile(m.Paths.CredentialsPath(), []byte("[both]\naws_access_key_id = AKIAAAAAAAAAAAAAAAAA\naws_secret_access_key = q\n"), 0o600)
			}
			p, err := m.PreviewMove(tc.profile)
			if tc.want == "" {
				if !errors.Is(err, ErrNoProfile) {
					t.Fatalf("want ErrNoProfile, got %v", err)
				}
				return
			}
			if err != nil || !strings.Contains(p.Blocked, tc.want) {
				t.Errorf("blocked %q (%v), want %q", p.Blocked, err, tc.want)
			}
		})
	}
}

// Keys in the config file move there, in [profile x].
func TestMoveKeysFromConfig(t *testing.T) {
	m, st := newMover(t, "")
	cfg := "[profile ci]\nregion = us-east-1\naws_access_key_id = " + fakeKeyID() + "\naws_secret_access_key = " + fakeSecret() + "\naws_session_token = tok-" + "fake\n"
	os.WriteFile(m.Paths.ConfigPath(), []byte(cfg), 0o600)
	p, err := m.PreviewMove("ci")
	if err != nil || p.Blocked != "" || p.File != m.Paths.ConfigPath() || !p.SessionToken {
		t.Fatalf("preview: %v %+v", err, p)
	}
	if _, _, err := m.Move("ci", p.Confirm); err != nil {
		t.Fatal(err)
	}
	got, _ := os.ReadFile(m.Paths.ConfigPath())
	if want := "[profile ci]\nregion = us-east-1\ncredential_process = \"" + ferryBin + "\" aws credentials ci\n"; string(got) != want {
		t.Errorf("config:\n%s\nwant:\n%s", got, want)
	}
	k, _ := ReadKeys(st, "ci")
	out, _ := CredentialProcessOutput(k)
	want := `{"Version":1,"AccessKeyId":"` + fakeKeyID() + `","SecretAccessKey":"` + fakeSecret() + `","SessionToken":"tok-fake"}`
	if string(out) != want {
		t.Errorf("output %s", out)
	}
}

func TestCredentialProcessOutput(t *testing.T) {
	out, err := CredentialProcessOutput(StaticKeys{Profile: "p", AccessKeyID: fakeKeyID(), SecretAccessKey: fakeSecret()})
	if want := `{"Version":1,"AccessKeyId":"` + fakeKeyID() + `","SecretAccessKey":"` + fakeSecret() + `"}`; err != nil || string(out) != want {
		t.Errorf("%s %v", out, err)
	}
}

func TestCredentialLine(t *testing.T) {
	c := CredentialCommand{Binary: ferryBin}
	for profile, want := range map[string]string{
		"dev":       `"` + ferryBin + `" aws credentials dev`,
		"My Prod":   `"` + ferryBin + `" aws credentials 'My Prod'`,
		"it's":      `"` + ferryBin + `" aws credentials 'it'\''s'`,
		"-dash":     `"` + ferryBin + `" aws credentials -- -dash`,
		"a$b":       `"` + ferryBin + `" aws credentials 'a$b'`,
		"Team.Prod": `"` + ferryBin + `" aws credentials Team.Prod`,
	} {
		line := c.Line(profile)
		if line != want {
			t.Errorf("%q: %s, want %s", profile, line, want)
		}
		if got, ok := CredentialProcessProfile(line); !ok || got != profile {
			t.Errorf("%q: parsed back as %q %v", profile, got, ok)
		}
	}
	c = CredentialCommand{Binary: "/Users/me/my bin/ferrybox", Flags: []string{"-store", "file", "-workspace", "/Users/me/ferrybox dev"}}
	line := c.Line("x")
	if want := `"/Users/me/my bin/ferrybox" aws credentials -store file -workspace '/Users/me/ferrybox dev' x`; line != want {
		t.Errorf("flags: %s", line)
	}
	if got, ok := CredentialProcessProfile(line); !ok || got != "x" {
		t.Errorf("flags parsed: %q %v", got, ok)
	}
	for _, v := range []string{"aws-vault exec x --json", "/bin/thing credentials x", `"/x/ferrybox" aws credentials -store`} {
		if p, ok := CredentialProcessProfile(v); ok {
			t.Errorf("%q read as ferrybox's (%q)", v, p)
		}
	}
}

func TestKeysID(t *testing.T) {
	if KeysID("dev") != "aws-keys:dev" || !store.ValidID(KeysID("dev")) {
		t.Error(KeysID("dev"))
	}
	for _, p := range []string{"Prod", "my prod", "a:b", strings.Repeat("x", 200)} {
		id := KeysID(p)
		if !store.ValidID(id) || !strings.HasPrefix(id, "aws-keys:sha256:") {
			t.Errorf("%q: %s", p, id)
		}
	}
	if KeysID("Prod") == KeysID("prod") {
		t.Error("Prod and prod share an id")
	}
	if MaskKeyID(fakeKeyID()) != "AKIA…WXYZ" || MaskKeyID("short") != "…" {
		t.Error(MaskKeyID(fakeKeyID()))
	}
}

// A hashed id whose item names another profile is refused.
func TestReadKeysOtherProfile(t *testing.T) {
	st := store.NewMemory()
	b, _ := json.Marshal(StaticKeys{Profile: "Other", AccessKeyID: fakeKeyID(), SecretAccessKey: fakeSecret()})
	st.Put(KeysID("Prod"), b)
	if _, err := ReadKeys(st, "Prod"); err == nil {
		t.Error("read another profile's keys")
	}
	st.Put(KeysID("bad"), []byte("not json "+fakeSecret()))
	_, err := ReadKeys(st, "bad")
	if err == nil {
		t.Fatal("read garbage")
	}
	noSecret(t, "error", err.Error())
}

// The routes, the history revert of a move and of a restore, and the log.
func TestKeysRoutesAndRevert(t *testing.T) {
	p := deleteHome(t, keysConfig, keysCredentials())
	st := store.NewMemory()
	var logBuf bytes.Buffer
	w := &Watcher{Paths: p, Secrets: func() (store.Store, error) { return st, nil },
		Self: func() (string, error) { return ferryBin, nil }}
	w.log = slog.New(slog.NewTextHandler(&logBuf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	call := apiServer(t, w)
	w.load(w.log)
	before, _ := os.ReadFile(p.CredentialsPath())

	code, out := call("GET", "/v1/aws/profiles", nil)
	if code != 200 || !strings.Contains(jsonText(out), `"keys":"plaintext"`) {
		t.Errorf("profiles: %d %v", code, out)
	}
	noSecret(t, "GET /v1/aws/profiles", jsonText(out))

	code, out = call("GET", "/v1/aws/profiles/default/keys/move", nil)
	if code != 200 || out["access_key_id"] != "AKIA…WXYZ" {
		t.Fatalf("preview: %d %v", code, out)
	}
	noSecret(t, "preview route", jsonText(out))
	if code, out := call("POST", "/v1/aws/profiles/default/keys/move", map[string]string{"confirm": "x"}); code != 409 || out["preview"] == nil {
		t.Errorf("stale: %d %v", code, out)
	}
	if code, _ := call("GET", "/v1/aws/profiles/nope/keys/move", nil); code != 404 {
		t.Errorf("missing profile: %d", code)
	}
	code, res := call("POST", "/v1/aws/profiles/default/keys/move", map[string]string{"confirm": out["confirm"].(string)})
	if code != 200 || res["done"] != true {
		t.Fatalf("move: %d %v", code, res)
	}
	noSecret(t, "move route", jsonText(res))
	moveID := res["history"].(string)
	if after, _ := os.ReadFile(p.CredentialsPath()); string(after) != movedCredentials() {
		t.Errorf("after:\n%s", after)
	}

	// Revert the move: the plaintext keys come back from the backup; the
	// item stays, and the preview says so.
	code, rp := call("GET", "/v1/aws/config/history/"+moveID+"/revert", nil)
	if code != 200 || rp["unavailable"] != nil {
		t.Fatalf("revert preview: %d %v", code, rp)
	}
	notes, _ := rp["notes"].([]any)
	if len(notes) != 1 || !strings.Contains(notes[0].(string), "ferrybox aws keys forget default") {
		t.Errorf("notes: %v", rp["notes"])
	}
	noSecret(t, "revert preview", jsonText(rp))
	code, rr := call("POST", "/v1/aws/config/history/"+moveID+"/revert", map[string]any{"confirm": rp["confirm"]})
	if code != 200 || rr["reverted"] != true {
		t.Fatalf("revert: %d %v", code, rr)
	}
	if after, _ := os.ReadFile(p.CredentialsPath()); !bytes.Equal(after, before) {
		t.Errorf("after revert:\n%s", after)
	}
	if _, err := st.Get(KeysID("default")); err != nil {
		t.Errorf("the item went with the revert: %v", err)
	}

	// Move again (reusing the item), then restore through the route.
	_, out = call("GET", "/v1/aws/profiles/default/keys/move", nil)
	if out["reuse"] != true {
		t.Errorf("reuse: %v", out)
	}
	if code, res := call("POST", "/v1/aws/profiles/default/keys/move", map[string]string{"confirm": out["confirm"].(string)}); code != 200 {
		t.Fatalf("move again: %d %v", code, res)
	}
	_, out = call("GET", "/v1/aws/profiles/default/keys/restore", nil)
	code, res = call("POST", "/v1/aws/profiles/default/keys/restore", map[string]string{"confirm": out["confirm"].(string)})
	if code != 200 || res["done"] != true {
		t.Fatalf("restore: %d %v", code, res)
	}
	noSecret(t, "restore route", jsonText(res))
	restoreID := res["history"].(string)

	// Reverting the restore would lose the keys: the item is gone.
	_, rp = call("GET", "/v1/aws/config/history/"+restoreID+"/revert", nil)
	if u, _ := rp["unavailable"].(string); !strings.Contains(u, "would lose them") {
		t.Errorf("revert of a restore: %v", rp)
	}
	// With the item back, it can be reverted, and says so.
	b, _ := json.Marshal(StaticKeys{Profile: "default", AccessKeyID: fakeKeyID(), SecretAccessKey: fakeSecret()})
	st.Put(KeysID("default"), b)
	_, rp = call("GET", "/v1/aws/config/history/"+restoreID+"/revert", nil)
	if rp["unavailable"] != nil || !strings.Contains(jsonText(rp["notes"]), "reads its keys from") {
		t.Errorf("revert of a restore with the item: %v", rp)
	}

	code, hist := call("GET", "/v1/aws/config/history", nil)
	if code != 200 {
		t.Fatal(code)
	}
	noSecret(t, "history route", jsonText(hist))
	noSecret(t, "log", logBuf.String())
	if !strings.Contains(logBuf.String(), "action=move profile=default") {
		t.Errorf("log:\n%s", logBuf.String())
	}
}
