package templates

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/apps"
	files "github.com/Phuzle/ferrybox/templates"
)

var want = []string{"mysql", "n8n", "postgresql", "redis", "static-site", "uptime-kuma", "web-app", "web-app-db"}

// The check every template must pass: run over all of them.
func TestEveryTemplate(t *testing.T) {
	all := All()
	var names []string
	for _, tp := range all {
		names = append(names, tp.Name)
	}
	if !slices.Equal(names, want) {
		t.Fatalf("templates %v, want %v", names, want)
	}
	for _, tp := range all {
		t.Run(tp.Name, func(t *testing.T) {
			if err := Check(tp); err != nil {
				t.Fatal(err)
			}
			if tp.Saved || len(tp.Kinds) == 0 || tp.Revision == "" {
				t.Fatalf("saved %v, kinds %v, revision %q", tp.Saved, tp.Kinds, tp.Revision)
			}
			f, err := tp.Fill(nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			vars := map[string]bool{}
			for _, v := range f.Variables {
				vars[v.Name] = true
			}
			// What is left of ${…} in the file is read from .env only.
			for _, m := range placeholder.FindAllStringSubmatchIndex(f.Inputs.Compose, -1) {
				if m[0] > 0 && f.Inputs.Compose[m[0]-1] == '$' {
					continue
				}
				if name := f.Inputs.Compose[m[2]:m[3]]; !vars[name] && !apps.IsDomainVariable(name) {
					t.Errorf("the file still reads ${%s}, which is no variable", name)
				}
			}
			for _, s := range f.Inputs.Services {
				if len(s.Volumes) > 0 && s.Parallel {
					t.Errorf("service %s writes to %v but is parallel", s.Name, s.Volumes)
				}
				if s.Kind == apps.KindWeb && (s.Port < 1 || s.Port > 65535) {
					t.Errorf("web service %s has port %d", s.Name, s.Port)
				}
			}
			if len(f.Inputs.Images) != len(f.Inputs.Services) {
				t.Errorf("images %v for services %v", f.Inputs.Images, f.Inputs.Services)
			}
			var parsed map[string]any
			if err := json.Unmarshal([]byte(f.Inputs.Compose), &parsed); err != nil {
				t.Fatalf("the filled file is not JSON: %v", err)
			}
		})
	}
}

func TestWritersAreNotParallel(t *testing.T) {
	for _, name := range []string{"uptime-kuma", "n8n", "postgresql"} {
		tp, _ := Get(name)
		for _, s := range tp.Services {
			if s.Parallel || len(s.Volumes) == 0 {
				t.Errorf("%s/%s: parallel %v, volumes %v", name, s.Name, s.Parallel, s.Volumes)
			}
		}
	}
	// A read-only volume is no write: the static site runs side by side.
	tp, _ := Get("static-site")
	if s := tp.Services[0]; !s.Parallel || len(s.Volumes) != 0 {
		t.Errorf("static site: %+v", s)
	}
}

// edit gives postgresql with its compose file or template.json changed.
func edit(t *testing.T, compose func(map[string]any), spec func(map[string]any)) (Template, error) {
	t.Helper()
	tp, _ := Get("postgresql")
	var c, s map[string]any
	_ = json.Unmarshal([]byte(tp.Compose), &c)
	b, _ := fs.ReadFile(files.FS, "postgresql/template.json")
	_ = json.Unmarshal(b, &s)
	if compose != nil {
		compose(c)
	}
	if spec != nil {
		spec(s)
	}
	cb, _ := json.Marshal(c)
	sb, _ := json.Marshal(s)
	return Parse("postgresql", cb, sb)
}

func db(c map[string]any) map[string]any {
	return c["services"].(map[string]any)["db"].(map[string]any)
}

func TestCheckFails(t *testing.T) {
	cases := map[string]struct {
		compose func(map[string]any)
		spec    func(map[string]any)
		want    string
	}{
		"no health check":   {compose: func(c map[string]any) { delete(db(c), "healthcheck") }, want: "no health check"},
		"health check NONE": {compose: func(c map[string]any) { db(c)["healthcheck"] = map[string]any{"test": []any{"NONE"}} }, want: "no health check"},
		"disabled":          {compose: func(c map[string]any) { db(c)["healthcheck"] = map[string]any{"disable": true} }, want: "no health check"},
		"no digest":         {compose: func(c map[string]any) { db(c)["image"] = "postgres:17.12-alpine" }, want: "not pinned"},
		"no tag":            {compose: func(c map[string]any) { db(c)["image"] = "postgres@sha256:" + strings.Repeat("a", 64) }, want: "not pinned"},
		"latest":            {compose: func(c map[string]any) { db(c)["image"] = "postgres:latest@sha256:" + strings.Repeat("a", 64) }, want: "floating tag"},
		"stable":            {compose: func(c map[string]any) { db(c)["image"] = "postgres:stable@sha256:" + strings.Repeat("a", 64) }, want: "floating tag"},
		"one processor": {spec: func(s map[string]any) {
			delete(s["platforms"].(map[string]any)["db"].(map[string]any), "linux/arm64")
		}, want: "no digest for linux/arm64"},
		"no licence": {spec: func(s map[string]any) { delete(s["about"].(map[string]any), "license") }, want: "no licence"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			tp, err := edit(t, c.compose, c.spec)
			if err != nil {
				t.Fatal(err)
			}
			if err := Check(tp); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Check = %v, want %q", err, c.want)
			}
		})
	}
	// The user's own image needs a default with a fixed version.
	tp, _ := Get("web-app")
	for i, q := range tp.Questions {
		if q.Name == "IMAGE" {
			tp.Questions[i].Default = "nginx:latest"
		}
	}
	if err := Check(tp); err == nil || !strings.Contains(err.Error(), "no fixed version") {
		t.Fatalf("Check = %v", err)
	}
}

