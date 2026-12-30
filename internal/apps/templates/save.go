package templates

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/fsperm"
)

// "Save as template" (POST E/save-template) makes a template from an
// environment's live version: its compose file and services, and its
// variables as questions. It never takes a secret value: a secret variable
// becomes a secret question that ferrybox makes up anew for each app, and
// the compose file holds only ${NAME} for it (values live in .env).

// SaveRequest is the body of the route.
type SaveRequest struct {
	Name  string `json:"name"`
	Title string `json:"title"`
	What  string `json:"what,omitempty"`
	// Ask names values that become questions with no answer kept: a
	// variable's value, or a value written in the file (an environment
	// key). The rest are kept as the questions' defaults (T-116 should 7).
	Ask []string `json:"ask,omitempty"`
	// Preview: answer what would be kept, and write nothing.
	Preview bool `json:"preview,omitempty"`
	// Replace: a saved template of this name is replaced; without it a
	// taken name is refused (T-116 should 9).
	Replace bool `json:"replace,omitempty"`

	// madeUp are the secrets ferrybox made up for the app (its template's
	// made-up questions): only those are made up anew (T-116 should 8).
	madeUp []string
	// private are texts that should not travel: the app's name and its
	// domains. A value with one, or with a password in an address, starts
	// as "ask for it".
	private []string
}

// Kept is a value a saved template would keep.
type Kept struct {
	Name  string `json:"name"`
	Value string `json:"value"`
	// Service: the value is written in this service's environment in the
	// file; empty for a variable.
	Service string `json:"service,omitempty"`
	// Ask: it looks private (a password in an address, a domain, the app's
	// name): the dialog starts it as "ask for it".
	Ask bool `json:"ask,omitempty"`
	// CantAsk says why it can't be asked for (it is in the command or a
	// label, or it reads other variables): it stays as it is.
	CantAsk string `json:"cant_ask,omitempty"`
}

// onlyRef is a value that is one ${…} and nothing else: nothing of the app
// is written in it.
var onlyRef = regexp.MustCompile(`^\$\{[^}]*\}$`)

// questionName is the question for an environment key: the key, or one made
// of it when it can't be a variable's name (spring.datasource.url is
// SPRING_DATASOURCE_URL).
func questionName(k string) string {
	if varName.MatchString(k) {
		return k
	}
	b := []byte(strings.ToUpper(k))
	for i, c := range b {
		if !(c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_') {
			b[i] = '_'
		}
	}
	if len(b) == 0 || b[0] >= '0' && b[0] <= '9' {
		b = append([]byte{'_'}, b...)
	}
	return string(b)
}

// plainKeys are a service's settings whose strings say nothing of the app's
// own (names, sizes, times): everything else is listed as kept.
var plainKeys = map[string]bool{"image": true, "expose": true, "volumes": true, "healthcheck_disabled": true, "init": true, "read_only": true,
	"stop_signal": true, "stop_grace_period": true, "pull_policy": true, "platform": true, "mem_limit": true, "memswap_limit": true, "cpus": true,
	"shm_size": true, "tty": true, "stdin_open": true, "ulimits": true, "cap_drop": true, "security_opt": true, "logging": true, "deploy": true}

// allStrings are the strings in a decoded JSON value, keys of maps included.
func allStrings(v any) []string {
	switch x := v.(type) {
	case string:
		return []string{x}
	case []any:
		var out []string
		for _, e := range x {
			out = append(out, allStrings(e)...)
		}
		return out
	case map[string]any:
		var out []string
		for _, k := range slices.Sorted(maps.Keys(x)) {
			out = append(out, k)
			out = append(out, allStrings(x[k])...)
		}
		return out
	}
	return nil
}

// domainDefault is ${FERRYBOX_DOMAIN:-…} or ${FERRYBOX_URL:-…} as FillDomain
// writes it.
var domainDefault = regexp.MustCompile(`\$\{(FERRYBOX_DOMAIN|FERRYBOX_URL)(:?[-?][^}]*)?\}`)

// plainDomain writes the domain words back without the old app's domain.
func plainDomain(v string) string {
	return domainDefault.ReplaceAllString(v, "$${$1}")
}

// words joins a command or a label's list as it reads.
func words(v any) string {
	switch x := v.(type) {
	case string:
		return x
	case []any:
		var w []string
		for _, e := range x {
			if s, ok := e.(string); ok {
				w = append(w, s)
			}
		}
		return strings.Join(w, " ")
	}
	return ""
}

// varName is a name a question can have.
var varName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

