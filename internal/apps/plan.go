package apps

import (
	"encoding/json"
	"fmt"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
)

// DataFile is where a version keeps ferrybox's copy of its data services'
// compose file, among Version.Written: written to data/compose.yaml on the
// host when the host has none yet, and never changed by a deployment.
const DataFile = "data/compose.yaml"

// dataCompose gives a version's data compose file, "" when it has none.
func dataCompose(v *Version) string {
	if v == nil {
		return ""
	}
	for _, w := range v.Written {
		if w.Service == "" && w.Path == DataFile {
			return w.Content
		}
	}
	return ""
}

// CompareVersions says what a deployment from old (nil for the first) to
// new does to each service. In round 2 every update stops the old version
// before the new one starts: each web, worker or job service of an update
// has a gap. A data service is never touched: one that differs, or is new,
// in an update is "kept" (as it is on the host).
func CompareVersions(old, new *Version) (changes []PlanChange, gap bool) {
	oldS, newS := composeServices(old), composeServices(new)
	oldD, newD := composeServices2(dataCompose(old)), composeServices2(dataCompose(new))
	kinds := map[string]Kind{}
	if old != nil {
		for _, s := range old.Services {
			kinds[s.Name] = s.Kind
		}
	}
	for _, s := range new.Services {
		kinds[s.Name] = s.Kind
	}
	images := func(v *Version) map[string]ImagePin {
		m := map[string]ImagePin{}
		if v != nil {
			for _, p := range v.Images {
				m[p.Service] = p
			}
		}
		return m
	}
	oldI, newI := images(old), images(new)
	names := map[string]bool{}
	for _, m := range []map[string]string{oldS, newS, oldD, newD} {
		for n := range m {
			names[n] = true
		}
	}
	for _, name := range slices.Sorted(maps.Keys(names)) {
		c := PlanChange{Service: name, Kind: kinds[name]}
		_, isData := newD[name]
		if !isData {
			_, isData = oldD[name]
		}
		switch {
		case isData && old == nil:
			c.Change = "new"
		case isData && dataCompose(old) == "":
			c.Change, c.New = "kept", "data services are not added by a deployment yet"
		case isData && oldD[name] == newD[name]:
			c.Change = "same"
		case isData:
			c.Change = "kept"
		case newS[name] == "":
			c.Change, c.Old = "removed", oldI[name].Ref
		case old == nil || oldS[name] == "":
			c.Change, c.New = "new", newI[name].Ref
		case oldI[name].Digest != newI[name].Digest:
			c.Change, c.Old, c.New = "image", shortPin(oldI[name]), shortPin(newI[name])
		case oldS[name] != newS[name]:
			c.Change = "config"
		default:
			c.Change = "same"
		}
		if isData {
			c.Kind = KindData
		} else if old != nil && oldS[name] != "" {
			c.Gap, gap = true, true
		}
		changes = append(changes, c)
	}
	return changes, gap
}

// OnlyImages says why going from old to new is more than newer images of
// the same repositories, "" when it is nothing more. Only such a version may
// be deployed without a person who looked at it (UpdateDeploy): whoever can
// push to the repo can write anything in its compose file. So everything
// else the file says has to be as it is in the live version, also what
// ferrybox left out of its copy (Changed) and what a plan would only warn of.
func OnlyImages(old, new *Version) string {
	if old == nil || new == nil {
		return "there is no live version to compare it with"
	}
	if !reflect.DeepEqual(old.From.Source, new.From.Source) {
		return "the live version came from elsewhere"
	}
	was, is := map[string]Service{}, map[string]Service{}
	for _, s := range old.Services {
		was[s.Name] = s
	}
	for _, s := range new.Services {
		is[s.Name] = s
	}
	for _, n := range slices.Sorted(maps.Keys(is)) {
		if _, ok := was[n]; !ok {
			return "it adds the service " + n
		}
	}
	for _, n := range slices.Sorted(maps.Keys(was)) {
		s, ok := is[n]
		if !ok {
			return "it takes away the service " + n
		}
		if bare(was[n]) != bare(s) {
			return "it changes the port, volumes or kind of " + n
		}
	}
	repos := func(v *Version) map[string]string {
		m := map[string]string{}
		for _, p := range v.Images {
			reg, repo, _, _, err := ParseRef(p.Ref)
			if err != nil {
				reg = "?" + p.Ref
			}
			m[p.Service] = reg + "/" + repo
		}
		return m
	}
	oldR, newR := repos(old), repos(new)
	for _, n := range slices.Sorted(maps.Keys(newR)) {
		if oldR[n] != newR[n] {
			return n + " gets an image of another repository"
		}
	}
	if len(oldR) != len(newR) || !slices.Equal(old.Written, new.Written) {
		return "it changes a data service"
	}
	a, b := withoutImages(old), withoutImages(new)
	if a == nil || b == nil || !reflect.DeepEqual(a, b) {
		return "it changes more in the compose file than the images"
	}
	if !slices.Equal(old.Changed, new.Changed) {
		return "it changes what ferrybox leaves out of the compose file, such as ports on the host"
	}
	if old.Variables != new.Variables {
		return "the app's variables changed since the last deployment"
	}
	return ""
}

func bare(s Service) string {
	s.Containers = nil
	b, _ := json.Marshal(s)
	return string(b)
}

