package docker

import (
	"context"
	"fmt"
	"math"
	"net/http"
	"slices"
	"strings"
	"time"
)

// What is read once when an alert begins or ends: the end of a log, what a
// health check said, and what grew before it.

const (
	lookLimit = 10 * time.Second
	wordLines = 15
	mostWords = 4 << 10

	growSpan  = 6 * time.Hour
	growStep  = 5 * time.Minute
	growMost  = 3 // to show
	growAsk   = 8 // the biggest ones to look at
	growLeast = 200 << 20
	growShare = 1.3 // of what it was

	chartBefore  = 3 * time.Hour
	chartLongest = 7 * 24 * time.Hour
	chartPoints  = 240
)

// look finds out what else there is to know of a, which has just begun. The
// caller does not hold x.mu.
func (x *Alerts) look(ctx context.Context, a *alert, at time.Time) {
	ctx, cancel := context.WithTimeout(ctx, lookLimit)
	defer cancel()
	name := a.key.object
	var do func()
	switch a.key.kind {
	case AlertCrashLoop:
		if out := x.lastWords(ctx, name); out != nil {
			do = func() { a.more.Output = out }
		}
	case AlertHealth:
		if streak, said := x.check(ctx, name); streak > 0 || said != "" {
			do = func() {
				if streak > 0 {
					a.body = fmt.Sprintf("%d times in a row.", streak)
				}
				if said != "" {
					a.more.Output = &AlertOutput{Title: "What the check said", Text: said}
					line, _, _ := strings.Cut(said, "\n")
					a.body = strings.TrimSuffix(a.body, ".") + ": " + strings.TrimSuffix(cut(line, 120), ".") + "."
				}
			}
		}
	case AlertLowMemory, AlertOOM:
		x.mu.Lock()
		list, to := x.snap.Containers, at
		if a.key.kind == AlertOOM {
			list, to = x.oom.before, a.began()
		}
		x.mu.Unlock()
		if name != "" {
			list = slices.DeleteFunc(slices.Clone(list), func(c Container) bool { return c.Name != name })
		}
		grew := x.growing(ctx, list, to)
		var chart *AlertChart
		if a.key.kind == AlertOOM {
			chart = x.chart(ctx, a, to)
		}
		do = func() {
			a.more.Chart = chart
			if len(grew) > 0 {
				a.more.Steps = append(a.more.Steps, AlertStep{At: grew[0].Since, Text: grew[0].Container + " starts to grow"})
			}
			if name == "" {
				a.more.Growing = grew // of one container the chart says it
			}
		}
	}
	if do == nil {
		return
	}
	x.mu.Lock()
	defer x.mu.Unlock()
	do()
	x.keep(a)
}

// lastChart keeps what was measured until a was over.
func (x *Alerts) lastChart(ctx context.Context, a *alert) {
	if a.key.kind != AlertLowMemory && a.key.kind != AlertBusy {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, lookLimit)
	defer cancel()
	c := x.chart(ctx, a, a.ended)
	x.mu.Lock()
	defer x.mu.Unlock()
	a.more.Chart = c
	x.keep(a)
}

func (x *Alerts) lastWords(ctx context.Context, name string) *AlertOutput {
	c := x.Control
	if c == nil {
		return nil
	}
	cl, err := c.client()
	if err != nil {
		return nil
	}
	b, err := c.find(ctx, cl, name)
	if err != nil {
		return nil
	}
	logs, err := c.lastLines(ctx, cl, b, logsQuery{tail: wordLines})
	if err != nil && len(logs.Lines) == 0 {
		return nil
	}
	var text []string
	for _, l := range logs.Lines {
		text = append(text, HideText(l.Text))
	}
	if said := lastBytes(text); said != "" {
		return &AlertOutput{Title: "Its last words", Text: said}
	}
	return nil
}

