package notify

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/notify/notifier"
)

// Show asks the open tabs of the dashboard to show a page, so that a click on
// a notification does not open one more tab. It goes down the stream as a
// "show" event. A tab where a dialog is open, or something was typed, stays
// silent.
type Show struct {
	ID string `json:"id"`
	notifier.Ask
}

// showFor is how long the tabs have to answer. Whoever clicked is waiting.
var showFor = 900 * time.Millisecond

// show asks the tabs and returns the address of the one that takes the page,
// or "" when none does. The first that answers has it.
func (s *Service) show(ctx context.Context, ask notifier.Ask) string {
	sh := Show{ID: rand.Text(), Ask: ask}
	taken := make(chan string, 1)
	s.mu.Lock()
	sent := 0
	for sub := range s.subs {
		select {
		case sub <- streamItem{show: &sh}:
			sent++
		default:
		}
	}
	if sent > 0 {
		s.shows[sh.ID] = taken
	}
	s.mu.Unlock()
	if sent == 0 {
		return ""
	}
	defer func() {
		s.mu.Lock()
		delete(s.shows, sh.ID)
		s.mu.Unlock()
	}()
	t := time.NewTimer(showFor)
	defer t.Stop()
	select {
	case at := <-taken:
		return at
	case <-t.C:
	case <-ctx.Done():
	}
	return ""
}

// take is a tab's answer: true for the first one, while somebody waits.
func (s *Service) take(id, at string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	taken := s.shows[id]
	if taken == nil {
		return false
	}
	delete(s.shows, id)
	taken <- at
	return true
}

// serveShow is for the notification app alone, on the socket.
func (s *Service) serveShow(w http.ResponseWriter, r *http.Request) {
	var ask notifier.Ask
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&ask); err != nil || !ask.Stay && !known(ask.Path) {
		api.WriteJSON(w, http.StatusBadRequest, api.Error{Error: "the dashboard has no such page"})
		return
	}
	api.WriteJSON(w, http.StatusOK, notifier.Tab{URL: s.show(r.Context(), ask)})
}

func (s *Service) serveTake(w http.ResponseWriter, r *http.Request) {
	var tab notifier.Tab
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<10)).Decode(&tab); err != nil || !notifier.DashboardURL(tab.URL) {
		api.WriteJSON(w, http.StatusBadRequest, api.Error{Error: "url must be the tab's address on this computer"})
		return
	}
	// The address the tab was served from: another site's is not taken.
	if u, err := url.Parse(tab.URL); err != nil || r.Header.Get("Origin") != "" && r.Header.Get("Origin") != u.Scheme+"://"+u.Host {
		api.WriteJSON(w, http.StatusBadRequest, api.Error{Error: "url is not the tab's own"})
		return
	}
	if !s.take(r.PathValue("id"), tab.URL) {
		api.WriteJSON(w, http.StatusConflict, api.Error{Error: "another tab shows it"})
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
