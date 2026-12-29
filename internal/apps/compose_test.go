package apps

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const digestA = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const digestB = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

// modelShop is what docker compose config --no-interpolate --no-env-resolution
// --format json gives for a web service with a database (compose 5.8).
const modelShop = `{
  "name": "shop_production_data_check",
  "networks": {"default": {"name": "x_default"}, "front": {"name": "x_front"}},
  "services": {
    "db": {
      "image": "postgres:17",
      "environment": {"POSTGRES_PASSWORD": "${DB_PASSWORD:?set it}"},
      "networks": {"default": null},
      "healthcheck": {"test": ["CMD", "pg_isready"], "interval": "2s"},
      "volumes": [{"source": "pg", "target": "/var/lib/postgresql/data", "type": "volume", "volume": {}}]
    },
    "web": {
      "container_name": "foo",
      "depends_on": {"db": {"condition": "service_healthy", "required": true}},
      "environment": {"DB": "postgres://app:${DB_PASSWORD}@db/app", "PRICE": "$$5", "MODE": "${MODE:-prod}"},
      "image": "ghcr.io/example/shop:1.4",
      "networks": {"default": null, "front": null},
      "ports": [{"mode": "ingress", "protocol": "tcp", "published": "8080", "target": 3000}],
      "volumes": [{"source": "uploads", "target": "/app/uploads", "type": "volume", "volume": {}}]
    }
  },
  "volumes": {"pg": {"name": "x_pg"}, "uploads": {"name": "x_uploads"}}
}`

func shopInput() ComposeInput {
	return ComposeInput{App: "shop", Environment: "production", Version: 7, Model: []byte(modelShop),
		Images: map[string]ImagePin{
			"web": {Service: "web", Ref: "ghcr.io/example/shop:1.4", Digest: digestA},
			"db":  {Service: "db", Ref: "postgres:17", Digest: digestB},
		}}
}

func TestCopyShop(t *testing.T) {
	c, err := Copy(shopInput())
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Refused) > 0 {
		t.Fatalf("refused: %v", c.Refused)
	}
	var v, d map[string]any
	if err := json.Unmarshal([]byte(c.Version), &v); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(c.Data), &d); err != nil {
		t.Fatal(err)
	}
	if v["name"] != "shop_production_v7" || d["name"] != "shop_production_data" {
		t.Fatalf("projects: %v %v", v["name"], d["name"])
	}
	web := v["services"].(map[string]any)["web"].(map[string]any)
	db := d["services"].(map[string]any)["db"].(map[string]any)
	if web["image"] != "ghcr.io/example/shop:1.4@"+digestA || db["image"] != "postgres:17@"+digestB {
		t.Fatalf("images: %v %v", web["image"], db["image"])
	}
	if web["container_name"] != "shop_production_web_v7" || db["container_name"] != "shop_production_db" {
		t.Fatalf("names: %v %v", web["container_name"], db["container_name"])
	}
	for _, k := range []string{"ports", "depends_on"} {
		if _, ok := web[k]; ok {
			t.Errorf("web keeps %s", k)
		}
	}
	labels := web["labels"].(map[string]any)
	if labels[LabelApp] != "shop" || labels[LabelEnvironment] != "production" || labels[LabelVersion] != "7" || labels[LabelService] != "web" {
		t.Errorf("labels: %v", labels)
	}
	if _, ok := db["labels"].(map[string]any)[LabelVersion]; ok {
		t.Error("a data container has a version label")
	}
	nets := v["networks"].(map[string]any)["env"].(map[string]any)
	if nets["name"] != "fbx_shop_production" || nets["external"] != true {
		t.Errorf("network: %v", nets)
	}
	vols := v["volumes"].(map[string]any)
	if len(vols) != 1 || vols["uploads"].(map[string]any)["name"] != "shop_production_uploads" || vols["uploads"].(map[string]any)["external"] != true {
		t.Errorf("version volumes: %v", vols)
	}
	if dv := d["volumes"].(map[string]any); len(dv) != 1 || dv["pg"] == nil {
		t.Errorf("data volumes: %v", dv)
	}
	if !slices.Equal(c.Volumes, []string{"pg", "uploads"}) {
		t.Errorf("volumes to make: %v", c.Volumes)
	}
	if !slices.Equal(c.Variables, []string{"DB_PASSWORD", "MODE"}) || !slices.Equal(c.Required, []string{"DB_PASSWORD"}) {
		t.Errorf("variables %v, required %v", c.Variables, c.Required)
	}
	kinds := map[string]Service{}
	for _, s := range c.Services {
		kinds[s.Name] = s
	}
	if kinds["web"].Kind != KindWeb || kinds["web"].Port != 3000 || kinds["web"].Parallel || kinds["db"].Kind != KindData {
		t.Errorf("services: %+v", c.Services)
	}
	if len(c.Changed) < 4 {
		t.Errorf("changed: %v", c.Changed)
	}
	// The same input gives the same text: a version's sum is stable.
	c2, _ := Copy(shopInput())
	if c2.Version != c.Version || c2.Data != c.Data {
		t.Error("two copies differ")
	}
}

