package agent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/probe/judge"
	"github.com/Phuzle/ferrybox/internal/probe/store"
	"github.com/Phuzle/ferrybox/internal/send"
)

// looseFor is how long the open alerts of settings that are gone wait for new
// ones that have their rules: an update gives a ferrybox its seat, and what
// it was told of already is not told again.
const looseFor = time.Hour

// seat is what one ferrybox has here (probe.SeatsDir), with a judge of its
// own. The first one, without a name, is that of the ferryboxes without a
// seat. It is always there, and its judge tells the events, which are the
// same for all.
type seat struct {
	id    string
	inbox string // the file in which its ferrybox leaves a Config
	copy  string // where that is kept, sealed, as it came
	judge *judge.Judge
	seatState
	state *store.Slots // nil for the first one, which is in the state file

	file    os.FileInfo          // of the inbox, when it was last read
	peers   map[string]bool      // whether they answer
	asked   map[string]time.Time // peers: when next
	test    *send.Channel        // that a test message waits for
	trying  string               // the channel that one is on its way to
	calling bool                 // a sign of life is on its way
	gone    bool
}

// seatState is what is kept of a seat, beside its judge.
type seatState struct {
	Sum         string    `json:"sum,omitempty"` // of the last sealed Config that was looked at
	Made        time.Time `json:"made,omitzero"`
	Tested      time.Time `json:"tested,omitzero"` // At of the last Test that was sent
	Config      string    `json:"config,omitempty"`
	ConfigError string    `json:"config_error,omitempty"`
}

// seatSaved is a seat's state file. Its Channels are as shown.
type seatSaved struct {
	seatState
	Judge    judge.State                   `json:"judge"`
	Channels map[string]probe.ChannelState `json:"channels,omitempty"`
}

// seatHead is a seat's part of the now file.
type seatHead struct {
	Config      string                        `json:"config"`
	ConfigError string                        `json:"config_error,omitempty"`
	Channels    map[string]probe.ChannelState `json:"channels,omitempty"`
}

func seatFile(data, id string) string { return filepath.Join(data, "seat-"+id) }

func newSeat(id, inbox, copy string) *seat {
	return &seat{id: id, inbox: inbox, copy: copy, peers: map[string]bool{}, asked: map[string]time.Time{}}
}

// seatNames are the seats that ferrybox made.
func (a *Agent) seatNames() ([]string, error) {
	if a.o.Seats == "" {
		return nil, nil
	}
	list, err := os.ReadDir(a.o.Seats)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []string
	for _, f := range list {
		if f.IsDir() && probe.ValidSeat(f.Name()) {
			out = append(out, f.Name())
		}
	}
	return out, nil
}

// openSeats takes up the seats of the last run, also those that are gone
// meanwhile: findSeats sees that, and says goodbye.
func (a *Agent) openSeats(now time.Time) {
	names, err := a.seatNames()
	a.trouble("seats", err)
	list, _ := os.ReadDir(a.o.Data)
	for _, f := range list {
		id, _ := strings.CutPrefix(f.Name(), "seat-")
		if id, _, _ = strings.Cut(id, "."); probe.ValidSeat(id) && !slices.Contains(names, id) {
			names = append(names, id)
		}
	}
	for _, id := range names {
		if len(a.seats) <= probe.MostSeats {
			a.openSeat(id, now)
		}
	}
}

func (a *Agent) openSeat(id string, now time.Time) {
	s := newSeat(id, filepath.Join(a.o.Seats, id, probe.SeatFile), seatFile(a.o.Data, id)+".config")
	var last []byte
	var err error
	s.state, last, err = store.OpenSlots(seatFile(a.o.Data, id))
	a.trouble("files of a seat", err)
	var saved seatSaved
	if last == nil || json.Unmarshal(last, &saved) != nil {
		// A new one knows the containers as well as those that are here.
		from := a.seats[0]
		for _, s := range a.seats {
			if s.judge.Config != nil {
				from = s // it knows their names
			}
		}
		saved = seatSaved{Judge: from.judge.Copy()}
	}
	s.seatState, s.judge = saved.seatState, judge.New(saved.Judge, nil)
	a.seats = append(a.seats, s)
	a.loadConfig(s, now)
}

// findSeats looks which seats there are now.
func (a *Agent) findSeats(ctx context.Context, now time.Time) {
	names, err := a.seatNames()
	a.trouble("seats", err)
	if err != nil {
		return
	}
	a.seats = slices.DeleteFunc(a.seats, func(s *seat) bool {
		if s.id == "" || slices.Contains(names, s.id) {
			return false
		}
		s.gone = true
		s.state.Close()
		os.Remove(seatFile(a.o.Data, s.id))
		os.Remove(s.copy)
		a.o.Log("a ferrybox has left")
		a.forget(ctx, s.judge.Config, nil)
		return true
	})
	for _, id := range names {
		if slices.ContainsFunc(a.seats, func(s *seat) bool { return s.id == id }) {
			continue
		}
		if len(a.seats) > probe.MostSeats {
			a.trouble("one more seat", errors.New("there are too many"))
			return
		}
		a.openSeat(id, now)
		a.o.Log("a ferrybox has joined")
	}
}

