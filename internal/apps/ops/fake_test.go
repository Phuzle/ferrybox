package ops

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// fakeRecord stands in for apps.Store (T-113) with the same rules for
// variables: secret values in the secret store as one JSON map per revision
// (app-env:<env>:<rev>), only "changed" in the record, ErrChanged when the
// revision moved. Once T-113 is merged, tests can use appstest.Store.
type fakeRecord struct {
	mu       sync.Mutex
	secrets  store.Store
	apps     map[string]*apps.App
	versions map[int64][]apps.Version
	placed   map[int64]map[string][]int // environment, host: numbers
	vars     map[int64]map[string]apps.Variable
	revs     map[int64]int
	history  map[int64][]apps.VariableRevision // oldest first
	now      time.Time
}

func newFakeRecord() *fakeRecord {
	return &fakeRecord{secrets: store.NewMemory(), apps: map[string]*apps.App{}, versions: map[int64][]apps.Version{},
		placed: map[int64]map[string][]int{}, vars: map[int64]map[string]apps.Variable{}, revs: map[int64]int{},
		history: map[int64][]apps.VariableRevision{}, now: time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)}
}

// addApp adds an app with one environment on host and its services.
func (f *fakeRecord) addApp(id int64, name, env, host string, services ...apps.Service) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.apps[name] = &apps.App{ID: id, Name: name, Services: services, Environments: []apps.Environment{
		{ID: id * 10, App: name, Name: env, Hosts: []apps.HostRef{{Host: host}}},
	}}
}

// addVersion adds version n of the app's first environment, made with the
// variables at revision, and places it on its host when placed.
func (f *fakeRecord) addVersion(app string, n, revision int, placed bool, services ...apps.Service) {
	f.mu.Lock()
	defer f.mu.Unlock()
	e := &f.apps[app].Environments[0]
	f.versions[e.ID] = append(f.versions[e.ID], apps.Version{Number: n, App: app, Environment: e.Name, Variables: revision, Services: services})
	if placed {
		if f.placed[e.ID] == nil {
			f.placed[e.ID] = map[string][]int{}
		}
		h := e.Hosts[0].Host
		f.placed[e.ID][h] = append(f.placed[e.ID][h], n)
	}
}

func (f *fakeRecord) setCurrent(app string, n int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.apps[app].Environments[0].Current = n
}

func (f *fakeRecord) App(_ context.Context, name string) (apps.App, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	a, ok := f.apps[name]
	if !ok {
		return apps.App{}, fmt.Errorf("app %q: %w", name, ErrNotFound)
	}
	out := *a
	out.Environments = slices.Clone(a.Environments)
	for i := range out.Environments {
		out.Environments[i].Variables = f.revs[out.Environments[i].ID]
	}
	return out, nil
}

func (f *fakeRecord) Environment(ctx context.Context, app, env string) (apps.Environment, error) {
	a, err := f.App(ctx, app)
	if err != nil {
		return apps.Environment{}, err
	}
	for _, e := range a.Environments {
		if e.Name == env {
			return e, nil
		}
	}
	return apps.Environment{}, fmt.Errorf("environment %q: %w", env, ErrNotFound)
}

func (f *fakeRecord) Version(_ context.Context, env int64, n int) (apps.Version, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, v := range f.versions[env] {
		if v.Number == n {
			return v, nil
		}
	}
	return apps.Version{}, fmt.Errorf("version %d: %w", n, ErrNotFound)
}

func (f *fakeRecord) Versions(_ context.Context, env int64) ([]apps.Version, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.versions[env]), nil
}

func (f *fakeRecord) VersionsOn(_ context.Context, env int64, host string) ([]int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.placed[env][host]), nil
}

func (f *fakeRecord) Variables(_ context.Context, env int64) ([]apps.Variable, int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []apps.Variable{}
	for _, n := range slices.Sorted(maps.Keys(f.vars[env])) {
		out = append(out, f.vars[env][n])
	}
	return out, f.revs[env], nil
}