func TestCopyRefuses(t *testing.T) {
	cases := map[string]string{
		"socket":     `"volumes": [{"type": "bind", "source": "/var/run/docker.sock", "target": "/var/run/docker.sock"}]`,
		"folder":     `"volumes": [{"type": "bind", "source": "/etc", "target": "/host-etc"}]`,
		"host net":   `"network_mode": "host"`,
		"privileged": `"privileged": true`,
		"pid":        `"pid": "host"`,
		"cap":        `"cap_add": ["SYS_ADMIN"]`,
		"devices":    `"devices": [{"source": "/dev/sda", "target": "/dev/sda"}]`,
		"seccomp":    `"security_opt": ["seccomp:unconfined"]`,
		"api socket": `"use_api_socket": true`,
		"env_file":   `"env_file": [{"path": "/x/.env", "required": true}]`,
		"unknown":    `"gpus": "all"`,
		"replicas":   `"deploy": {"replicas": 3}`,
		"build":      `"build": {"context": "."}, "image": ""`,
		"our label":  `"labels": {"com.phuzle.ferrybox.app": "other"}`,
	}
	for name, extra := range cases {
		t.Run(name, func(t *testing.T) {
			model := `{"services": {"web": {"image": "nginx:1", ` + extra + `}}}`
			c, err := Copy(ComposeInput{App: "a", Environment: "production", Version: 1, Model: []byte(model),
				Images: map[string]ImagePin{"web": {Ref: "nginx:1", Digest: digestA}}})
			if err != nil {
				t.Fatal(err)
			}
			if len(c.Refused) == 0 {
				t.Fatalf("not refused; copy: %s", c.Version)
			}
		})
	}
}

func TestCopyNeedsDigest(t *testing.T) {
	in := shopInput()
	delete(in.Images, "db")
	c, _ := Copy(in)
	if len(c.Refused) == 0 {
		t.Fatal("an image without a digest went through")
	}
}

// TestCopyReadByCompose has the host's docker compose read ferrybox's copy
// back, when this computer has docker compose; it reads files only.
func TestCopyReadByCompose(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker")
	}
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("no docker compose")
	}
	c, err := Copy(shopInput())
	if err != nil || len(c.Refused) > 0 {
		t.Fatal(err, c.Refused)
	}
	dir := t.TempDir()
	env, err := WriteEnv([]EnvEntry{{Name: "DB_PASSWORD", Value: `it's $ecret "x"` + "\nline 2"}})
	if err != nil {
		t.Fatal(err)
	}
	for name, text := range map[string]string{"compose.yaml": c.Version, ".env": env} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	out, err := exec.Command("docker", "compose", "-f", filepath.Join(dir, "compose.yaml"), "config", "--format", "json").CombinedOutput()
	if err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	var m struct {
		Services map[string]struct {
			Environment map[string]string
		}
	}
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	// compose's own output writes a $ as $$ again.
	got := strings.ReplaceAll(m.Services["web"].Environment["DB"], "$$", "$")
	if want := "postgres://app:it's $ecret \"x\"\nline 2@db/app"; got != want {
		t.Fatalf("DB = %q, want %q", got, want)
	}
}

// Web services beside a data service that holds the only volume: their
// file has no volumes key at all (compose refuses "volumes": null). Found
// by T-122's walk on the test server.
func TestCopyVolumeOnlyInData(t *testing.T) {
	model := `{"name": "x", "services": {
    "db": {"image": "postgres:17", "volumes": [{"source": "pg", "target": "/var/lib/postgresql/data", "type": "volume"}]},
    "web": {"image": "ghcr.io/example/shop:1.4"}
  }, "volumes": {"pg": {}}}`
	c, err := Copy(ComposeInput{App: "shop", Environment: "production", Version: 1, Model: []byte(model),
		Images: map[string]ImagePin{
			"web": {Service: "web", Ref: "ghcr.io/example/shop:1.4", Digest: digestA},
			"db":  {Service: "db", Ref: "postgres:17", Digest: digestB},
		}})
	if err != nil || len(c.Refused) > 0 {
		t.Fatalf("%v %v", err, c.Refused)
	}
	var v, d map[string]any
	if err := json.Unmarshal([]byte(c.Version), &v); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(c.Data), &d); err != nil {
		t.Fatal(err)
	}
	if _, ok := v["volumes"]; ok {
		t.Errorf("the web file has volumes: %s", c.Version)
	}
	if vols, _ := d["volumes"].(map[string]any); vols["pg"] == nil {
		t.Errorf("the data file lacks its volume: %s", c.Data)
	}
}
