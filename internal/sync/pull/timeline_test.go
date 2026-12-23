package pull

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/Phuzle/ferrybox/internal/history/historytest"
)

func TestRunsGoToTheTimeline(t *testing.T) {
	hist := &historytest.Log{}
	var fail error
	r := newRig(t, func(p *Puller) {
		p.Client, p.NoSchedules, p.History = []byte("x"), true, hist
		p.pull = func(_ context.Context, a *active) error {
			if fail != nil {
				return fail
			}
			a.mu.Lock()
			defer a.mu.Unlock()
			a.run.Tag, a.run.Bytes, a.run.Stored = "t", 412_000_000, 1_900_000
			return nil
		}
	})
	r.app("one", App{Tenant: "shop", Runtime: RuntimeHost}, "db", Source{Kind: "folder", Name: "f", Path: "/srv"})
	for _, tc := range []struct {
		err  error
		want string
	}{
		{nil, "backup ok shop/db: Backed up (412 MB, 1.9 MB new)"},
		// The error names a path: it stays on the run's page.
		{&Error{CodeConfig, "cannot read /srv/private/key"}, "backup failed shop/db: Backup failed (A source or the setup is wrong)"},
		{errors.New("open /srv/private/key: denied"), "backup failed shop/db: Backup failed"},
		{errCancelled, "backup info shop/db: Backup cancelled"},
	} {
		fail = tc.err
		r.wait(r.begin("shop", "db", TriggerManual).ID)
		var got []string
		eventually(t, "its line", func() bool { got = append(got, hist.Take()...); return len(got) > 0 })
		if !slices.Equal(got, []string{tc.want}) {
			t.Errorf("%v: %q, want %q", tc.err, got, tc.want)
		}
	}
}
