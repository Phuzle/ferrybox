package monitor

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
)

// What is taken of one answer, at most. The probe itself stops at 4 MB.
const (
	mostRaw        = 6 << 20
	mostPlain      = 12 << 20
	mostLine       = 1 << 20
	mostSamples    = 30000
	mostNew        = 3000 // events, and alerts
	mostDisks      = 32
	mostContainers = 250
	mostNames      = 2000
	mostChannels   = 100
	mostOthers     = 20

	mostMemory = int64(1) << 50
	mostDisk   = int64(1) << 60
	mostRate   = int64(1) << 40
	mostCores  = 8192
)

// readScript runs the probe there, and asks Docker for the names of its
// containers when names is set and the user may. It changes nothing but the
// time of this ferrybox's seat, by which others see that it still comes. A login
// shell can say something of its own first, so there is a mark.
//
// The names go first: then the probe's answer, which can be long and is
// packed, is the rest.
func readScript(seat string, since, fine int64, names bool) string {
	ask := "no"
	if names {
		ask = "yes"
	}
	return fmt.Sprintf(`LC_ALL=C; export LC_ALL
%s=%s; export %s
p=%s
[ -x "$p" ] || { printf '\nferrybox-visit missing\n'; exit 0; }
d=skipped; n=
if [ %s = yes ]; then
	d=no
	if command -v docker >/dev/null 2>&1; then
		t=; command -v timeout >/dev/null 2>&1 && t='timeout 10'
		n=$($t docker ps -a --no-trunc --format '{{.ID}} {{.State}} {{.Names}}' 2>/dev/null </dev/null) && d=yes
	fi
fi
printf '\nferrybox-visit names=%%s\n' "$d"
[ $d = yes ] && printf '%%s\n' "$n" | head -n %d
printf 'ferrybox-read\n'
touch -c %s/%s 2>/dev/null
exec "$p" read -since %d -fine %d -gzip </dev/null
`, probe.SeatEnv, seat, probe.SeatEnv, probe.Program, ask, mostNames, probe.SeatsDir, seat, max(1, since), max(1, fine))
}

var (
	visitMark = []byte("\nferrybox-visit ")
	readMark  = []byte("ferrybox-read\n")
)

// answer is what a visit brought, checked, with the times of the server.
type answer struct {
	missing bool // the probe is not there
	// asked: Docker was asked for names, and answered.
	asked bool
	// refused: it was asked, and did not.
	refused bool
	names   map[string]name

	head    probe.Head
	samples []probe.Sample
	events  []probe.Event
	alerts  []probe.Alert
	end     probe.End
}

