package apps

import (
	"strings"
	"testing"
)

// T-116 must 2: a new version's file can't turn a service into data or out
// of it either.
func TestKindChange(t *testing.T) {
	v := func(kinds ...Kind) *Version {
		x := &Version{}
		for i, k := range kinds {
			x.Services = append(x.Services, Service{Name: []string{"web", "db"}[i], Kind: k})
		}
		return x
	}
	for _, c := range []struct {
		old, new *Version
		refused  bool
	}{
		{nil, v(KindData, KindWeb), false},
		{v(KindWeb, KindData), v(KindWorker, KindData), false},
		{v(KindWeb, KindData), v(KindWeb, KindWorker), true},
		{v(KindWeb, KindData), v(KindData, KindData), true},
		{v(KindWeb), v(KindWeb, KindData), false},
	} {
		if got := KindChange(c.old, c.new); (got != "") != c.refused || got != "" && !strings.HasSuffix(got, ".") {
			t.Errorf("%+v → %+v: %q", c.old, c.new, got)
		}
	}
}
