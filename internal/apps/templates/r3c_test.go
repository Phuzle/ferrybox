package templates

import (
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// What stays in the files without being listed in Kept, or although asked for.
func TestR3CSaveSilent(t *testing.T) {
	v := apps.Version{App: "shop", Environment: "production", Number: 3,
		Compose: `{"services":{"web":{"image":"registry.example.com/web:2","command":["serve","--db=postgres://u:cmd-pw@db/x"],
 "labels":{"note":"label-pw"},
 "environment":{"MIXED":"postgres://u:mixed-pw@db/${DB}","spring.datasource.url":"postgres://u:dotted-pw@db/x","PLAIN":"${PLAIN}","REDIS_PASSWORD":"literal-word"}}}}`,
		Services: []apps.Service{{Name: "web", Kind: apps.KindWeb, Port: 80}}}
	vars := []apps.Variable{{Name: "DB", Value: "x"}, {Name: "PLAIN", Value: "v"}}
	f, err := FromVersion(v, vars, SaveRequest{Name: "kit", Title: "Kit"})
	if err != nil {
		t.Fatal(err)
	}
	listed := ""
	var ask []string
	for _, k := range f.Kept {
		listed += k.Name + "=" + k.Value + "\n"
		t.Logf("%+v", k)
		ask = append(ask, k.Name)
	}
	for _, s := range []string{"cmd-pw", "label-pw", "mixed-pw", "dotted-pw", "literal-word"} {
		if strings.Contains(string(f.Compose), s) && !strings.Contains(listed, s) {
			t.Errorf("%s is kept and not listed", s)
		}
	}
	f, err = FromVersion(v, vars, SaveRequest{Name: "kit", Title: "Kit", Ask: ask})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(f.Compose), "dotted-pw") {
		t.Error("spring.datasource.url was ticked as 'ask for it' and its password is still in the saved file")
	}
}

// n8n saved from an app with a domain: does the copy know its own domain?
func TestR3CSaveN8N(t *testing.T) {
	var tp Template
	for _, x := range All() {
		if x.Name == "n8n" {
			tp = x
		}
	}
	f, err := tp.Fill(nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, ds := range [][]apps.Domain{nil, {{Name: "old.example.com", Service: "n8n"}}} {
		compose := apps.FillDomain(f.Inputs.Compose, f.Inputs.Services, ds)
		out, err := FromVersion(apps.Version{App: "flows", Number: 1, Compose: compose, Services: f.Inputs.Services}, nil, SaveRequest{Name: "mine", Title: "Mine", private: []string{"flows", "new.example.com"}})
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("kept %+v", out.Kept)
		if !strings.Contains(string(out.Compose), "FERRYBOX_") {
			t.Errorf("domains %v: the saved template has no domain variable any more: %s", ds, out.Compose)
		}
	}
}
