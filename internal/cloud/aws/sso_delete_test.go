package aws

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeTunnels stands in for the SSM forwards.
type fakeTunnels struct {
	mu    sync.Mutex
	list  []Tunnel
	calls []string
}

func (f *fakeTunnels) AWSTunnels(context.Context) ([]Tunnel, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.list), nil
}

func (f *fakeTunnels) SwitchTunnels(_ context.Context, ids []int64, on bool, why string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, id := range ids {
		for i := range f.list {
			if f.list[i].ID == id {
				f.list[i].Enabled = on
				f.list[i].State = map[bool]string{true: "starting", false: "off"}[on]
			}
		}
		f.calls = append(f.calls, fmt.Sprintf("%s %d: %s", map[bool]string{true: "on", false: "off"}[on], id, why))
	}
	return nil
}

// deleteConfig has two SSO sessions; corp has two profiles (one the
// user's), other has one.
var deleteConfig = `# top comment, keep
[default]
region = eu-west-1

` + Marker + `
[profile corp-dev]
sso_session = corp
sso_account_id = 111111111111
sso_role_name = Dev
region = eu-west-1

# about corp-ops
[profile corp-ops]
sso_session = corp
sso_account_id = 222222222222
sso_role_name = Ops

[profile other-dev]
sso_session = other
sso_account_id = 333333333333
sso_role_name = Dev

` + Marker + `
[sso-session corp]
sso_start_url = https://corp.awsapps.com/start
sso_region = eu-west-1
sso_registration_scopes = sso:account:access

# keep: about other
[sso-session other]
sso_start_url = https://other.awsapps.com/start
sso_region = us-east-1
`

// afterDelete is deleteConfig without corp and its profiles.
var afterDelete = `# top comment, keep
[default]
region = eu-west-1

# about corp-ops
[profile other-dev]
sso_session = other
sso_account_id = 333333333333
sso_role_name = Dev

# keep: about other
[sso-session other]
sso_start_url = https://other.awsapps.com/start
sso_region = us-east-1
`

func deleteHome(t *testing.T, config, credentials string) Paths {
	t.Helper()
	t.Setenv(ConfigFileEnv, "")
	t.Setenv(CredentialsFileEnv, "")
	p := Paths{Home: t.TempDir()}
	os.MkdirAll(filepath.Join(p.Home, ".aws"), 0o700)
	os.WriteFile(p.ConfigPath(), []byte(config), 0o600)
	if credentials != "" {
		os.WriteFile(p.CredentialsPath(), []byte(credentials), 0o600)
	}
	return p
}

func preview(t *testing.T, call func(string, string, any) (int, map[string]any), name string) map[string]any {
	t.Helper()
	code, out := call("GET", "/v1/aws/sso/"+name+"/delete", nil)
	if code != 200 {
		t.Fatalf("preview %s: %d %v", name, code, out)
	}
	return out
}

func codes(notices any) []string {
	var out []string
	list, _ := notices.([]any)
	for _, n := range list {
		out = append(out, n.(map[string]any)["code"].(string))
	}
	return out
}

func TestDeletePreviewBlocks(t *testing.T) {
	p := deleteHome(t, deleteConfig+"\n[profile chained]\nrole_arn = arn:aws:iam::444444444444:role/X\nsource_profile = corp-ops\n", "[corp-dev]\nregion = eu-west-1\n")
	w := &Watcher{Paths: p}
	call := apiServer(t, w)
	w.load(fakeHost{}.Logger())
	p.SaveSettings(Settings{DefaultProfile: "corp-dev"})
	w.mu.Lock()
	w.logins = map[string]*loginState{"corp": {Session: "corp", Running: true}}
	w.mu.Unlock()

	out := preview(t, call, "corp")
	got := codes(out["blocked"])
	for _, want := range []string{BlockSignInRunning, BlockDefaultProfile, BlockDependents, BlockCredentials} {
		if !slices.Contains(got, want) {
			t.Errorf("blocked %v lacks %s", got, want)
		}
	}
	if b := out["blocked"].([]any)[0].(map[string]any); b["action"] != "cancel_sign_in" {
		t.Errorf("the sign-in blocker offers no cancel: %v", b)
	}
	// Blocked: DELETE refuses even with the right token, and writes nothing.
	before, _ := os.ReadFile(p.ConfigPath())
	if code, res := call("DELETE", "/v1/aws/sso/corp", map[string]any{"confirm": out["confirm"]}); code != http.StatusConflict || res["preview"] == nil {
		t.Errorf("blocked delete: %d %v", code, res)
	}
	if after, _ := os.ReadFile(p.ConfigPath()); string(after) != string(before) {
		t.Error("a blocked delete wrote the file")
	}
	// The other session is not blocked by corp's dependents.
	if got := codes(preview(t, call, "other")["blocked"]); len(got) != 0 {
		t.Errorf("other: blocked %v", got)
	}

	// Lines the AWS CLI refuses block it too.
	os.WriteFile(p.ConfigPath(), []byte(deleteConfig+"[sso-session other]\nsso_region = x\n"), 0o600)
	if got := codes(preview(t, call, "other")["blocked"]); !slices.Contains(got, BlockConfigWarnings) {
		t.Errorf("warnings: blocked %v", got)
	}
	if code, _ := call("GET", "/v1/aws/sso/nope/delete", nil); code != http.StatusNotFound {
		t.Errorf("unknown session: %d", code)
	}
}

