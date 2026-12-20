package aws

import (
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestSemanticDiff(t *testing.T) {
	from := Parse("c", ConfigKind, []byte(`[default]
region = eu-west-1

[profile dev]
region = us-east-1
sso_session = corp

[profile gone]
region = x

[sso-session corp]
sso_start_url = https://a/start
`))
	to := Parse("c", ConfigKind, []byte(`[profile default]
region = eu-west-1

[profile "dev"]
region = eu-west-2
sso_session = corp
output = json

[sso-session corp]
sso_start_url = https://a/start

[profile new]
region = y
[plugins]
x = 1
`))
	got := SemanticDiff(from, to)
	var short []string
	for _, c := range got {
		short = append(short, c.Change+" "+c.Label())
	}
	want := []string{"changed profile dev", "removed profile gone", "added profile new", "added [plugins]"}
	if !slices.Equal(short, want) {
		t.Fatalf("changes %v, want %v", short, want)
	}
	if f := got[0].Fields; len(f) != 2 || f[0] != (FieldChange{"region", "us-east-1", "eu-west-2"}) || f[1] != (FieldChange{Key: "output", To: "json"}) {
		t.Errorf("fields: %+v", f)
	}
	if s := Summarize(got); s != "Changed profile dev (region, output); removed profile gone; added profile new; added section [plugins]" {
		t.Errorf("summary: %q", s)
	}
	if s := Summarize(nil); s != "No change" {
		t.Errorf("empty summary: %q", s)
	}
	// Secrets never show.
	a := Parse("c", CredentialsKind, []byte("[k]\naws_secret_access_key = one\n"))
	b := Parse("c", CredentialsKind, []byte("[k]\naws_secret_access_key = two\n"))
	if d := SemanticDiff(a, b); len(d) != 1 || d[0].Fields[0].From != Hidden || d[0].Fields[0].To != Hidden {
		t.Errorf("secret: %+v", d)
	}
}

// Every edit through the API leaves an entry; a stale token, a missing
// acknowledgement and an outside edit are handled.
func TestHistoryAndConflicts(t *testing.T) {
	p := deleteHome(t, "# mine\n[default]\nregion = eu-west-1\n", "")
	tun := &fakeTunnels{}
	w := &Watcher{Paths: p, Tunnels: tun}
	call := apiServer(t, w)
	w.load(fakeHost{}.Logger())
	apply := func(path string, body map[string]any) string {
		t.Helper()
		code, out := call("POST", path, body)
		if code != 200 {
			t.Fatalf("preview %s: %d %v", path, code, out)
		}
		body["apply"], body["diff"] = true, out["diff"]
		code, out = call("POST", path, body)
		if code != 200 || out["applied"] != true || out["history"] == "" {
			t.Fatalf("apply %s: %d %v", path, code, out)
		}
		return out["history"].(string)
	}
	original, _ := os.ReadFile(p.ConfigPath())
	sess := map[string]any{"name": "corp", "start_url": "https://corp.awsapps.com/start", "region": "eu-west-1"}
	first := apply("/v1/aws/sso", map[string]any{"session": sess})
	second := apply("/v1/aws/profiles", map[string]any{"profiles": []map[string]any{{"name": "dev", "session": "corp", "account_id": "111111111111", "role_name": "Dev"}}})
	sess["region"] = "us-east-1"
	third := apply("/v1/aws/sso", map[string]any{"session": sess})

	code, out := call("GET", "/v1/aws/config/history", nil)
	entries, _ := out["entries"].([]any)
	if code != 200 || len(entries) != 3 {
		t.Fatalf("history: %d %v", code, out)
	}
	var actions []string
	for _, e := range entries {
		actions = append(actions, e.(map[string]any)["action"].(string))
	}
	if !slices.Equal(actions, []string{"sso.edit", "profiles.add", "sso.add"}) || entries[0].(map[string]any)["id"] != third {
		t.Errorf("actions %v", actions)
	}
	if s := entries[2].(map[string]any)["summary"]; s != "Added SSO session corp" {
		t.Errorf("summary: %v", s)
	}

	// An edit outside ferrybox, then revert the first change: the two
	// later ones and the outside edit are lost too.
	cur, _ := os.ReadFile(p.ConfigPath())
	os.WriteFile(p.ConfigPath(), append(cur, []byte("\n[profile handmade]\nregion = x\n")...), 0o600)
	code, rp := call("GET", "/v1/aws/config/history/"+first+"/revert", nil)
	if code != 200 {
		t.Fatalf("preview: %d %v", code, rp)
	}
	var kinds []string
	for _, c := range rp["conflicts"].([]any) {
		m := c.(map[string]any)
		k := m["kind"].(string)
		if e, ok := m["entry"].(map[string]any); ok {
			k += " " + e["id"].(string)
		}
		kinds = append(kinds, k)
	}
	if !slices.Equal(kinds, []string{"entry " + second, "entry " + third, "outside"}) {
		t.Errorf("conflicts %v", kinds)
	}
	if !strings.Contains(rp["diff"].(string), "- [profile handmade]") {
		t.Errorf("diff: %v", rp["diff"])
	}
	// Without acknowledging: 409. With a stale token: 409 and a fresh one.
	if code, res := call("POST", "/v1/aws/config/history/"+first+"/revert", map[string]any{"confirm": rp["confirm"]}); code != http.StatusConflict || !strings.Contains(res["error"].(string), "acknowledge") {
		t.Errorf("no acknowledgement: %d %v", code, res)
	}
	os.WriteFile(p.ConfigPath(), append(cur, []byte("\n[profile handmade]\nregion = y\n")...), 0o600)
	code, res := call("POST", "/v1/aws/config/history/"+first+"/revert", map[string]any{"confirm": rp["confirm"], "acknowledge": true})
	if code != http.StatusConflict || res["preview"] == nil {
		t.Fatalf("stale: %d %v", code, res)
	}
	fresh := res["preview"].(map[string]any)
	if code, res = call("POST", "/v1/aws/config/history/"+first+"/revert", map[string]any{"confirm": fresh["confirm"], "acknowledge": true}); code != 200 {
		t.Fatalf("revert: %d %v", code, res)
	}
	if got, _ := os.ReadFile(p.ConfigPath()); string(got) != string(original) {
		t.Errorf("after revert:\n%s", got)
	}
	if code, _ := call("GET", "/v1/aws/config/history/nope/revert", nil); code != http.StatusBadRequest {
		t.Errorf("bad id: %d", code)
	}
	if code, _ := call("GET", "/v1/aws/config/history/20200101T000000Z/revert", nil); code != http.StatusNotFound {
		t.Errorf("unknown id: %d", code)
	}

	// A backup that went makes an entry unavailable.
	e, _ := p.HistoryEntry(second)
	os.Remove(e.Backup)
	if code, rp := call("GET", "/v1/aws/config/history/"+second+"/revert", nil); code != 200 || !strings.Contains(rp["unavailable"].(string), "gone") {
		t.Errorf("no backup: %d %v", code, rp)
	}
}

// Tunnels come back only when they were on, still exist with that profile,
// and the profile is back.
func TestRevertTunnels(t *testing.T) {
	c := &Config{Config: Parse("c", ConfigKind, []byte("[profile now]\nregion = x\n")), Credentials: Parse("k", CredentialsKind, nil)}
	target := []byte("[profile back]\nregion = x\n[profile now]\nregion = x\n")
	e := HistoryEntry{ID: "20260101T000000Z", After: hashOf(c.Config.Bytes()), Tunnels: []HistoryTunnel{
		{ID: 1, Profile: "back", WasOn: true},
		{ID: 2, Profile: "back", WasOn: false},
		{ID: 3, Profile: "back", WasOn: true},
		{ID: 4, Profile: "back", WasOn: true},
		{ID: 5, Profile: "never", WasOn: true},
		{ID: 6, Profile: "back", WasOn: true},
	}}
	p := previewRevert(revertInput{c: c, entry: e, target: target, tunnels: []Tunnel{
		{ID: 1, Profile: "back"}, {ID: 2, Profile: "back"}, {ID: 4, Profile: "now"},
		{ID: 5, Profile: "never"}, {ID: 6, Profile: "back", Enabled: true},
	}})
	var got []string
	for _, rt := range p.Tunnels {
		if rt.Restore {
			got = append(got, "restore")
		} else {
			got = append(got, rt.Reason)
		}
	}
	want := []string{"restore", "it was already switched off", "it was deleted since", "it uses profile now now",
		"profile never does not come back with this revert", "it is switched on already"}
	if !slices.Equal(got, want) {
		t.Errorf("tunnels:\n%q\nwant\n%q", got, want)
	}
}

func TestHistoryRetention(t *testing.T) {
	oldKeep, oldAge := historyKeep, historyMaxAge
	historyKeep, historyMaxAge = 3, 48*time.Hour
	t.Cleanup(func() { historyKeep, historyMaxAge = oldKeep, oldAge })
	p := deleteHome(t, "[default]\nregion = r0\n", "")
	os.MkdirAll(p.BackupDir(), 0o700)
	foreign := filepath.Join(p.BackupDir(), "mine-keep")
	os.WriteFile(foreign, []byte("x"), 0o600)
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var backups []string
	for i := 1; i <= 5; i++ {
		c, _ := Load(p)
		f := c.Config.Clone()
		f.Set("default", "region", "r"+string(rune('0'+i)))
		s, err := c.SaveChange(f, start.Add(time.Duration(i)*time.Minute), Change{})
		if err != nil || s.Entry == nil || s.HistoryErr != nil {
			t.Fatalf("save %d: %v %+v", i, err, s)
		}
		backups = append(backups, s.Backup)
	}
	list, _ := p.History()
	if len(list) != 3 || list[0].Summary != "Changed profile default (region)" {
		t.Fatalf("kept %+v", list)
	}
	for i, b := range backups {
		_, err := os.Stat(b)
		if gone := os.IsNotExist(err); gone != (i < 2) {
			t.Errorf("backup %d gone=%v", i, gone)
		}
	}
	// Too old: a save 3 days on drops all but itself.
	c, _ := Load(p)
	f := c.Config.Clone()
	f.Set("default", "region", "late")
	if _, err := c.SaveChange(f, start.Add(72*time.Hour), Change{Action: "edit"}); err != nil {
		t.Fatal(err)
	}
	if list, _ = p.History(); len(list) != 1 {
		t.Errorf("after the age limit: %d entries", len(list))
	}
	if _, err := os.Stat(foreign); err != nil {
		t.Errorf("a backup ferrybox did not make went: %v", err)
	}
}