func (f *fakeRecord) secretMap(env int64, rev int) (map[string]string, error) {
	out := map[string]string{}
	if rev == 0 {
		return out, nil
	}
	b, err := f.secrets.Get(fmt.Sprintf("app-env:%d:%d", env, rev))
	if errors.Is(err, store.ErrNotFound) {
		return out, nil
	}
	if err != nil {
		return nil, err
	}
	return out, json.Unmarshal(b, &out)
}

func (f *fakeRecord) SaveVariables(_ context.Context, env int64, revision int, changes []apps.VariableChange) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, c := range changes {
		if c.Name == "" || strings.ContainsAny(c.Name, " =-") {
			return 0, fmt.Errorf("%w: variable %q: use A-Z, a-z, 0-9 and _", ErrBadName, c.Name)
		}
	}
	rev := f.revs[env]
	if rev != revision {
		return 0, fmt.Errorf("%w: the variables are at revision %d, not %d", apps.ErrChanged, rev, revision)
	}
	secrets, err := f.secretMap(env, rev)
	if err != nil {
		return 0, err
	}
	cur := maps.Clone(f.vars[env])
	if cur == nil {
		cur = map[string]apps.Variable{}
	}
	next := rev + 1
	var diffs []apps.VariableDiff
	for _, c := range changes {
		old, had := cur[c.Name]
		d := apps.VariableDiff{Name: c.Name, Secret: c.Secret}
		switch {
		case c.Remove && !had:
			continue
		case c.Remove:
			d.Change, d.Secret = "removed", old.Secret
			if !old.Secret {
				d.Old = old.Value
			}
			delete(secrets, c.Name)
			delete(cur, c.Name)
			diffs = append(diffs, d)
			continue
		case !had:
			d.Change = "added"
		case old.Secret == c.Secret && (c.Secret && secrets[c.Name] == c.Value || !c.Secret && old.Value == c.Value):
			continue
		default:
			d.Change = "changed"
		}
		delete(secrets, c.Name)
		v := apps.Variable{Name: c.Name, Secret: c.Secret, Set: c.Secret, Revision: next, Changed: f.now}
		if c.Secret {
			secrets[c.Name] = c.Value
		} else {
			v.Value, d.New = c.Value, c.Value
			if had && !old.Secret {
				d.Old = old.Value
			}
		}
		cur[c.Name] = v
		diffs = append(diffs, d)
	}
	if len(diffs) == 0 {
		return rev, nil
	}
	if len(secrets) > 0 {
		b, _ := json.Marshal(secrets)
		if err := f.secrets.Put(fmt.Sprintf("app-env:%d:%d", env, next), b); err != nil {
			return 0, err
		}
	}
	slices.SortFunc(diffs, func(a, b apps.VariableDiff) int { return strings.Compare(a.Name, b.Name) })
	f.vars[env], f.revs[env] = cur, next
	f.history[env] = append(f.history[env], apps.VariableRevision{Revision: next, Made: f.now, Changes: diffs})
	return next, nil
}

func (f *fakeRecord) VariableHistory(_ context.Context, env int64) ([]apps.VariableRevision, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := slices.Clone(f.history[env])
	slices.Reverse(out)
	return out, nil
}

func (f *fakeRecord) Values(_ context.Context, env int64, revision int) ([]apps.EnvEntry, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	plain, secret := map[string]string{}, map[string]bool{}
	for _, r := range f.history[env] {
		if r.Revision > revision {
			break
		}
		for _, d := range r.Changes {
			delete(plain, d.Name)
			delete(secret, d.Name)
			switch {
			case d.Change == "removed":
			case d.Secret:
				secret[d.Name] = true
			default:
				plain[d.Name] = d.New
			}
		}
	}
	values, err := f.secretMap(env, revision)
	if err != nil {
		return nil, err
	}
	out := []apps.EnvEntry{}
	for n, v := range plain {
		out = append(out, apps.EnvEntry{Name: n, Value: v})
	}
	for n := range secret {
		v, ok := values[n]
		if !ok {
			return nil, fmt.Errorf("apps: the secret store has no value for %s at revision %d", n, revision)
		}
		out = append(out, apps.EnvEntry{Name: n, Value: v})
	}
	slices.SortFunc(out, func(a, b apps.EnvEntry) int { return strings.Compare(a.Name, b.Name) })
	return out, nil
}