func TestDeleteSSOSession(t *testing.T) {
	p := deleteHome(t, deleteConfig, "")
	tun := &fakeTunnels{list: []Tunnel{
		{ID: 1, Title: "orders db", Profile: "corp-dev", State: "connected", Enabled: true},
		{ID: 2, Title: "cache", Profile: "corp-ops", State: "retrying", Enabled: true},
		{ID: 3, Title: "old", Profile: "corp-ops", State: "off"},
		{ID: 4, Title: "elsewhere", Profile: "other-dev", State: "connected", Enabled: true},
	}}
	var forgot []string
	w := &Watcher{Paths: p, Tunnels: tun, OnProfilesRemoved: func(ps []string) { forgot = ps }}
	call := apiServer(t, w)
	w.load(fakeHost{}.Logger())
	writeToken(t, p, "corp", fakeToken(), time.Now().Add(time.Hour).UTC().Format(time.RFC3339))
	c, _ := Load(p)
	dev, _ := c.Profile("corp-dev")
	role := p.RoleCachePath(dev)
	os.MkdirAll(filepath.Dir(role), 0o700)
	os.WriteFile(role, []byte(`{}`), 0o600)

	out := preview(t, call, "corp")
	if len(out["blocked"].([]any)) != 0 || out["signed_in"] != true || out["confirm_name"] != true || out["owner"] != "ferrybox" {
		t.Fatalf("preview: %v", out)
	}
	eff := codes(out["effects"])
	for _, want := range []string{EffectSignOut, EffectRemoveProfiles, EffectStopTunnels, EffectUnlinkTunnels, EffectDropCache, EffectBackup} {
		if !slices.Contains(eff, want) {
			t.Errorf("effects %v lack %s", eff, want)
		}
	}
	if slices.Contains(eff, EffectNotFerrybox) {
		t.Error("ferrybox's session warned as the user's")
	}
	if fw := out["forwards"].([]any); len(fw) != 3 {
		t.Errorf("forwards: %v", fw)
	}

	// No token, or one from before a change: 409 with a fresh preview.
	if code, res := call("DELETE", "/v1/aws/sso/corp", map[string]any{}); code != http.StatusConflict || res["preview"] == nil {
		t.Errorf("no token: %d %v", code, res)
	}
	old := out["confirm"]
	tun.mu.Lock()
	tun.list[2].Enabled = true
	tun.mu.Unlock()
	code, res := call("DELETE", "/v1/aws/sso/corp", map[string]any{"confirm": old})
	if code != http.StatusConflict || res["preview"] == nil {
		t.Fatalf("stale token: %d %v", code, res)
	}
	fresh := res["preview"].(map[string]any)
	if fresh["confirm"] == old {
		t.Error("the fresh preview has the old token")
	}
	tun.mu.Lock()
	tun.list[2].Enabled = false
	tun.mu.Unlock()
	// A tunnel's state alone does not make the token stale.
	tun.mu.Lock()
	tun.list[1].State = "starting"
	tun.mu.Unlock()

	code, res = call("DELETE", "/v1/aws/sso/corp", map[string]any{"confirm": old})
	if code != 200 || res["deleted"] != true || res["signed_out"] != true {
		t.Fatalf("delete: %d %v", code, res)
	}
	if got, _ := os.ReadFile(p.ConfigPath()); string(got) != afterDelete {
		t.Errorf("config after delete:\n%s\nwant:\n%s", got, afterDelete)
	}
	backup, _ := res["backup"].(string)
	if b, _ := os.ReadFile(backup); string(b) != deleteConfig {
		t.Errorf("backup %q: %q", backup, b)
	}
	if st := res["stopped_forwards"].([]any); len(st) != 2 {
		t.Errorf("stopped: %v", st)
	}
	if len(tun.calls) != 2 || !strings.HasPrefix(tun.calls[0], "off 1:") || !strings.HasPrefix(tun.calls[1], "off 2:") {
		t.Errorf("tunnel calls: %v", tun.calls)
	}
	if tun.list[3].Enabled != true {
		t.Error("another session's tunnel was switched off")
	}
	for _, f := range []string{p.TokenPath("corp"), role} {
		if _, err := os.Stat(f); !os.IsNotExist(err) {
			t.Errorf("%s still there", f)
		}
	}
	if !slices.Equal(forgot, []string{"corp-dev", "corp-ops"}) {
		t.Errorf("cache forgot %v", forgot)
	}

	// The history has it, with what it did.
	list, _ := p.History()
	if len(list) != 1 || list[0].Action != "sso.delete" || list[0].ID != res["history"] ||
		list[0].Summary != "Deleted SSO session corp: removed 2 profiles, stopped 2 tunnels, signed out" ||
		len(list[0].Tunnels) != 3 || list[0].Backup != backup || !slices.Equal(list[0].SignedOut, []string{"corp"}) {
		t.Fatalf("history: %+v", list)
	}
	if code, _ := call("GET", "/v1/aws/sso/corp/delete", nil); code != http.StatusNotFound {
		t.Errorf("deleted session still previews: %d", code)
	}

	// Revert it: the session and profiles come back, the tunnels that were
	// on are switched on again, the sign-out cannot be undone.
	code, rp := call("GET", "/v1/aws/config/history/"+list[0].ID+"/revert", nil)
	if code != 200 || rp["unavailable"] != nil {
		t.Fatalf("revert preview: %d %v", code, rp)
	}
	var added []string
	for _, ch := range rp["changes"].([]any) {
		m := ch.(map[string]any)
		if m["change"] != Added {
			t.Errorf("revert change %v", m)
		}
		added = append(added, m["kind"].(string)+" "+m["name"].(string))
	}
	if !slices.Equal(added, []string{"profile corp-dev", "profile corp-ops", "sso-session corp"}) {
		t.Errorf("revert adds %v", added)
	}
	restore := map[float64]bool{}
	for _, x := range rp["tunnels"].([]any) {
		m := x.(map[string]any)
		restore[m["id"].(float64)] = m["restore"].(bool)
	}
	if !restore[1] || !restore[2] || restore[3] {
		t.Errorf("tunnels to restore: %v", restore)
	}
	if cu := rp["cannot_undo"].([]any); len(cu) == 0 || !strings.Contains(cu[0].(string), "sign in to corp again") {
		t.Errorf("cannot undo: %v", cu)
	}
	if cf := rp["conflicts"].([]any); len(cf) != 0 {
		t.Errorf("conflicts: %v", cf)
	}
	tun.calls = nil
	code, rr := call("POST", "/v1/aws/config/history/"+list[0].ID+"/revert", map[string]any{"confirm": rp["confirm"], "restore_forwards": true})
	if code != 200 || rr["reverted"] != true || len(rr["restored_forwards"].([]any)) != 2 {
		t.Fatalf("revert: %d %v", code, rr)
	}
	if got, _ := os.ReadFile(p.ConfigPath()); string(got) != deleteConfig {
		t.Errorf("config after revert:\n%s", got)
	}
	if !tun.list[0].Enabled || !tun.list[1].Enabled || tun.list[2].Enabled {
		t.Errorf("tunnels after revert: %+v", tun.list)
	}
	// The revert is in the history too, and can itself be reverted.
	list, _ = p.History()
	if len(list) != 2 || list[0].Action != "revert" || list[0].RevertOf != list[1].ID || list[0].ID != rr["history"] {
		t.Fatalf("history after revert: %+v", list)
	}
	code, rp = call("GET", "/v1/aws/config/history/"+list[0].ID+"/revert", nil)
	if code != 200 {
		t.Fatalf("preview of the revert: %d %v", code, rp)
	}
	if code, rr = call("POST", "/v1/aws/config/history/"+list[0].ID+"/revert", map[string]any{"confirm": rp["confirm"]}); code != 200 {
		t.Fatalf("revert the revert: %d %v", code, rr)
	}
	if got, _ := os.ReadFile(p.ConfigPath()); string(got) != afterDelete {
		t.Errorf("config after reverting the revert:\n%s", got)
	}
}

// A session the user wrote is deletable, with a warning; one with no
// profiles, tunnels or sign-in needs no typed name.
func TestDeleteYoursPlain(t *testing.T) {
	cfg := "[sso-session mine]\nsso_start_url = https://mine.awsapps.com/start\nsso_region = eu-west-1\n\n[profile keep]\nregion = eu-west-1\n"
	p := deleteHome(t, cfg, "")
	w := &Watcher{Paths: p}
	call := apiServer(t, w)
	w.load(fakeHost{}.Logger())
	out := preview(t, call, "mine")
	if out["owner"] != "yours" || out["confirm_name"] != false || !slices.Contains(codes(out["effects"]), EffectNotFerrybox) {
		t.Fatalf("preview: %v", out)
	}
	if code, res := call("DELETE", "/v1/aws/sso/mine", map[string]any{"confirm": out["confirm"]}); code != 200 || res["signed_out"] != false {
		t.Fatalf("delete: %d %v", code, res)
	}
	if got, _ := os.ReadFile(p.ConfigPath()); string(got) != "[profile keep]\nregion = eu-west-1\n" {
		t.Errorf("config: %q", got)
	}
}