func TestParseRefuses(t *testing.T) {
	cases := map[string]struct {
		compose func(map[string]any)
		spec    func(map[string]any)
		want    string
	}{
		"host folder":      {compose: func(c map[string]any) { db(c)["volumes"] = []any{"/srv/pg:/var/lib/postgresql/data"} }, want: "host folder"},
		"ports":            {compose: func(c map[string]any) { db(c)["ports"] = []any{"5432:5432"} }, want: "ports is not for templates"},
		"privileged":       {compose: func(c map[string]any) { db(c)["privileged"] = true }, want: "privileged"},
		"unknown variable": {compose: func(c map[string]any) { db(c)["environment"].(map[string]any)["X"] = "${NOPE}" }, want: "${NOPE}"},
		"unused question": {spec: func(s map[string]any) {
			s["questions"] = append(s["questions"].([]any), map[string]any{"name": "EXTRA", "label": "Extra"})
		}, want: "EXTRA is not used"},
		"no kind":        {spec: func(s map[string]any) { s["services"] = map[string]any{} }, want: "no kind"},
		"unknown field":  {spec: func(s map[string]any) { s["logo_url"] = "x" }, want: "unknown field"},
		"secret in file": {spec: func(s map[string]any) { s["questions"].([]any)[2].(map[string]any)["type"] = "path" }, want: "can't be secret"},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := edit(t, c.compose, c.spec); err == nil || !strings.Contains(err.Error(), c.want) {
				t.Fatalf("Parse = %v, want %q", err, c.want)
			}
		})
	}
}

// nasty are answers that would break a compose file if they were pasted
// into it: quotes, line breaks, ${…}, YAML and JSON.
var nasty = []string{
	`it's "quoted"`,
	"two\nlines\r\nand a\ttab",
	"${HOME}",
	"$${HOME} and $HOME and $(id) and `id`",
	`"}, "privileged": true, "x": {"`,
	"x\n    privileged: true",
	"# not a comment",
	`back\slash`,
}

