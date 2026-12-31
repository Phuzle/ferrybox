package apps

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// T-116 must 1: an app of only data services has a version file with no
// services; the helper starts no version for it (compose would refuse "no
// service selected") and does not wait for one.
func TestOnlyDataVersion(t *testing.T) {
	model := `{"services":{"db":{"image":"postgres:17","volumes":[{"type":"volume","source":"data","target":"/var/lib/postgresql/data"}]}},"volumes":{"data":{}}}`
	pin := ImagePin{Service: "db", Ref: "postgres:17", Digest: "sha256:" + strings.Repeat("a", 64)}
	c, err := Copy(ComposeInput{App: "pg", Environment: "production", Version: 1, Model: []byte(model),
		Services: []Service{{Name: "db", Kind: KindData}}, Images: map[string]ImagePin{"db": pin}})
	if err != nil || len(c.Refused) > 0 {
		t.Fatalf("%v %q", err, c.Refused)
	}
	if c.Data == "" || c.Version == "" {
		t.Fatalf("data %q version %q", c.Data, c.Version)
	}
	e := t.TempDir()
	for v, text := range map[string]string{"1": c.Version, "2": strings.Replace(c.Version, `"services": {}`, `"services": {"web": {}}`, 1)} {
		_ = os.MkdirAll(filepath.Join(e, "versions", v), 0o700)
		if err := os.WriteFile(filepath.Join(e, "versions", v, "compose.yaml"), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	fns := helperFuncs(t, "only_data", "up_version")
	out := runSh(t, "e="+e+" app=pg env=production\nwatch() { echo \"ran $*\"; }\n"+fns+
		"only_data 1 && echo one-only-data\nonly_data 2 || echo two-has-services\nup_version 1; up_version 2\n")
	for _, want := range []string{"one-only-data", "two-has-services", "docker compose -p pg_production_v2"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if strings.Contains(out, "pg_production_v1") {
		t.Errorf("version 1 has no services and was started:\n%s", out)
	}
}