// lastBytes are the last lines that are not too much together.
func lastBytes(lines []string) string {
	n, from := 0, len(lines)
	for from > 0 && n+len(lines[from-1]) < mostWords {
		from--
		n += len(lines[from]) + 1
	}
	if from == len(lines) && from > 0 {
		short, _ := cutText(lines[from-1], mostWords)
		return short
	}
	return strings.TrimSpace(strings.Join(lines[from:], "\n"))
}

// check reads how often a container's health check failed in a row, and what
// it said last.
func (x *Alerts) check(ctx context.Context, name string) (streak int, said string) {
	cl, _ := x.Engine.Client()
	if cl == nil {
		return 0, ""
	}
	var in struct {
		State struct {
			Health *struct {
				FailingStreak int
				Log           []struct{ Output string }
			}
		}
	}
	if err := cl.Do(ctx, http.MethodGet, "/containers/"+name+"/json", nil, nil, &in); err != nil || in.State.Health == nil {
		return 0, ""
	}
	h := in.State.Health
	if n := len(h.Log); n > 0 {
		var lines []string
		for line := range strings.SplitSeq(pemRE.ReplaceAllString(h.Log[n-1].Output, Hidden), "\n") {
			if line = strings.TrimSpace(cleanText(line)); line != "" {
				lines = append(lines, HideText(line))
			}
		}
		said = lastBytes(lines[max(0, len(lines)-wordLines):])
	}
	return h.FailingStreak, said
}

// growing finds which of the biggest containers used more and more before to.
func (x *Alerts) growing(ctx context.Context, list []Container, to time.Time) []AlertGrowing {
	st := x.Engine.store
	if st == nil {
		return nil
	}
	var out []AlertGrowing
	big := byMemory(list)
	for _, c := range big[:min(len(big), growAsk)] {
		s, err := st.until(ctx, c.Name, to, span{step: growStep, n: int(growSpan / growStep), from: fromMinutes})
		if err != nil {
			continue
		}
		if from, i, ok := grew(s.Memory, float64(c.Usage.Memory)); ok {
			out = append(out, AlertGrowing{Container: c.Name, From: int64(from), To: c.Usage.Memory,
				Since: s.From.Add(time.Duration(i) * growStep), Until: to.UTC(), Limit: c.MemLimit})
		}
	}
	slices.SortStableFunc(out, func(a, b AlertGrowing) int { return int(b.To-b.From) - int(a.To-a.From) })
	return out[:min(len(out), growMost)]
}

// grew says from where values went up to now, and from which one on: the last
// that was near the lowest.
func grew(values []*float64, now float64) (from float64, at int, ok bool) {
	from = math.Inf(1)
	for _, v := range values {
		if v != nil {
			from = min(from, *v)
		}
	}
	for i, v := range values {
		if v != nil && *v <= from*1.1 {
			at = i
		}
	}
	return from, at, now-from >= growLeast && now >= from*growShare
}

// chart is what was measured before a, up to to.
func (x *Alerts) chart(ctx context.Context, a *alert, to time.Time) *AlertChart {
	name, metric := a.key.object, "memory"
	switch a.key.kind {
	case AlertLowMemory, AlertOOM:
	case AlertBusy:
		if a.more.CPU {
			metric = "cpu"
		}
	default:
		return nil
	}
	if x.Engine.store == nil {
		return nil
	}
	before := chartBefore
	if name != "" {
		before = time.Hour
	}
	long := min(to.Sub(a.began())+before, chartLongest)
	step := (long/chartPoints + time.Minute - 1).Truncate(time.Minute)
	p := span{step: step, n: int(long / step), from: fromMinutes}
	if long <= time.Hour && name != "" {
		p.step, p.n, p.from = 20*time.Second, int(long/(20*time.Second)), fromDetail
	}
	s, err := x.Engine.store.until(ctx, name, to, p)
	if err != nil {
		return nil
	}
	c := &AlertChart{Metric: metric, Container: name, From: s.From, Step: s.Step, Values: s.Memory, Level: float64(a.more.Limit)}
	if metric == "cpu" {
		c.Values = s.CPU
	}
	if !slices.ContainsFunc(c.Values, func(v *float64) bool { return v != nil }) {
		return nil
	}
	return c
}