func TestAnswersCannotBreakOut(t *testing.T) {
	for _, tp := range All() {
		t.Run(tp.Name, func(t *testing.T) {
			plain, err := tp.Fill(nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, q := range tp.Questions {
				for _, v := range nasty {
					f, err := tp.Fill(map[string]string{q.Name: v}, nil)
					if q.Type != "" || q.MadeUp {
						// Written into the file, or letters and digits only.
						if err == nil {
							t.Errorf("%s = %q was taken", q.Name, v)
						}
						continue
					}
					if err != nil {
						t.Fatalf("%s = %q: %v", q.Name, v, err)
					}
					if f.Inputs.Compose != plain.Inputs.Compose {
						t.Fatalf("%s = %q changed the compose file", q.Name, v)
					}
					if got := value(f.Variables, q.Name); got != v {
						t.Fatalf("%s: variable %q, want %q", q.Name, got, v)
					}
				}
			}
		})
	}
}

func TestValuesComposeCantRead(t *testing.T) {
	tp, _ := Get("postgresql")
	for _, v := range []string{`a\'b`, `ends in \`, "nul\x00"} {
		if _, err := tp.Fill(map[string]string{"POSTGRES_USER": v}, nil); err == nil {
			t.Errorf("%q was taken", v)
		}
	}
	if _, err := tp.Fill(map[string]string{"NOPE": "x"}, nil); err == nil {
		t.Error("an answer to no question was taken")
	}
}

func TestTypedAnswers(t *testing.T) {
	tp, _ := Get("web-app")
	f, err := tp.Fill(map[string]string{"IMAGE": "ghcr.io/example/shop:1.4", "PORT": "8080", "HEALTH_PATH": "/up"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(f.Inputs.Compose, `"image": "ghcr.io/example/shop:1.4"`) || !strings.Contains(f.Inputs.Compose, "127.0.0.1:8080/up") {
		t.Fatalf("compose:\n%s", f.Inputs.Compose)
	}
	if f.Inputs.Services[0].Port != 8080 || f.Inputs.Images[0].Ref != "ghcr.io/example/shop:1.4" || f.Inputs.Images[0].Digest != "" {
		t.Fatalf("services %+v images %+v", f.Inputs.Services, f.Inputs.Images)
	}
	if f.Answers["IMAGE"] != "ghcr.io/example/shop:1.4" || len(f.Variables) != 0 {
		t.Fatalf("answers %v variables %v", f.Answers, f.Variables)
	}
	for q, bad := range map[string][]string{
		"IMAGE":       {"Shop:1", "shop:1 --privileged", "shop:${X}", "-shop", "shop:1\n", "a@sha256:12"},
		"PORT":        {"0", "65536", "080", "80 ", "8o", "-1"},
		"HEALTH_PATH": {"up", "/a b", "/a;id", "/$(id)", "/a\"b", "/a'b", "/a&b"},
	} {
		for _, v := range bad {
			if _, err := tp.Fill(map[string]string{q: v}, nil); err == nil {
				t.Errorf("%s = %q was taken", q, v)
			}
		}
	}
	// A later version needs only the answers kept with the app.
	in, err := Source{}.Fetch(context.Background(), apps.SourceRef{Kind: apps.SourceTemplate, Template: "web-app", Answers: f.Answers})
	if err != nil || in.Compose != f.Inputs.Compose {
		t.Fatalf("Fetch: %v", err)
	}
}

func TestMadeUp(t *testing.T) {
	tp, _ := Get("n8n")
	a, err := tp.Fill(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	b, _ := tp.Fill(nil, nil)
	ka, kb := value(a.Variables, "N8N_ENCRYPTION_KEY"), value(b.Variables, "N8N_ENCRYPTION_KEY")
	if len(ka) != 40 || ka == kb || !madeUpGiven.MatchString(ka) {
		t.Fatalf("made up %q and %q", ka, kb)
	}
	for _, v := range a.Variables {
		if v.Name == "N8N_ENCRYPTION_KEY" && !v.Secret {
			t.Fatal("the key is not secret")
		}
	}
	if _, ok := a.Answers["N8N_ENCRYPTION_KEY"]; ok {
		t.Fatal("a made-up secret is in the answers kept with the app")
	}
	if a.Answers["TZ"] != "UTC" {
		t.Fatalf("answers %v", a.Answers)
	}
	given, err := tp.Fill(map[string]string{"N8N_ENCRYPTION_KEY": "Abcdefghijklmnop1234"}, nil)
	if err != nil || value(given.Variables, "N8N_ENCRYPTION_KEY") != "Abcdefghijklmnop1234" {
		t.Fatalf("a given key: %v", err)
	}
	if _, err := madeUp(bytes.NewReader(nil), 32); err == nil {
		t.Fatal("no random bytes gave a value")
	}
}

func TestSecretsAreNotKept(t *testing.T) {
	tp, _ := Get("mysql")
	f, err := tp.Fill(map[string]string{"MYSQL_PASSWORD": "Typedbytheuser1234"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	for name := range f.Answers {
		for _, q := range tp.Questions {
			if q.Name == name && (q.Secret || q.MadeUp) {
				t.Errorf("%s is kept with the app", name)
			}
		}
	}
	if strings.Contains(f.Inputs.Compose, "Typedbytheuser1234") {
		t.Fatal("a secret is in the compose file")
	}
}

func TestSourceAndList(t *testing.T) {
	s := Source{}
	list, err := s.List()
	if err != nil || len(list) != len(want) || list[0].Compose != "" {
		t.Fatalf("list: %d, %v", len(list), err)
	}
	b, _ := json.Marshal(list[0])
	for _, k := range []string{`"name"`, `"title"`, `"what"`, `"kinds"`, `"questions"`} {
		if !bytes.Contains(b, []byte(k)) {
			t.Errorf("the API shape has no %s: %s", k, b)
		}
	}
	tp, _ := Get("redis")
	rev, err := s.Latest(context.Background(), apps.SourceRef{Template: "redis"})
	if err != nil || rev != tp.Revision {
		t.Fatalf("Latest = %q, %v", rev, err)
	}
	if _, err := s.Fetch(context.Background(), apps.SourceRef{Template: "nope"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Fetch nope = %v", err)
	}
}

// With docker compose on this machine: the filled file and .env, written
// as ferrybox writes it, give every answer back unchanged.
func TestComposeReadsAnswersBack(t *testing.T) {
	if _, err := exec.LookPath("docker"); err != nil {
		t.Skip("no docker")
	}
	if exec.Command("docker", "compose", "version").Run() != nil {
		t.Skip("no docker compose")
	}
	tp, _ := Get("postgresql")
	v := strings.Join(nasty, " | ")
	f, err := tp.Fill(map[string]string{"POSTGRES_USER": v, "POSTGRES_DB": "it's ${HOME}\nok"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "compose.yaml"), []byte(f.Inputs.Compose), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte(envFile(f.Variables)), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("docker", "compose", "--project-directory", dir, "-p", "fbx-template-test", "config", "--format", "json")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("docker compose config: %v: %s", err, stderr.String())
	}
	var m struct {
		Services map[string]struct {
			Environment map[string]string `json:"environment"`
			Privileged  bool              `json:"privileged"`
		} `json:"services"`
	}
	if err := json.Unmarshal(out, &m); err != nil {
		t.Fatal(err)
	}
	// config prints a compose file again, so a $ in a value is $$ there.
	env := map[string]string{}
	for k, x := range m.Services["db"].Environment {
		env[k] = strings.ReplaceAll(x, "$$", "$")
	}
	if env["POSTGRES_USER"] != v || env["POSTGRES_DB"] != "it's ${HOME}\nok" || m.Services["db"].Privileged || len(m.Services) != 1 {
		t.Fatalf("compose read back %q / %q", env["POSTGRES_USER"], env["POSTGRES_DB"])
	}
}

// envFile is .env as internal/apps writes it (part 4): single quotes, '
// as \'.
func envFile(vars []apps.VariableChange) string {
	var b strings.Builder
	for _, v := range vars {
		b.WriteString(v.Name + "='" + strings.ReplaceAll(v.Value, "'", `\'`) + "'\n")
	}
	return b.String()
}

func value(vars []apps.VariableChange, name string) string {
	for _, v := range vars {
		if v.Name == name {
			return v.Value
		}
	}
	return "<none>"
}
