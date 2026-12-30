package backup

import (
	"context"
	"errors"
	"io"
	"testing"
	"time"
)

// downPG: the link is lost and stays away for a while; the swap took place.
type downPG struct {
	*fakePG
	cut, down bool
}

func (d *downPG) Run(ctx context.Context, argv []string, in io.Reader, out io.Writer) error {
	if d.down {
		return errors.New("the host does not answer")
	}
	for i, a := range argv {
		if a == "-c" && i+4 < len(argv) && argv[i+3] == "swap" && d.cut {
			_ = d.fakePG.Run(ctx, argv, nil, nil)
			d.down = true
			return errors.New("the host stopped answering")
		}
	}
	return d.fakePG.Run(ctx, argv, in, out)
}

// NEW: the host is away when ferrybox looks; it never looks again.
func TestR2BNeverLooksAgain(t *testing.T) {
	ctx := context.Background()
	f := &downPG{fakePG: &fakePG{dbs: map[string]int64{"shop": 1}, free: 10 << 30}}
	m := mgrFor(t, f)
	a := beginPG(t, m, "a", pgDump)
	f.cut = true
	_, err := yes(t, ctx, m.Swap, a.ID)
	f.cut, f.down = false, false // the host is back
	m.Stop()
	m2 := &Manager{DB: m.DB, Engine: m.Engine, Tokens: m.Tokens} // ferrybox starts again
	if err := m2.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer m2.Stop()
	time.Sleep(300 * time.Millisecond)
	r, _ := m2.Get(ctx, a.ID)
	t.Logf("%v; on the server %v; ferrybox: state=%s progress=%q error=%q", err, f.dbs, r.State, r.Progress, r.Error)
	if r.State != StateSwapped {
		t.Error("swapped on the server; ferrybox says it is not, also after a restart")
	}
}
