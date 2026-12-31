package apps

import "testing"

// T-116 should 12: the domain variables come from the domain as it is now.
func TestFillDomain(t *testing.T) {
	svc := []Service{{Name: "db", Kind: KindData}, {Name: "web", Kind: KindWeb}}
	in := `{"N8N_HOST":"${FERRYBOX_DOMAIN}","WEBHOOK_URL":"${FERRYBOX_URL}"}`
	for _, c := range []struct {
		domains []Domain
		want    string
	}{
		{nil, `{"N8N_HOST":"${FERRYBOX_DOMAIN:-}","WEBHOOK_URL":"${FERRYBOX_URL:-}"}`},
		{[]Domain{{Name: "old.example.com", RedirectTo: "n8n.example.com"}, {Name: "n8n.example.com", Service: "web"}}, `{"N8N_HOST":"${FERRYBOX_DOMAIN:-n8n.example.com}","WEBHOOK_URL":"${FERRYBOX_URL:-https://n8n.example.com}"}`},
		{[]Domain{{Name: "n8n.lan", HTTP: true}}, `{"N8N_HOST":"${FERRYBOX_DOMAIN:-n8n.lan}","WEBHOOK_URL":"${FERRYBOX_URL:-http://n8n.lan}"}`},
	} {
		if got := FillDomain(in, svc, c.domains); got != c.want {
			t.Errorf("%v: %s", c.domains, got)
		}
	}
}
