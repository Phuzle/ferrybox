package ops

import (
	"context"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// NEW: plain, then secret, then removed, then undo to the plain one, all on
// a locked page.
func TestR2BUndoAfterRemove(t *testing.T) {
	r := newRig(t)
	r.save(0, apps.VariableChange{Name: "TOKEN", Value: secretValue})
	r.save(1, apps.VariableChange{Name: "TOKEN", Value: secretValue, Secret: true})
	r.save(2, apps.VariableChange{Name: "TOKEN", Remove: true})
	r.unlocked = false
	if w := r.do(r.web, "GET", env+"/variables/history", nil); strings.Contains(w.Body.String(), secretValue) {
		t.Errorf("history shows it: %s", w.Body)
	}
	w := r.do(r.web, "POST", env+"/variables/undo", map[string]any{"revision": 3, "to": 1})
	if strings.Contains(w.Body.String(), secretValue) {
		t.Errorf("LEAK on a locked page: %d %s", w.Code, w.Body)
	}
}

// One dead host among three (Fill).
type hangHost struct{ *fakeHost }

func (h hangHost) Run(ctx context.Context, _ []string, _ []byte) ([]byte, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func (h hangHost) Stream(ctx context.Context, _ []string, _ io.Writer) error { return errors.New("x") }

func TestR2BFillDeadHost(t *testing.T) {
	r := newRig(t)
	ctx := context.Background()
	if _, err := r.st.CreateApp(ctx, apps.App{Name: "aaa", Services: []apps.Service{webSvc}}, "a-dead"); err != nil {
		t.Fatal(err)
	}
	old := r.s.Link
	r.s.Link = func(c context.Context, host string) (Host, error) {
		if host == "a-dead" {
			return hangHost{r.host}, nil
		}
		return old(c, host)
	}
	list, _ := r.st.Apps(ctx, "")
	short, cancel := context.WithTimeout(ctx, 300_000_000)
	defer cancel()
	err := r.s.Fill(short, list)
	for _, a := range list {
		for _, sv := range a.Services {
			t.Logf("%s/%s: %d containers", a.Name, sv.Name, len(sv.Containers))
			if a.Name == "shop" && len(sv.Containers) == 0 {
				t.Errorf("the host that answers is empty too: %v", err)
			}
		}
	}
}