// withoutImages is a version's whole compose file without the images and
// what changes with each version number; nil when it can't be read.
func withoutImages(v *Version) map[string]any {
	var f map[string]any
	if json.Unmarshal([]byte(v.Compose), &f) != nil {
		return nil
	}
	if f["name"] == fmt.Sprintf(ProjectName, v.App, v.Environment, v.Number) {
		delete(f, "name")
	}
	svcs, _ := f["services"].(map[string]any)
	for name, x := range svcs {
		s, ok := x.(map[string]any)
		if !ok {
			return nil
		}
		delete(s, "image")
		if s["container_name"] == fmt.Sprintf(ContainerName, v.App, v.Environment, name, v.Number) {
			delete(s, "container_name")
		}
		if l, ok := s["labels"].(map[string]any); ok {
			delete(l, LabelVersion)
		}
	}
	return f
}

func shortPin(p ImagePin) string {
	if len(p.Digest) > 19 {
		return p.Ref + " (" + p.Digest[:19] + ")"
	}
	return p.Ref
}

// composeServices gives each service of a version's compose file as text,
// without what changes with every version number (its name and label).
func composeServices(v *Version) map[string]string {
	if v == nil {
		return map[string]string{}
	}
	return composeServices2(v.Compose)
}

func composeServices2(text string) map[string]string {
	out := map[string]string{}
	var f struct {
		Services map[string]map[string]any `json:"services"`
	}
	if json.Unmarshal([]byte(text), &f) != nil {
		return out
	}
	for name, s := range f.Services {
		delete(s, "container_name")
		if l, ok := s["labels"].(map[string]any); ok {
			delete(l, LabelVersion)
		}
		b, _ := json.Marshal(s)
		out[name] = string(b)
	}
	return out
}

// DiffVariables says which variables change from one set to another. A
// value is shown only where its variable was plain: an old value where
// oldPlain has its name, a new one where newPlain has it. A name neither
// knows counts as secret: a removed secret, or one that became plain, is
// never shown.
func DiffVariables(old, new []EnvEntry, oldPlain, newPlain map[string]bool) []VariableDiff {
	o, n := map[string]string{}, map[string]string{}
	for _, e := range old {
		o[e.Name] = e.Value
	}
	for _, e := range new {
		n[e.Name] = e.Value
	}
	var out []VariableDiff
	names := maps.Clone(o)
	maps.Copy(names, n)
	for _, name := range slices.Sorted(maps.Keys(names)) {
		ov, had := o[name]
		nv, has := n[name]
		d := VariableDiff{Name: name, Secret: !newPlain[name] || had && !oldPlain[name]}
		switch {
		case had && !has:
			d.Change = "removed"
		case !had && has:
			d.Change = "added"
		case ov != nv:
			d.Change = "changed"
		default:
			continue
		}
		if had && oldPlain[name] {
			d.Old = ov
		}
		if has && newPlain[name] {
			d.New = nv
		}
		out = append(out, d)
	}
	return out
}

// withEnv adds to the compose file each image service's variables
// (Service.Env) as environment entries that read from .env. A service of
// the user's own file gets only what its file asks for.
func withEnv(compose string, services []Service) (string, error) {
	want := map[string][]string{}
	for _, s := range services {
		if s.Runtime == RuntimeImage && len(s.Env) > 0 {
			want[s.Name] = s.Env
		}
	}
	if len(want) == 0 {
		return compose, nil
	}
	var f map[string]any
	if err := json.Unmarshal([]byte(compose), &f); err != nil {
		return "", fmt.Errorf("ferrybox's compose file makes no sense: %w", err)
	}
	svcs, _ := f["services"].(map[string]any)
	for name, env := range want {
		s, ok := svcs[name].(map[string]any)
		if !ok {
			continue
		}
		e, _ := s["environment"].(map[string]any)
		if e == nil {
			e = map[string]any{}
		}
		for _, n := range env {
			if !VariablePattern.MatchString(n) {
				return "", fmt.Errorf("%q can't be the name of a variable", n)
			}
			e[n] = "${" + n + "}"
		}
		s["environment"] = e
	}
	b, err := json.MarshalIndent(f, "", "  ")
	return string(b) + "\n", err
}

// roomScript says what the host has: free disk where Docker keeps images,
// free memory, and its processor.
const roomScript = `dir=$(docker info --format '{{.DockerRootDir}}' 2>/dev/null)
printf 'disk %s\n' "$(df -Pk "${dir:-/var/lib/docker}" 2>/dev/null | awk 'NR == 2 { print $4 }')"
printf 'mem %s\n' "$(awk '/^MemAvailable:/ { print $2 }' /proc/meminfo)"
printf 'arch %s\n' "$(uname -m)"
`

// parseRoom reads roomScript's answer.
func parseRoom(out string) (Room, Platform) {
	var r Room
	var p Platform
	for line := range strings.Lines(out) {
		k, v, _ := strings.Cut(strings.TrimSpace(line), " ")
		n, _ := strconv.ParseInt(v, 10, 64)
		switch k {
		case "disk":
			r.DiskFree = n << 10
		case "mem":
			r.MemFree = n << 10
		case "arch":
			switch v {
			case "x86_64", "amd64":
				p = AMD64
			case "aarch64", "arm64":
				p = ARM64
			}
		}
	}
	return r, p
}