var (
	shortID       = regexp.MustCompile(`^[0-9a-f]{12}$`)
	fullID        = regexp.MustCompile(`^[0-9a-f]{12,64}$`)
	containerName = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}$`)
)

func parseAnswer(raw []byte) (answer, error) {
	var a answer
	i := bytes.Index(raw, visitMark)
	if i < 0 {
		return a, errGarbage
	}
	word, rest, ok := bytes.Cut(raw[i+len(visitMark):], []byte("\n"))
	if !ok {
		return a, errCut
	}
	switch string(word) {
	case "missing":
		a.missing = true
		return a, nil
	case "names=yes":
		a.asked, a.names = true, map[string]name{}
	case "names=no":
		a.refused = true
	case "names=skipped":
	default:
		return a, errGarbage
	}
	for {
		if body, ok := bytes.CutPrefix(rest, readMark); ok {
			return a, a.read(body)
		}
		var line []byte
		if line, rest, ok = bytes.Cut(rest, []byte("\n")); !ok {
			return a, errCut
		}
		f := strings.Fields(string(line))
		if !a.asked || len(f) < 3 || !fullID.MatchString(f[0]) || len(a.names) >= mostNames {
			continue
		}
		n, _, _ := strings.Cut(f[2], ",")
		if containerName.MatchString(n) {
			a.names[f[0][:12]] = name{n, f[1] == "running" || f[1] == "paused" || f[1] == "restarting"}
		}
	}
}

// read reads the probe's own answer.
func (a *answer) read(body []byte) error {
	if len(body) == 0 {
		return errCut
	}
	var in io.Reader = bytes.NewReader(body)
	if bytes.HasPrefix(body, []byte{0x1f, 0x8b}) {
		z, err := gzip.NewReader(in)
		if err != nil {
			return errCut
		}
		in = z
	}
	lines := bufio.NewScanner(io.LimitReader(in, mostPlain))
	lines.Buffer(make([]byte, 0, 64<<10), mostLine)
	first, ended := true, false
	for lines.Scan() {
		if len(bytes.TrimSpace(lines.Bytes())) == 0 {
			continue
		}
		var l probe.Line
		if err := json.Unmarshal(lines.Bytes(), &l); err != nil {
			return errGarbage
		}
		switch {
		case ended:
			return errGarbage
		case first:
			if l.Head == nil {
				return errGarbage
			}
			a.head, first = *l.Head, false
			if err := checkHead(&a.head); err != nil {
				return err
			}
		case l.Sample != nil:
			if len(a.samples) >= mostSamples {
				return errTooMuch
			}
			if checkSample(l.Sample, a.head) {
				a.samples = append(a.samples, *l.Sample)
			}
		case l.Event != nil:
			if len(a.events) >= mostNew {
				return errTooMuch
			}
			if checkEvent(l.Event) {
				a.events = append(a.events, *l.Event)
			}
		case l.Alert != nil:
			if len(a.alerts) >= mostNew {
				return errTooMuch
			}
			if checkAlert(l.Alert) {
				a.alerts = append(a.alerts, *l.Alert)
			}
		case l.End != nil:
			a.end, ended = *l.End, true
		}
	}
	switch err := lines.Err(); {
	case errors.Is(err, bufio.ErrTooLong):
		return errTooMuch
	case err != nil, !ended:
		return errCut // a cut gzip ends here too
	}
	return nil
}

// sane says whether a time can be one.
func sane(t time.Time) bool { return t.Year() >= 2000 && t.Year() < 2200 }

func within(v, most int64) int64 { return min(max(v, 0), most) }

func number(f float64) bool { return !math.IsNaN(f) && !math.IsInf(f, 0) }

func checkHead(h *probe.Head) error {
	if !sane(h.Now) {
		return errGarbage
	}
	h.Version, h.OS, h.Kernel = clean(h.Version, 40), clean(h.OS, 80), clean(h.Kernel, 80)
	h.Arch, h.BootID = clean(h.Arch, 20), clean(h.BootID, 64)
	h.Key, h.Config, h.ConfigError = clean(h.Key, 200), clean(h.Config, 100), clean(h.ConfigError, 300)
	h.Cores = int(within(int64(h.Cores), mostCores))
	h.Memory, h.Swap = within(h.Memory, mostMemory), within(h.Swap, mostMemory)
	if len(h.Disks) > mostDisks {
		h.Disks = h.Disks[:mostDisks]
	}
	for i := range h.Disks {
		d := &h.Disks[i]
		d.Mount, d.Size, d.Used = clean(d.Mount, 200), within(d.Size, mostDisk), within(d.Used, mostDisk)
	}
	if !number(h.Own.CPU) || h.Own.CPU < 0 || h.Own.CPU > 100*mostCores {
		h.Own.CPU = 0
	}
	h.Own.Memory, h.Own.Disk = within(h.Own.Memory, mostMemory), within(h.Own.Disk, mostDisk)
	channels := map[string]probe.ChannelState{}
	for id, c := range h.Channels {
		if id != clean(id, 100) || len(channels) >= mostChannels {
			continue
		}
		c.Error, c.Lost = clean(c.Error, 300), int(within(int64(c.Lost), 1<<30))
		channels[id] = c
	}
	h.Channels = channels
	if len(h.Others) > mostOthers {
		h.Others = h.Others[:mostOthers]
	}
	for i := range h.Others {
		o := &h.Others[i]
		if o.User = clean(o.User, 64); o.Seen != nil && !sane(*o.Seen) {
			o.Seen = nil
		}
	}
	return nil
}

// checkSample says whether a sample can be true. A part of it that is of no
// use is left out.
func checkSample(s *probe.Sample, h probe.Head) bool {
	switch {
	case s.Step != 15 && s.Step != 60, s.At <= 0,
		!number(s.CPU), s.CPU < 0, s.CPU > 105, !number(s.CPUMax),
		!number(s.Load), s.Load < 0, s.Load > 1e6,
		s.Memory < 0, s.Memory > mostMemory, h.Memory > 0 && s.Memory > 2*h.Memory, s.Swap < 0, s.Swap > mostMemory,
		s.Read < 0, s.Read > mostRate, s.Write < 0, s.Write > mostRate,
		s.NetIn < 0, s.NetIn > mostRate, s.NetOut < 0, s.NetOut > mostRate,
		len(s.Disks) > 4*mostDisks:
		return false
	}
	s.CPU = min(s.CPU, 100)
	s.CPUMax = min(max(s.CPU, s.CPUMax), 100)
	if len(s.Disks) > mostDisks {
		s.Disks = s.Disks[:mostDisks]
	}
	for _, d := range s.Disks {
		if d < 0 || d > mostDisk {
			s.Disks = nil
			break
		}
	}
	if len(s.Containers) == 0 {
		return true
	}
	ids := make([]string, 0, len(s.Containers))
	for id, u := range s.Containers {
		if shortID.MatchString(id) && number(u.CPU) && u.CPU >= 0 && u.CPU <= 105 && u.Memory >= 0 && u.Memory <= mostMemory {
			ids = append(ids, id)
		}
	}
	// Those that use the most, if there are too many.
	slices.SortFunc(ids, func(a, b string) int {
		x, y := s.Containers[a], s.Containers[b]
		if x.Memory != y.Memory {
			return int(min(max(y.Memory-x.Memory, -1), 1))
		}
		return strings.Compare(a, b)
	})
	use := map[string]probe.Use{}
	for _, id := range ids[:min(len(ids), mostContainers)] {
		u := s.Containers[id]
		u.CPU, u.Limit = min(u.CPU, 100), within(u.Limit, mostMemory)
		use[id] = u
	}
	s.Containers = use
	return true
}

var eventKinds = []string{probe.EventBoot, probe.EventStart, probe.EventOOM, probe.EventNew, probe.EventGone,
	probe.EventUnhealthy, probe.EventHealthy, probe.EventClock, probe.EventFreed}

func checkEvent(e *probe.Event) bool {
	if !slices.Contains(eventKinds, e.Kind) || !sane(e.At) || e.Container != "" && !shortID.MatchString(e.Container) {
		return false
	}
	if e.From != nil && (!sane(*e.From) || e.From.After(e.At)) {
		e.From = nil
	}
	e.Mount = clean(e.Mount, 200)
	e.Limit, e.Bytes, e.Count = within(e.Limit, mostMemory), within(e.Bytes, mostDisk), int(within(int64(e.Count), 1e6))
	return true
}

func checkAlert(a *probe.Alert) bool {
	if a.ID == "" || a.ID != clean(a.ID, 300) || !sane(a.At) || !number(a.Value) || !number(a.Worst) {
		return false
	}
	a.Rule, a.Kind = clean(a.Rule, 100), clean(a.Kind, 40)
	a.Container, a.Mount, a.Peer = clean(a.Container, 200), clean(a.Mount, 200), clean(a.Peer, 200)
	a.Title, a.Body = clean(a.Title, 200), clean(a.Body, 1000)
	if a.Ended != nil && !sane(*a.Ended) {
		a.Ended = nil
	}
	if !sane(a.Changed) {
		a.Changed = a.At
	}
	if len(a.Told) > 20 {
		a.Told = a.Told[:20]
	}
	for i := range a.Told {
		a.Told[i].Channel, a.Told[i].Error = clean(a.Told[i].Channel, 100), clean(a.Told[i].Error, 300)
	}
	return true
}

// offBy is how much a server's clock is ahead of here, in seconds, from what
// it showed and when that was. Up to 5 seconds are not corrected, and nor is
// a small change of a known difference: the samples would else move against
// each other.
func offBy(server, here time.Time, before float64) float64 {
	d := server.Sub(here).Seconds()
	switch {
	case math.Abs(d) <= 1, before == 0 && math.Abs(d) <= 5:
		return 0
	case before != 0 && math.Abs(d-before) <= 5:
		return before
	}
	return math.Round(d)
}

// shift puts all times right that are in an answer but the samples', whose
// place in the store is worked out from their own.
func (a *answer) shift(off float64) {
	if off == 0 {
		return
	}
	by := time.Duration(-off * float64(time.Second))
	fix := func(ts ...*time.Time) {
		for _, t := range ts {
			if t != nil && !t.IsZero() {
				*t = t.Add(by)
			}
		}
	}
	h := &a.head
	fix(&h.Now, &h.Alive, &h.Started, &h.Boot)
	for id, c := range h.Channels {
		fix(c.Sent, c.Failed)
		h.Channels[id] = c
	}
	for i := range a.events {
		fix(&a.events[i].At, a.events[i].From)
	}
	for i := range a.alerts {
		x := &a.alerts[i]
		fix(&x.At, x.Ended, &x.Changed)
		for _, t := range x.Told {
			fix(t.At)
		}
	}
}

// batchOf puts an answer in the form that is stored. names are all that are
// known, with the answer's.
func (a *answer) batchOf(names map[string]name, off float64, now time.Time, raw []int64) batch {
	b := batch{names: a.names, disks: map[string]map[int64]int64{}, events: slices.Clone(a.events), raw: raw}
	var newest *probe.Sample
	for i := range a.samples {
		if s := &a.samples[i]; newest == nil || s.At > newest.At {
			newest = s
		}
	}
	// called is what a container's figures are kept under. One that Docker
	// does not know any more, and that is gone, was a short job: its figures
	// are in the server's, and a series for each would only fill the disk.
	called := func(id string) string {
		if n, ok := names[id]; ok {
			return n.name
		}
		if a.asked && newest != nil {
			if _, runs := newest.Containers[id]; !runs {
				return ""
			}
		}
		return id
	}
	for i := range a.samples {
		s := &a.samples[i]
		at := s.At - int64(off)
		if at > now.Unix()+60 {
			continue // nobody can measure the future
		}
		res := fine
		if s.Step == 60 {
			res = minutes
		}
		// It is the average of the time before it: that is its place.
		begins := (at - res.step + res.step/2) / res.step * res.step
		p := point{ok: true}
		p.v = [metrics]int64{mCPU: hundredths(s.CPU), mCPUMax: hundredths(s.CPUMax), mLoad: hundredths(s.Load),
			mMemory: s.Memory / 1024, mSwap: s.Swap / 1024, mRead: s.Read, mWrite: s.Write, mIn: s.NetIn, mOut: s.NetOut}
		if len(s.Disks) > 0 {
			p.v[mDisk] = s.Disks[0] / 1024
		}
		b.slots = append(b.slots, slot{res, serverName, begins, p})
		use := map[string]*point{}
		for id, u := range s.Containers {
			n := called(id)
			if n == "" {
				continue
			}
			c := use[n]
			if c == nil {
				c = &point{ok: true}
				use[n] = c
			}
			c.v[mCPU] += hundredths(u.CPU)
			c.v[mCPUMax] = c.v[mCPU]
			c.v[mMemory] += u.Memory / 1024
		}
		for n, c := range use {
			b.slots = append(b.slots, slot{res, n, begins, *c})
		}
		if s.Step != 60 || len(s.Disks) != len(a.head.Disks) {
			continue
		}
		for i, used := range s.Disks {
			if used == 0 {
				continue // it was not there then
			}
			m := a.head.Disks[i].Mount
			if b.disks[m] == nil {
				b.disks[m] = map[int64]int64{}
			}
			hour := begins / 3600
			if old, ok := b.disks[m][hour]; !ok || used < old {
				b.disks[m][hour] = used
			}
		}
	}
	kept, keptRaw := b.events[:0], b.raw[:0:0]
	for i, e := range b.events {
		if e.At.After(now.Add(time.Minute)) {
			continue
		}
		given := e
		if e.Container != "" {
			n, ok := names[e.Container]
			switch {
			case ok:
				e.Container = n.name
			case a.asked && (e.Kind == probe.EventNew || e.Kind == probe.EventGone):
				continue // a short job, see above
			}
		}
		kept, keptRaw, b.given = append(kept, e), append(keptRaw, raw[i]), append(b.given, given)
	}
	b.events, b.raw = kept, keptRaw
	return b
}

func hundredths(f float64) int64 { return int64(math.Round(f * 100)) }