// TakenError: a saved template has the name already (409 name_taken).
type TakenError struct{ Name string }

func (e TakenError) Error() string {
	return "A template called " + e.Name + " is saved already: save again with replace to replace it."
}

// passwordInAddress is user:password@ in an address.
var passwordInAddress = regexp.MustCompile(`://[^/@\s:]+:[^/@\s]+@`)

func (r SaveRequest) looksPrivate(v string) bool {
	if passwordInAddress.MatchString(v) {
		return true
	}
	for _, p := range r.private {
		if p != "" && strings.Contains(strings.ToLower(v), strings.ToLower(p)) {
			return true
		}
	}
	return false
}

// Files are a template's two files, and the values they keep.
type Files struct {
	Compose []byte
	Spec    []byte
	Kept    []Kept
}

// Store is what saving needs from the apps store (part 3, T-113): the
// method names and signatures of its Store.
type Store interface {
	EnvironmentID(ctx context.Context, app, env string) (int64, error)
	Environment(ctx context.Context, app, env string) (apps.Environment, error)
	Version(ctx context.Context, environment int64, number int) (apps.Version, error)
	Variables(ctx context.Context, environment int64) ([]apps.Variable, int, error)
}

// The apps store is one.
var _ Store = (*apps.Store)(nil)

// Save makes a template of app/env's live version and writes it into dir
// (the workspace's templates folder), where LoadDir finds it.
func Save(ctx context.Context, st Store, dir, app, env string, req SaveRequest) (Template, error) {
	e, err := st.Environment(ctx, app, env)
	if err != nil {
		return Template{}, err
	}
	if e.Current == 0 {
		return Template{}, errors.New("this environment has no live version yet: deploy it first")
	}
	id, err := st.EnvironmentID(ctx, app, env)
	if err != nil {
		return Template{}, err
	}
	v, err := st.Version(ctx, id, e.Current)
	if err != nil {
		return Template{}, err
	}
	vars, _, err := st.Variables(ctx, id)
	if err != nil {
		return Template{}, err
	}
	req.private = []string{app}
	for _, d := range e.Domains {
		req.private = append(req.private, d.Name)
	}
	f, err := FromVersion(v, vars, req)
	if err != nil {
		return Template{}, err
	}
	if req.Preview {
		return Template{Name: req.Name, Kept: f.Kept}, nil
	}
	if !req.Replace {
		if _, err := os.Stat(filepath.Join(dir, req.Name)); err == nil {
			return Template{}, TakenError{Name: req.Name}
		}
	}
	t, err := SaveDir(dir, req.Name, f)
	t.Kept = f.Kept
	return t, err
}

