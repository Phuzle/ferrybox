package templates

import (
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/apps"
)

func TestR4CUnlisted(t *testing.T) {
	v := apps.Version{App: "shop", Environment: "production", Number: 3,
		Compose: `{"services":{"web":{"image":"registry.example.com/web:2","entrypoint":["run","--key=entry-pw"],
 "healthcheck":{"test":["CMD-SHELL","redis-cli -a health-pw ping"]},"extra_hosts":["db.private.example=10.0.0.5"],
 "environment":{"HOOK":"${FERRYBOX_URL:-https://shop.private.example}/hook","a.b":"one-value","a-b":"two-value","DB_URL":"${DB}","db.url":"postgres://u:dot-pw@db/x"}}}}`,
		Services: []apps.Service{{Name: "web", Kind: apps.KindWeb, Port: 80}}}
	vars := []apps.Variable{{Name: "DB", Value: "x"}}
	req := SaveRequest{Name: "kit", Title: "Kit", private: []string{"shop.private.example"}}
	f, err := FromVersion(v, vars, req)
	if err != nil {
		t.Fatal(err)
	}
	listed := ""
	for _, k := range f.Kept {
		t.Logf("%+v", k)
		listed += k.Value + "\n"
	}
	for _, s := range []string{"entry-pw", "health-pw", "db.private.example"} {
		if strings.Contains(string(f.Compose), s) && !strings.Contains(listed, s) {
			t.Errorf("%s is kept and not listed", s)
		}
	}
	if strings.Contains(listed, "shop.private.example") && !strings.Contains(string(f.Compose), "shop.private.example") {
		t.Error("HOOK is listed as kept with the domain (looks private, stays as it is), but the file does not have it")
	}
	req.Ask = []string{"a.b", "a-b", "db.url"}
	f, err = FromVersion(v, vars, req)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("%s\n%s", f.Compose, f.Spec)
	c := string(f.Compose)
	if !strings.Contains(c, `"a-b": "${A_B}"`) || !strings.Contains(c, `"a.b": "${A_B_2}"`) {
		t.Error("a.b and a-b are not two questions")
	}
	if strings.Contains(c, "dot-pw") || strings.Contains(c, "one-value") || strings.Contains(c, "two-value") {
		t.Error("an asked value stays in the file")
	}
	if !strings.Contains(c, "${FERRYBOX_URL}/hook") {
		t.Error("HOOK lost the word")
	}
}
