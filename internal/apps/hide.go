package apps

import (
	"context"
	"slices"
	"strings"
)

// Hidden stands for a secret value of an environment in its logs.
const Hidden = "[hidden]"

// Hider replaces an environment's secret values in log text: an app that
// prints its own password does not show it on a page. One for every log of
// apps (deployment logs here, service logs in part 8). The zero Hider hides
// nothing.
type Hider struct{ r *strings.Replacer }

// NewHider hides values. Those shorter than 4 characters are left: they
// would hide half of every line.
func NewHider(values []string) Hider {
	var vs []string
	for _, v := range values {
		if len(v) >= 4 {
			vs = append(vs, v)
		}
	}
	if len(vs) == 0 {
		return Hider{}
	}
	// Longest first, so that a value inside another is not half hidden.
	slices.SortFunc(vs, func(a, b string) int { return len(b) - len(a) })
	vs = slices.Compact(vs)
	pairs := make([]string, 0, 2*len(vs))
	for _, v := range vs {
		pairs = append(pairs, v, Hidden)
	}
	return Hider{strings.NewReplacer(pairs...)}
}

// Hide gives s with the secret values hidden.
func (h Hider) Hide(s string) string {
	if h.r == nil {
		return s
	}
	return h.r.Replace(s)
}

// SecretHider is the Hider of an environment's secrets: those secret now,
// with their values of the revisions given (a deployment's version, the
// newest) and of now.
func SecretHider(ctx context.Context, st interface {
	Variables(ctx context.Context, environment int64) ([]Variable, int, error)
	Values(ctx context.Context, environment int64, revision int) ([]EnvEntry, error)
}, environment int64, revisions ...int) (Hider, error) {
	vars, rev, err := st.Variables(ctx, environment)
	if err != nil {
		return Hider{}, err
	}
	secret := map[string]bool{}
	for _, v := range vars {
		if v.Secret {
			secret[v.Name] = true
		}
	}
	if len(secret) == 0 {
		return Hider{}, nil
	}
	var values []string
	for _, r := range slices.Compact(slices.Sorted(slices.Values(append(revisions, rev)))) {
		if r <= 0 {
			continue
		}
		entries, err := st.Values(ctx, environment, r)
		if err != nil {
			return Hider{}, err
		}
		for _, e := range entries {
			if secret[e.Name] {
				values = append(values, e.Value)
			}
		}
	}
	return NewHider(values), nil
}