// varPattern is ${NAME}, ${NAME:-default}, ${NAME-default}, ${NAME:?why}
// or ${NAME?why}, not after a $.
var varPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)(?:(:?[-?+])([^}]*))?\}`)

// ferryboxKeys are what ferrybox's copy of a compose file adds to a
// service; a template leaves them out (ferrybox adds them again).
var ferryboxKeys = []string{"networks", "restart", "container_name", "ports", "env_file", "depends_on", "links"}

// FromVersion makes a saved template's files from a version (ferrybox's
// copy of the compose file, the data file in Written, the services) and
// the environment's variables as the store gives them (no secret values).
func FromVersion(v apps.Version, vars []apps.Variable, req SaveRequest) (Files, error) {
	if !namePattern.MatchString(req.Name) {
		return Files{}, fmt.Errorf("%q can't be a template's name: lower-case letters, digits and -, a letter first", req.Name)
	}
	if _, ok := Get(req.Name); ok {
		return Files{}, fmt.Errorf("%s is the name of a template of ferrybox: choose another", req.Name)
	}
	if strings.TrimSpace(req.Title) == "" {
		return Files{}, errors.New("give the template a title")
	}
	if strings.TrimSpace(req.What) == "" {
		req.What = fmt.Sprintf("Saved from %s (%s), version %d.", v.App, v.Environment, v.Number)
	}
	services := map[string]map[string]any{}
	volumes := map[string]any{}
	read := func(text string) error {
		if strings.TrimSpace(text) == "" {
			return nil
		}
		var f struct {
			Services map[string]map[string]any `json:"services"`
			Volumes  map[string]map[string]any `json:"volumes"`
		}
		if err := json.Unmarshal([]byte(text), &f); err != nil {
			return fmt.Errorf("the version's compose file makes no sense: %w", err)
		}
		maps.Copy(services, f.Services)
		for name := range f.Volumes {
			volumes[name] = map[string]any{} // ferrybox makes it again, for the new app
		}
		return nil
	}
	if err := read(v.Compose); err != nil {
		return Files{}, err
	}
	for _, w := range v.Written {
		if w.Path == "data/compose.yaml" {
			if err := read(w.Content); err != nil {
				return Files{}, err
			}
		}
	}
	if len(services) == 0 {
		return Files{}, errors.New("the version has no services")
	}
	pins := map[string]apps.ImagePin{}
	for _, p := range v.Images {
		pins[p.Service] = p
	}
	var kept []Kept
	// Question names in use: the variables', and those made of keys.
	usedQ, questionOf := map[string]bool{}, map[string]string{}
	for _, x := range vars {
		usedQ[x.Name] = true
	}
	for _, name := range slices.Sorted(maps.Keys(services)) {
		svc := services[name]
		for _, k := range ferryboxKeys {
			delete(svc, k)
		}
		if labels, ok := svc["labels"].(map[string]any); ok {
			for l := range labels {
				if strings.HasPrefix(l, "com.phuzle.ferrybox.") {
					delete(labels, l)
				}
			}
			if len(labels) == 0 {
				delete(svc, "labels")
			}
			// What a label says is kept as it is (T-122 second c3).
			for _, l := range slices.Sorted(maps.Keys(labels)) {
				if v := plainDomain(words(labels[l])); v != "" {
					kept = append(kept, Kept{Name: "labels." + l, Value: v, Service: name, Ask: req.looksPrivate(v), CantAsk: "It is a label: it stays as it is."})
				}
			}
		}
		// Every other string of the service that is not a plain setting
		// ferrybox knows is listed (T-122 third): no field is forgotten.
		for _, key := range slices.Sorted(maps.Keys(svc)) {
			if _, isMap := svc["labels"].(map[string]any); plainKeys[key] || key == "environment" || key == "labels" && isMap {
				continue
			}
			if v := plainDomain(strings.Join(allStrings(svc[key]), " ")); v != "" {
				kept = append(kept, Kept{Name: key, Value: v, Service: name, Ask: req.looksPrivate(v), CantAsk: "It is in the service's " + key + ": it stays as it is."})
			}
		}
		// Values written in the file: kept, unless asked for (then a
		// question of the key's name, or one made of it).
		if env, ok := svc["environment"].(map[string]any); ok {
			for _, k := range slices.Sorted(maps.Keys(env)) {
				val, ok := env[k].(string)
				if !ok {
					continue
				}
				// The domain of the app it came from is not kept: the word is.
				val = plainDomain(val)
				if val == "" || onlyRef.MatchString(val) {
					continue
				}
				if strings.Contains(val, "${") {
					kept = append(kept, Kept{Name: k, Value: val, Service: name, Ask: req.looksPrivate(val), CantAsk: "It reads other variables: it stays as it is."})
					continue
				}
				if slices.Contains(req.Ask, k) {
					// One question for each key: a.b and a-b stay two.
					q := questionName(k)
					for i := 2; usedQ[q] && questionOf[q] != k; i++ {
						q = fmt.Sprintf("%s_%d", questionName(k), i)
					}
					usedQ[q], questionOf[q] = true, k
					env[k] = "${" + q + "}"
					continue
				}
				kept = append(kept, Kept{Name: k, Value: val, Service: name, Ask: req.looksPrivate(val)})
			}
		}
		// The version is pinned for one processor: the template keeps the
		// tag, and ferrybox pins it again for the host it goes to.
		if p, ok := pins[name]; ok && p.Ref != "" && p.Build == 0 {
			svc["image"] = p.Ref
		}
	}
	top := map[string]any{"services": services}
	if len(volumes) > 0 {
		top["volumes"] = volumes
	}
	compose, err := marshal(top)
	if err != nil {
		return Files{}, err
	}

	// Variables the file reads become questions: plain ones with today's
	// value as default, secret ones made up anew. A secret's value is never
	// read; the store does not give it anyway.
	byName := map[string]apps.Variable{}
	for _, x := range vars {
		byName[x.Name] = x
	}
	asked := map[string]*Question{}
	var order []string
	var out bytes.Buffer
	last := 0
	for _, ix := range varPattern.FindAllSubmatchIndex(compose, -1) {
		if ix[0] > 0 && compose[ix[0]-1] == '$' {
			continue // $${…}: a $ for the container's shell
		}
		name := string(compose[ix[2]:ix[3]])
		var op, def string
		if ix[4] >= 0 {
			op, def = string(compose[ix[4]:ix[5]]), string(compose[ix[6]:ix[7]])
		}
		if apps.IsDomainVariable(name) {
			// The domain of the app it was saved from: the new app's own
			// goes in (T-122 second c4).
			out.Write(compose[last:ix[0]])
			out.WriteString("${" + name + "}")
			last = ix[1]
			continue
		}
		if op == "+" || op == ":+" {
			return Files{}, fmt.Errorf("${%s%s…} can't be in a template: write ${%s}", name, op, name)
		}
		if asked[name] == nil {
			q := &Question{Name: name, Label: name}
			x, ok := byName[name]
			switch {
			case ok && x.Secret:
				// Made up anew only where ferrybox made it up before;
				// other secrets are asked for, of any form.
				q.Secret, q.MadeUp = true, slices.Contains(req.madeUp, name)
			case ok && x.Value != "":
				q.Default = x.Value
			case op == "-" || op == ":-":
				q.Default = def
			}
			if q.Default != "" && checkValue(q.Default) != nil {
				q.Default = ""
			}
			if slices.Contains(req.Ask, name) {
				q.Default = ""
			}
			if q.Default != "" {
				kept = append(kept, Kept{Name: name, Value: q.Default, Ask: req.looksPrivate(q.Default)})
			}
			asked[name] = q
			order = append(order, name)
		}
		out.Write(compose[last:ix[0]])
		out.WriteString("${" + name + "}")
		last = ix[1]
	}
	out.Write(compose[last:])
	compose = out.Bytes()

	type svcSpec struct {
		Kind apps.Kind `json:"kind"`
		Port int       `json:"port,omitempty"`
	}
	specServices := map[string]svcSpec{}
	for _, s := range v.Services {
		if _, ok := services[s.Name]; !ok {
			continue
		}
		ss := svcSpec{Kind: s.Kind}
		if s.Kind == apps.KindWeb {
			ss.Port = s.Port
		}
		specServices[s.Name] = ss
	}
	for name := range services {
		if _, ok := specServices[name]; !ok {
			specServices[name] = svcSpec{Kind: apps.KindWorker}
		}
	}
	questions := []Question{}
	for _, n := range order {
		questions = append(questions, *asked[n])
	}
	spec := map[string]any{
		"title":     strings.TrimSpace(req.Title),
		"what":      strings.TrimSpace(req.What),
		"icon":      "box",
		"services":  specServices,
		"questions": questions,
		"saved":     true,
		"about":     About{Logo: "none: saved from an app"},
	}
	specJSON, err := marshal(spec)
	if err != nil {
		return Files{}, err
	}
	if _, err := Parse(req.Name, compose, specJSON); err != nil {
		return Files{}, fmt.Errorf("this app can't be a template: %w", err)
	}
	slices.SortFunc(kept, func(a, b Kept) int { return strings.Compare(a.Service+"/"+a.Name, b.Service+"/"+b.Name) })
	return Files{Compose: compose, Spec: specJSON, Kept: kept}, nil
}

func marshal(v any) ([]byte, error) {
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// SaveDir writes a saved template into dir/<name> (0700, files 0600),
// replacing one saved before under that name.
func SaveDir(dir, name string, f Files) (Template, error) {
	t, err := Parse(name, f.Compose, f.Spec)
	if err != nil {
		return Template{}, err
	}
	if !t.Saved {
		return Template{}, errors.New("only saved templates go into the templates folder")
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Template{}, err
	}
	if _, err := fsperm.PrivateDir(dir); err != nil {
		return Template{}, err
	}
	tmp, err := os.MkdirTemp(dir, "."+name+"-")
	if err != nil {
		return Template{}, err
	}
	defer os.RemoveAll(tmp)
	for file, data := range map[string][]byte{"compose.yaml": f.Compose, "template.json": f.Spec} {
		if err := os.WriteFile(filepath.Join(tmp, file), data, 0o600); err != nil {
			return Template{}, err
		}
	}
	final := filepath.Join(dir, name)
	old := final + ".old"
	_ = os.RemoveAll(old)
	if err := os.Rename(final, old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return Template{}, err
	}
	if err := os.Rename(tmp, final); err != nil {
		_ = os.Rename(old, final)
		return Template{}, err
	}
	_ = os.RemoveAll(old)
	return t, nil
}

// LoadDir reads the saved templates in dir; a missing dir has none.
func LoadDir(dir string) ([]Template, error) {
	if _, err := os.Stat(dir); errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	return loadFS(os.DirFS(dir), true)
}
