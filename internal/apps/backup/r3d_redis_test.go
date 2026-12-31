//go:build !windows

package backup

import (
	"context"
	"io"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
)

type awayHost struct {
	*stubHost
	away atomic.Bool
}

func (a *awayHost) Run(ctx context.Context, argv []string, in io.Reader, out io.Writer) error {
	if a.away.Load() {
		return apps.ErrNoAnswer
	}
	err := a.stubHost.Run(ctx, argv, in, out)
	if argv[0] == "sh" && a.lost > 0 {
		a.away.Store(true)
	}
	return err
}

// The user says "It did not" though it did; the host is back.
func TestR3DRedisWrongWord(t *testing.T) {
	old := SettleQuick
	SettleQuick = 100 * time.Millisecond
	defer func() { SettleQuick = old }()
	h := &awayHost{stubHost: newStubHost(t, 0)}
	m, r := readyStub(t, h.stubHost)
	m.Engine.Run = h
	h.lost = 200 * time.Millisecond
	ctx := context.Background()
	r, err := yes(t, ctx, m.Swap, r.ID)
	t.Logf("cut: %s %v", r.State, err)
	for i := 0; i < 100 && !strings.Contains(h.log(), "rm "+r.Aside); i++ {
		time.Sleep(100 * time.Millisecond)
	}
	time.Sleep(500 * time.Millisecond)
	h.lost = 0
	h.away.Store(false) // the host answers again, before ferrybox asks next
	r, err = yes(t, ctx, func(c context.Context, id int64, tok string) (Restore, error) { return m.Decide(c, id, false, tok) }, r.ID)
	t.Logf("said it did not: %s %v; live has %d keys (restored: 2)", r.State, err, h.state().C["live"].N)
	r, err = m.ThrowAway(ctx, r.ID, "")
	t.Logf("throw away: %s %v; old data volume there: %v", r.State, err, h.state().V[r.Before] != nil)
	if err == nil && r.State == StateThrownAway && h.state().C["live"].N == 2 {
		t.Error("restored data in use, restore closed, the old data in a volume no button reaches")
	}
}
