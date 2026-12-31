package templates

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/apps"
)

func TestRev116EveryTemplateCopies(t *testing.T) {
	for _, tp := range All() {
		f, err := tp.Fill(nil, nil)
		if err != nil {
			t.Fatal(err)
		}
		pins := map[string]apps.ImagePin{}
		for _, p := range f.Inputs.Images {
			if p.Digest == "" {
				p.Digest = "sha256:" + strings.Repeat("a", 64)
			}
			pins[p.Service] = p
		}
		// What "docker compose config" makes of the short volume form.
		var m map[string]any
		_ = json.Unmarshal([]byte(f.Inputs.Compose), &m)
		for _, sv := range m["services"].(map[string]any) {
			sm := sv.(map[string]any)
			vs, _ := sm["volumes"].([]any)
			for i, v := range vs {
				if short, ok := v.(string); ok {
					a := strings.Split(short, ":")
					vs[i] = map[string]any{"type": "volume", "source": a[0], "target": a[1]}
				}
			}
		}
		b, _ := json.Marshal(m)
		f.Inputs.Compose = string(b)
		c, err := apps.Copy(apps.ComposeInput{App: "x", Environment: "production", Version: 1, Model: []byte(f.Inputs.Compose), Services: f.Inputs.Services, Images: pins})
		if err != nil {
			t.Errorf("%s: %v", tp.Name, err)
			continue
		}
		if len(c.Refused) > 0 {
			t.Errorf("%s can't be deployed", tp.Name)
		}
		t.Logf("%s refused=%q warnings=%q", tp.Name, c.Refused, c.Warnings)
	}
}

func TestRev116SaveKeeps(t *testing.T) {
	v := apps.Version{App: "shop", Environment: "production", Number: 3,
		Compose:  `{"services":{"web":{"image":"registry.example.com/web:2","environment":{"DATABASE_URL":"${DATABASE_URL}","STRIPE":"${STRIPE}","SMTP":"smtp://me:literal-pw@mail.private.example","SITE":"${SITE}","P":"${P:-default-pw}"}}}}`,
		Services: []apps.Service{{Name: "web", Kind: apps.KindWeb, Port: 80}}}
	f, err := FromVersion(v, []apps.Variable{{Name: "DATABASE_URL", Value: "postgres://u:plain-pw@db/x"}, {Name: "STRIPE", Secret: true, Set: true}, {Name: "SITE", Value: "https://shop.private.example"}}, SaveRequest{Name: "kit", Title: "Kit"})
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s\n%s", f.Compose, f.Spec)
	tp, err := Parse("kit", f.Compose, f.Spec)
	if err != nil {
		t.Fatal(err)
	}
	_, err = tp.Fill(map[string]string{"STRIPE": "sk_live_abcdefghijklmnop"}, nil)
	t.Logf("a real key for STRIPE: %v", err)
	if err != nil {
		t.Errorf("STRIPE was not made up: any key is an answer: %v", err)
	}
	// Every kept value is listed; the private ones start as "ask for it".
	ask := map[string]bool{}
	for _, k := range f.Kept {
		ask[k.Name] = k.Ask
	}
	for name, want := range map[string]bool{"DATABASE_URL": true, "SMTP": true, "P": false} {
		if a, ok := ask[name]; !ok || a != want {
			t.Errorf("%s: kept %v, ask %v (want ask %v); kept %+v", name, ok, a, want, f.Kept)
		}
	}
	// Asked for: no default, and the address with a password is not in the file.
	f, err = FromVersion(v, []apps.Variable{{Name: "DATABASE_URL", Value: "postgres://u:plain-pw@db/x"}}, SaveRequest{Name: "kit", Title: "Kit", Ask: []string{"DATABASE_URL", "SMTP"}})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(f.Compose)+string(f.Spec), "plain-pw") || strings.Contains(string(f.Compose)+string(f.Spec), "literal-pw") {
		t.Errorf("asked-for values are kept:\n%s\n%s", f.Compose, f.Spec)
	}
}

func TestRev116BrokenSaved(t *testing.T) {
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "half"), 0o700); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(filepath.Join(dir, "half", "template.json"), []byte("{"), 0o600)
	l, err := Source{Saved: func() ([]Template, error) { return LoadDir(dir) }}.List()
	t.Logf("%d templates, %v", len(l), err)
	var broken *BrokenError
	if len(l) != len(All()) || !errors.As(err, &broken) || len(broken.Broken) != 1 || !strings.HasPrefix(broken.Broken[0], "half:") {
		t.Errorf("one broken saved template: %d templates, %v", len(l), err)
	}
}

// T-116 small: MySQL's user can't be root.
func TestRev116MySQLNotRoot(t *testing.T) {
	for _, tp := range All() {
		if tp.Name != "mysql" {
			continue
		}
		if _, err := tp.Fill(map[string]string{"MYSQL_USER": "Root"}, nil); err == nil || !strings.Contains(err.Error(), "can't be") {
			t.Fatalf("root taken: %v", err)
		}
		if _, err := tp.Fill(map[string]string{"MYSQL_USER": "shop"}, nil); err != nil {
			t.Fatal(err)
		}
		return
	}
	t.Fatal("no mysql template")
}
