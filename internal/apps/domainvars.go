package apps

import (
	"regexp"
	"strings"
)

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
			// As checked (T-122 second a10): lower case, a plain host name;
			// one as typed never goes into the file.
			n := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(d.Name), "."))
			if d.RedirectTo == "" && (d.Service == s.Name || d.Service == "") && domainName.MatchString(n) {
				name, url = n, "https://"+n
				if d.HTTP {
					url = "http://" + n
				}
				break
			}
		}
		break
	}
	// The word stays, with the value as its default (no variable has the
	// name): compose reads the value, the version changes with the domain,
	// and a template saved from it keeps the word (T-122 second c4).
	return strings.NewReplacer("${"+VarDomain+"}", "${"+VarDomain+":-"+name+"}", "${"+VarURL+"}", "${"+VarURL+":-"+url+"}").Replace(compose)
}

// domainName is a host name as a domain check takes it.
var domainName = regexp.MustCompile(`^([a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?\.)+[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)
