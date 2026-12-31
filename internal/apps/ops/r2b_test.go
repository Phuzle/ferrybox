package ops

import (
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