func (f *fakeRecord) Reveal(_ context.Context, env int64, names []string) (apps.VariableReveal, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	values, err := f.secretMap(env, f.revs[env])
	if err != nil {
		return apps.VariableReveal{}, err
	}
	out := apps.VariableReveal{Revision: f.revs[env], Values: map[string]string{}}
	for _, n := range names {
		if v, ok := values[n]; ok {
			out.Values[n] = v
		}
	}
	return out, nil
}

// fakeHost stands in for a host (as appstest.Host will): the longest argv
// prefix that has an answer gives it; anything else fails.
type fakeHost struct {
	name    string
	mu      sync.Mutex
	answers map[string]func(argv []string) ([]byte, error)
	stream  string
	calls   [][]string
}

func newFakeHost(name string) *fakeHost {
	return &fakeHost{name: name, answers: map[string]func([]string) ([]byte, error){}}
}

func (h *fakeHost) on(prefix string, f func([]string) ([]byte, error)) { h.answers[prefix] = f }
func (h *fakeHost) answer(prefix, out string) {
	h.on(prefix, func([]string) ([]byte, error) { return []byte(out), nil })
}

func (h *fakeHost) Host() string { return h.name }

func (h *fakeHost) Run(_ context.Context, argv []string, _ []byte) ([]byte, error) {
	h.mu.Lock()
	h.calls = append(h.calls, slices.Clone(argv))
	h.mu.Unlock()
	line := strings.Join(argv, " ")
	best := ""
	for p := range h.answers {
		if strings.HasPrefix(line, p) && len(p) > len(best) {
			best = p
		}
	}
	if best == "" {
		return nil, fmt.Errorf("no answer for %q", line)
	}
	return h.answers[best](argv)
}

func (h *fakeHost) Stream(_ context.Context, argv []string, w io.Writer) error {
	h.mu.Lock()
	h.calls = append(h.calls, slices.Clone(argv))
	h.mu.Unlock()
	_, err := io.Copy(w, strings.NewReader(h.stream))
	return err
}

func (h *fakeHost) ran(prefix string) [][]string {
	h.mu.Lock()
	defer h.mu.Unlock()
	var out [][]string
	for _, c := range h.calls {
		if strings.HasPrefix(strings.Join(c, " "), prefix) {
			out = append(out, c)
		}
	}
	return out
}

// container is one container for docker ps and inspect.
type container struct {
	id, name, state string
	labels          map[string]string
}

// docker makes h answer docker ps and inspect with cs.
func (h *fakeHost) docker(cs ...container) {
	var ids bytes.Buffer
	byID := map[string]container{}
	for _, c := range cs {
		fmt.Fprintln(&ids, c.id)
		byID[c.id] = c
	}
	h.answer("docker ps", ids.String())
	h.on("docker inspect", func(argv []string) ([]byte, error) {
		var out []map[string]any
		for _, id := range argv[4:] {
			c := byID[id]
			out = append(out, map[string]any{"Name": "/" + c.name, "Config": map[string]any{"Labels": c.labels},
				"State": map[string]any{"Status": c.state, "StartedAt": "2026-12-29T09:00:00Z"}})
		}
		return json.Marshal(out)
	})
}

func labels(app, env, service, version string) map[string]string {
	l := map[string]string{apps.LabelApp: app, apps.LabelEnvironment: env, apps.LabelService: service}
	if version != "" {
		l[apps.LabelVersion] = version
	}
	return l
}

func cid(n int) string { return fmt.Sprintf("%064x", n) }
