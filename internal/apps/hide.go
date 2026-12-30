package apps

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
)

// Hidden stands for a secret value of an environment in its logs.
const Hidden = "[hidden]"

// Hider replaces an environment's secret values in log text: an app that
// prints its own password does not show it on a page. One for every log of
// apps: the deployment logs here and the service logs (ops). The zero Hider
// hides nothing.
type Hider struct{ r *strings.Replacer }

// NewHider hides values, each in every form that forms finds.
func NewHider(values []string) Hider {
	var all []string
	for _, v := range values {
		all = append(all, forms(v)...)
	}
	if len(all) == 0 {
		return Hider{}
	}
	// Longest first, so that a value inside another is not half hidden.
	slices.SortFunc(all, func(a, b string) int { return len(b) - len(a) })
	all = slices.Compact(all)
	pairs := make([]string, 0, 2*len(all))
	for _, v := range all {
		pairs = append(pairs, v, Hidden)
	}
	return Hider{strings.NewReplacer(pairs...)}
}

// Hide gives s with every secret value replaced by Hidden. Give it whole
// lines: a value split between two calls is not found.
func (h Hider) Hide(s string) string {
	if h.r == nil {
		return s
	}
	return h.r.Replace(s)
}

// forms are the ways a secret value can show in a log line: the value, the
// value without its line end, each line of a value of several lines, and
// the value as JSON writes it. Forms under 4 characters are left out: they
// would hide parts of every line. Base64 and other encodings are not found
// (the guide says so).
func forms(v string) []string {
	cands := []string{v, strings.TrimRight(v, "\r\n")}
	if strings.ContainsAny(v, "\r\n") {
		for _, l := range strings.Split(v, "\n") {
			cands = append(cands, strings.TrimRight(l, "\r"))
		}
	}
	for _, c := range slices.Clone(cands) {
		var b strings.Builder
		enc := json.NewEncoder(&b)
		enc.SetEscapeHTML(false) // as most programs write JSON
		_ = enc.Encode(c)
		j := strings.TrimSpace(b.String())
		cands = append(cands, j[1:len(j)-1])
	}
	var out []string
	for _, c := range cands {
		if len(c) >= 4 && !strings.ContainsAny(c, "\n") {
			out = append(out, c)
		}
	}
	return out
}

// HiderSecrets is what HiderFor reads; *Store is one.
type HiderSecrets interface {
	Variables(ctx context.Context, environment int64) ([]Variable, int, error)
	Version(ctx context.Context, environment int64, number int) (Version, error)
	VariableHistory(ctx context.Context, environment int64) ([]VariableRevision, error)
	Values(ctx context.Context, environment int64, revision int) ([]EnvEntry, error)
}

// HiderFor gives the Hider of an environment's logs, service logs and
// deployment logs alike: the secret values of its variables now, of its
// live version and of each version named (the one whose log is read; a
// deployment's from and to). Any revision or version it can't read is an
// error: show the log then not at all, rather than without hiding.
func HiderFor(ctx context.Context, rec HiderSecrets, e Environment, versions ...int) (Hider, error) {
	_, rev, err := rec.Variables(ctx, e.ID)
	if err != nil {
		return Hider{}, err
	}
	revs := []int{rev}
	for _, n := range append([]int{e.Current}, versions...) {
		if n <= 0 {
			continue
		}
		v, err := rec.Version(ctx, e.ID, n)
		if err != nil {
			return Hider{}, err
		}
		if !slices.Contains(revs, v.Variables) {
			revs = append(revs, v.Variables)
		}
	}
	hist, err := rec.VariableHistory(ctx, e.ID)
	if err != nil {
		return Hider{}, err
	}
	var values []string
	for _, r := range revs {
		secret := map[string]bool{}
		for n, sec := range SecretsAt(hist, r) {
			if sec {
				secret[n] = true
			}
		}
		if len(secret) == 0 || r <= 0 {
			continue
		}
		entries, err := rec.Values(ctx, e.ID, r)
		if err != nil {
			return Hider{}, err
		}
		for _, v := range entries {
			if secret[v.Name] {
				values = append(values, v.Value)
			}
		}
	}
	return NewHider(values), nil
}

// SecretsAt gives the names set at revision to, each with whether it was a
// secret there, from a history newest first (as VariableHistory gives it).
func SecretsAt(revs []VariableRevision, to int) map[string]bool {
	out := map[string]bool{}
	for i := len(revs) - 1; i >= 0; i-- {
		if revs[i].Revision > to {
			break
		}
		for _, d := range revs[i].Changes {
			if d.Change == "removed" {
				delete(out, d.Name)
			} else {
				out[d.Name] = d.Secret
			}
		}
	}
	return out
}
