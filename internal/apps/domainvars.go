package apps

import "strings"

// Domain variables (T-116 should 12): a file may write ${FERRYBOX_DOMAIN}
// and ${FERRYBOX_URL} where an app needs its public address (n8n's webhook
// address). Each plan fills them from the environment's domains as they are
// then: the first domain of the first web service, and its address with
// https (http for an HTTP-only domain). Without a domain both are empty. A
// later domain change reaches the app with the next deployment.
const (
	VarDomain = "FERRYBOX_DOMAIN"
	VarURL    = "FERRYBOX_URL"
)

// IsDomainVariable: name is one ferrybox fills, not a question or a variable.
func IsDomainVariable(name string) bool { return name == VarDomain || name == VarURL }

// FillDomain writes the domain variables into a compose file's text.
func FillDomain(compose string, services []Service, domains []Domain) string {
	if !strings.Contains(compose, "${FERRYBOX_") {
		return compose
	}
	name, url := "", ""
	for _, s := range services {
		if s.Kind != KindWeb {
			continue
		}
		for _, d := range domains {
			if d.RedirectTo == "" && (d.Service == s.Name || d.Service == "") {
				name, url = d.Name, "https://"+d.Name
				if d.HTTP {
					url = "http://" + d.Name
				}
				break
			}
		}
		break
	}
	return strings.NewReplacer("${"+VarDomain+"}", name, "${"+VarURL+"}", url).Replace(compose)
}