// saveSeat writes a seat's state down; the first one's is in the state file.
func (s *seat) save() error {
	x := seatSaved{seatState: s.seatState, Judge: s.judge.State, Channels: s.channels()}
	return writeState(s.state, func(less bool) any {
		if less {
			x.Judge.Lines, x.Judge.Looked = nil, false
		}
		return x
	})
}

// writeState writes what fits: what is open and told matters more than which
// containers there were (less).
func writeState(to *store.Slots, state func(less bool) any) error {
	b, err := json.Marshal(state(false))
	if err != nil {
		return err
	}
	if err = to.Write(b); errors.Is(err, store.ErrTooLarge) {
		if b, err = json.Marshal(state(true)); err == nil {
			err = to.Write(b)
		}
	}
	return err
}

// loadConfig takes up the Config of the last run.
func (a *Agent) loadConfig(s *seat, now time.Time) {
	b, err := store.ReadPlain(s.copy, probe.MaxSealed)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			a.trouble("settings", err)
		}
		s.Sum = "" // the inbox may still have it
		s.Config, s.Made = "", time.Time{}
		return
	}
	c, err := probe.Open(a.o.Key, b)
	if err != nil {
		s.Sum, s.Config = "", ""
		s.Made = time.Time{}
		s.ConfigError = "The settings on the server are for another key: " + err.Error() + "."
		return
	}
	a.useConfig(s, tidyConfig(c), now)
}

func (a *Agent) useConfig(s *seat, c probe.Config, now time.Time) {
	s.Made = c.Made
	s.Config, s.ConfigError = c.ID, ""
	first := s.judge.Config == nil
	s.judge.SetConfig(&c, now)
	if first && now.Sub(a.looseAt).Abs() < looseFor {
		a.loose = s.judge.Adopt(a.loose, now)
	}
	s.test = nil
	if t := c.Test; t != nil && !t.At.Equal(s.Tested) && now.Sub(t.At) <= testKept {
		if i := slices.IndexFunc(c.Channels, func(x send.Channel) bool { return x.ID == t.Channel }); i >= 0 {
			s.test = &c.Channels[i]
		}
	}
	for peer := range s.peers {
		if !slices.ContainsFunc(c.Peers, func(p probe.Peer) bool { return p.Host == peer }) {
			delete(s.peers, peer)
			delete(s.asked, peer)
		}
	}
}

// takeConfig looks into a seat's inbox. The folder belongs to another user, so
// nothing in it is trusted before it opens with our key, and even then it is
// only settings.
func (a *Agent) takeConfig(ctx context.Context, s *seat, now time.Time) {
	st, err := os.Lstat(s.inbox)
	if err != nil {
		return
	}
	if s.file != nil && s.Sum != "" && os.SameFile(st, s.file) && st.ModTime().Equal(s.file.ModTime()) && st.Size() == s.file.Size() {
		return
	}
	b, err := store.ReadPlain(s.inbox, probe.MaxSealed)
	if err != nil {
		if !errors.Is(err, fs.ErrNotExist) {
			a.refuse(s, "The file in the inbox cannot be read.")
		}
		return
	}
	s.file = st
	h := sha256.Sum256(b)
	if sum := hex.EncodeToString(h[:]); sum == s.Sum {
		return
	} else {
		s.Sum = sum
	}
	c, err := probe.Open(a.o.Key, b)
	if err != nil {
		a.refuse(s, strings.ToUpper(err.Error()[:1])+err.Error()[1:]+".")
		return
	}
	// An older one is a copy that somebody kept. But a clock that was wrong
	// once must not lock everything out for ever.
	if c.Made.Before(s.Made) && s.Made.Before(now.Add(time.Hour)) {
		a.refuse(s, "These settings are older than those in use.")
		return
	}
	old := s.judge.Config
	c = tidyConfig(c)
	a.trouble("settings", store.WriteWhole(s.copy, b, 0o600, true))
	a.useConfig(s, c, now)
	a.o.Log("new settings: %d rules, %d channels", len(c.Rules), len(c.Channels))
	a.forget(ctx, old, &c)
}

func (a *Agent) refuse(s *seat, why string) {
	s.ConfigError = why
	a.trouble("settings", errors.New(why))
}

// channels is how each channel did. While a test is on its way to one, there
// is no error there: ferrybox would take an older one for the test's.
func (s *seat) channels() map[string]probe.ChannelState {
	out := maps.Clone(s.judge.Channels)
	hide := func(id string) {
		if state, ok := out[id]; ok {
			state.Error = ""
			out[id] = state
		}
	}
	hide(s.trying)
	if s.test != nil {
		hide(s.test.ID)
	}
	return out
}

// heads are what the readers of the now file see of the seats.
func (a *Agent) heads() map[string]seatHead {
	out := map[string]seatHead{}
	for _, s := range a.seats[1:] {
		out[s.id] = seatHead{Config: s.Config, ConfigError: s.ConfigError, Channels: s.channels()}
	}
	return out
}
