package agent

import (
	"bufio"
	"compress/gzip"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/probe/store"
)

// maxAnswer is how much one answer has, before gzip.
const maxAnswer = 4 << 20

// Ask is what `ferrybox-probe read` was asked.
type Ask struct {
	Data, Run string
	Seats     string // the folder with the seats; "" for none
	Seat      string // who asks, "" for one without
	Version   string
	Since     int64
	Fine      int64 // below 0: none
	Gzip      bool
	Now       time.Time
}

type answer struct {
	w    *bufio.Writer
	e    *json.Encoder
	size int
	err  error
}

func (a *answer) Write(b []byte) (int, error) {
	a.size += len(b)
	return a.w.Write(b)
}

func (a *answer) line(l probe.Line) {
	if a.err == nil {
		a.err = a.e.Encode(l)
	}
}

// Answer writes what is new, from the files alone: the probe may be stopped,
// or write at the same time.
func Answer(w io.Writer, q Ask) error {
	if q.Gzip {
		z, _ := gzip.NewWriterLevel(w, gzip.BestSpeed)
		if err := answerPlain(z, q); err != nil {
			return err
		}
		return z.Close()
	}
	return answerPlain(w, q)
}

func answerPlain(w io.Writer, q Ask) error {
	out := &answer{w: bufio.NewWriterSize(w, 32<<10)}
	out.e = json.NewEncoder(out)
	path := func(name string) string { return filepath.Join(q.Data, name) }

	seated := probe.ValidSeat(q.Seat) && q.Seats != "" && isDir(filepath.Join(q.Seats, q.Seat))
	if !seated {
		q.Seat = ""
	}
	var now current
	var mine *seatHead
	if b, err := store.ReadPlain(filepath.Join(q.Run, nowFile), 4<<20); err != nil || json.Unmarshal(b, &now) != nil || now.Head.Alive.IsZero() {
		// It does not run. What it knew last is in the state.
		now = current{}
		var s saved
		if b, err := store.ReadSlots(path(stateFile)); err == nil && b != nil && json.Unmarshal(b, &s) == nil {
			now.Head = s.Head
		}
		if seated {
			var s seatSaved
			if b, err := store.ReadSlots(seatFile(q.Data, q.Seat)); err == nil && b != nil && json.Unmarshal(b, &s) == nil {
				mine = &seatHead{Config: s.Config, ConfigError: s.ConfigError, Channels: s.Channels}
			}
		}
	} else if x, ok := now.Seats[q.Seat]; ok {
		mine = &x
	}
	head := now.Head
	old := head.Config != ""
	if head.Seat = seated; seated {
		head.Config, head.ConfigError, head.Channels = "", "", nil
		if mine != nil {
			head.Config, head.ConfigError, head.Channels = mine.Config, mine.ConfigError, mine.Channels
		}
	}
	head.Others = others(q.Seats, q.Seat, seated && old)
	head.Protocol, head.Now = probe.Protocol, q.Now.UTC()
	if head.Version == "" {
		head.Version = q.Version
	}
	if head.Disks == nil {
		head.Disks = []probe.Disk{}
	}
	out.line(probe.Line{Head: &head})

	limit := q.Now.Unix() + 60
	set := q.Since > limit || q.Fine > limit
	if set {
		// The clock was set back. What was written since then is new, and
		// what has a time that is still to come was written before.
		back := q.Now.Add(-time.Hour).Unix()
		readLog(path(eventFile), 0, func(l logged) {
			if l.Event != nil && l.Event.Kind == probe.EventClock && l.Event.From != nil && l.Event.At.Before(*l.Event.From) {
				back = l.Event.At.Unix() - 1
			}
		})
		if q.Since > limit {
			q.Since = back
		}
		if q.Fine > limit {
			q.Fine = back
		}
	}

	// The minutes first, to know how far this answer goes.
	end := probe.End{Next: q.Since}
	var minutes []probe.Sample
	size := 0
	err := store.ReadSeries(path(minuteFile), q.Since, func(p store.Point) bool {
		if set && p.At > limit {
			return true
		}
		s := place(p, head.Disks)
		if size += weight(s); size > maxAnswer-256<<10 {
			end.More = true
			return false
		}
		minutes = append(minutes, s)
		end.Next = s.At
		return true
	})
	if err != nil {
		return err
	}

	// An alert that changed twice is given once, as it is now.
	last := map[string]int{}
	var alerts []probe.Alert
	if err := readLog(path(alertFile), q.Since, func(l logged) {
		if l.Alert == nil || l.Seat != q.Seat || set && l.At > limit || end.More && l.At > end.Next {
			return
		}
		if i, ok := last[l.Alert.ID]; ok {
			alerts[i] = *l.Alert
			return
		}
		last[l.Alert.ID] = len(alerts)
		alerts = append(alerts, *l.Alert)
	}); err != nil {
		return err
	}
	if err := readLog(path(eventFile), q.Since, func(l logged) {
		if l.Event != nil && !(set && l.At > limit) && !(end.More && l.At > end.Next) {
			out.line(probe.Line{Event: l.Event})
		}
	}); err != nil {
		return err
	}
	for i := range alerts {
		out.line(probe.Line{Alert: &alerts[i]})
	}
	for i := range minutes {
		out.line(probe.Line{Sample: &minutes[i]})
	}

	if q.Fine >= 0 && !end.More {
		at := q.Fine
		add := func(s probe.Sample) bool {
			if out.size+weight(s) > maxAnswer {
				end.More = true
				return false
			}
			at = s.At
			out.line(probe.Line{Sample: &s})
			return out.err == nil
		}
		if err := store.ReadSeries(path(fineFile), q.Fine, func(p store.Point) bool {
			return set && p.At > limit || add(place(p, head.Disks))
		}); err != nil {
			return err
		}
		for _, s := range now.Fine {
			if s.At > at && !end.More && !add(s) {
				break
			}
		}
	}
	out.line(probe.Line{End: &end})
	if out.err != nil {
		return out.err
	}
	return out.w.Flush()
}

func isDir(path string) bool {
	st, err := os.Lstat(path)
	return err == nil && st.IsDir()
}

// others are the seats that are not the asker's. ferrybox touches its folder
// when it comes. old: there are settings of one without a seat.
func others(folder, mine string, old bool) []probe.Other {
	var out []probe.Other
	list, _ := os.ReadDir(folder)
	for _, f := range list {
		if !f.IsDir() || !probe.ValidSeat(f.Name()) || f.Name() == mine {
			continue
		}
		if st, err := f.Info(); err == nil {
			seen := st.ModTime().UTC().Truncate(time.Second)
			out = append(out, probe.Other{User: ownerOf(st), Seen: &seen})
		}
	}
	if old {
		out = append(out, probe.Other{Old: true})
	}
	return out
}

// weight is about how long a sample's line is.
func weight(s probe.Sample) int { return 200 + 60*len(s.Containers) }

// place puts a sample's disks in the order of the Head's.
func place(p store.Point, disks []probe.Disk) probe.Sample {
	s := p.Sample
	s.Disks = make([]int64, len(disks))
	for i, d := range disks {
		if at := slices.Index(p.Mounts, d.Mount); at >= 0 {
			s.Disks[i] = p.Sample.Disks[at]
		}
	}
	return s
}

// readLog reads what was written in the second since or later.
func readLog(path string, since int64, do func(logged)) error {
	return store.Read(path, since-1, nil, func(b []byte) {
		var l logged
		if json.Unmarshal(b, &l) == nil && l.At >= since {
			do(l)
		}
	})
}
