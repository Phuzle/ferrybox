package judge

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/probe"
)

// What alerts say: short, with figures, and without the server's name, which
// the message has already.

// size is 645 MB, 5.2 GB, 17 GB.
func size(n int64) string {
	f, unit := float64(max(n, 0)), "bytes"
	for _, u := range []string{"KB", "MB", "GB", "TB", "PB"} {
		if f < 1000 {
			break
		}
		f, unit = f/1024, u
	}
	if f < 9.95 && (unit == "GB" || unit == "TB" || unit == "PB") {
		return strings.TrimSuffix(strconv.FormatFloat(f, 'f', 1, 64), ".0") + " " + unit
	}
	return strconv.FormatFloat(math.Round(f), 'f', 0, 64) + " " + unit
}

func percent(f float64) string { return strconv.Itoa(int(math.Floor(f+1e-9))) + "%" }

// long is 48 seconds, 35 min, 3 hours, 2 days.
func long(d time.Duration) string {
	n, unit := int(d.Round(time.Second).Seconds()), "second"
	switch {
	case d >= 48*time.Hour:
		n, unit = int(d.Round(time.Hour).Hours()/24), "day"
	case d >= 2*time.Hour:
		n, unit = int(d.Round(time.Minute).Hours()), "hour"
	case d >= 100*time.Second:
		return strconv.Itoa(int(d.Round(time.Minute).Minutes())) + " min"
	case d >= time.Minute:
		return "1 min"
	}
	if n = max(n, 0); n != 1 {
		unit += "s"
	}
	return strconv.Itoa(n) + " " + unit
}

func days(f float64) string {
	n := int(math.Round(f))
	switch {
	case f < 1:
		return "less than a day"
	case n <= 1:
		return "about a day"
	}
	return "about " + strconv.Itoa(n) + " days"
}

func times(n int) string {
	switch n {
	case 1:
		return "once"
	case 2:
		return "twice"
	}
	return strconv.Itoa(n) + " times"
}

func diskName(mount string) string {
	if mount == "/" {
		return "Disk"
	}
	return "Disk " + mount
}

// gains says how fast a disk fills up, "" when it does not or nobody knows.
func gains(p Pace) string {
	if !p.Known || p.PerDay < 1<<20 {
		return ""
	}
	return "gains " + size(int64(p.PerDay)) + " a day"
}

func diskWords(d probe.Disk, full float64, left int64, p Pace, worst float64, took time.Duration) words {
	w := words{Title: diskName(d.Mount) + " " + percent(full) + " full", Body: size(left) + " left."}
	if g := gains(p); g != "" {
		w.Body = size(left) + " left, and it " + g + "."
		if n := float64(left) / p.PerDay; n < 60 {
			w.Body += " Full in " + days(n) + "."
		}
	}
	w.PastTitle = diskName(d.Mount) + " " + percent(worst) + " full"
	w.PastBody = "It was, for " + long(took) + ". Now it is " + percent(full) + "."
	w.OverTitle = diskName(d.Mount) + " has room again"
	w.OverBody = percent(full) + " full, " + size(left) + " left. It was up to " + percent(worst) + "."
	return w
}

func soonWords(d probe.Disk, full, left, worst float64, p Pace) words {
	now := percent(full) + " now, and it "
	if g := gains(p); g != "" {
		now += g + "."
	} else {
		now += "does not grow."
	}
	return words{
		Title: diskName(d.Mount) + " full in " + days(left), Body: now,
		PastTitle: diskName(d.Mount) + " would have been full in " + days(worst), PastBody: now,
		OverTitle: diskName(d.Mount) + " will not be full soon", OverBody: now,
	}
}

func memoryWords(limit, used float64, left, total int64, worst float64, took time.Duration, who string) words {
	over := "over " + percent(limit)
	return words{
		Title: "Memory " + over, Body: strings.TrimSpace(size(left) + " of " + size(total) + " left. " + who),
		PastTitle: "Memory " + over, PastBody: "For " + long(took) + ", highest " + percent(worst) + ".",
		OverTitle: "Memory has room again",
		OverBody:  percent(used) + " in use. It was " + over + " for " + long(took) + ", highest " + percent(worst) + ".",
	}
}

func cpuWords(limit, cpu, worst float64, took time.Duration, who string) words {
	over := "over " + percent(limit)
	w := words{
		Title: "CPU busy for " + long(took), Body: strings.TrimSpace("Over " + percent(limit) + ", now " + percent(cpu) + ". " + who),
		PastTitle: "CPU busy for " + long(took), PastBody: "Over " + percent(limit) + ", highest " + percent(worst) + ".",
		OverTitle: "CPU is not busy any more",
		OverBody:  percent(cpu) + " now. It was " + over + " for " + long(took) + ".",
	}
	if took < time.Minute {
		w.Title = "CPU busy"
	}
	return w
}

// biggest names the container that uses the most memory, if it is a good part
// of all.
func (j *Judge) biggest(in Input) string {
	var top *Line
	for _, l := range j.Lines {
		if l.Gone.IsZero() && (top == nil || l.Memory > top.Memory) {
			top = l
		}
	}
	if top == nil || top.Memory < in.Memory/10 {
		return ""
	}
	return top.title() + " uses the most, " + size(top.Memory) + "."
}

func (j *Judge) busiest(in Input) string {
	var top *Line
	most := 0.0
	for _, l := range j.Lines {
		if c := in.Containers[l.ID].CPU; l.Gone.IsZero() && c > most {
			top, most = l, c
		}
	}
	if top == nil || most < 20 {
		return ""
	}
	return top.title() + " uses the most, " + percent(most) + "."
}

func bootWords(off time.Duration, clean bool) (title, body string) {
	body = "Off for about " + long(off) + "."
	if off < 0 {
		body = ""
	}
	if !clean {
		body += " It was not shut down properly: a crash, or no power."
	}
	return "The server restarted", strings.TrimSpace(body)
}

func oomWords(name string, limit, left, total int64, n int) (title, body string) {
	who := name
	if who == "" {
		who = "Something"
	}
	title = who + " was ended for lack of memory"
	if n > 1 {
		title = who + " was ended " + times(n) + " for lack of memory"
	}
	room := total > 0 && left > total/10
	switch {
	case limit > 0 && room:
		body = "At its own limit of " + size(limit) + ". The server itself has room left."
	case limit > 0:
		body = "Its own limit is " + size(limit) + ", and the server has " + size(left) + " of " + size(total) + " left."
	case name != "":
		body = "It has no limit of its own. The server has " + size(left) + " of " + size(total) + " left now."
	default:
		body = "It was not in a container, or in one that is gone. The server has " + size(left) + " of " + size(total) + " left now."
	}
	return title, body
}

func loopWords(name string, all, recent int, took, within time.Duration) words {
	w := words{
		Title: name + " keeps restarting", Body: capital(times(recent)) + " in " + long(within) + ".",
		PastTitle: name + " kept restarting", PastBody: capital(times(all)) + " in " + long(took) + ".",
		OverTitle: name + " runs again", OverBody: "It was restarted " + times(all) + " in " + long(took) + ".",
	}
	return w
}

func capital(s string) string { return strings.ToUpper(s[:1]) + s[1:] }

// listed is "a, b and c", or "a, b, c and 4 more".
func listed(names []string) string {
	const most = 6
	if len(names) > most+1 {
		return fmt.Sprintf("%s and %d more", strings.Join(names[:most], ", "), len(names)-most)
	}
	if len(names) == 1 {
		return names[0]
	}
	return strings.Join(names[:len(names)-1], ", ") + " and " + names[len(names)-1]
}

func goneWords(names []string, took time.Duration) words {
	if len(names) == 1 {
		n := names[0]
		return words{
			Title: n + " is gone", Body: "It ended " + long(took) + " ago, and nothing took its place.",
			PastTitle: n + " was gone for " + long(took), PastBody: "It runs again.",
			OverTitle: n + " runs again", OverBody: "It was gone for " + long(took) + ".",
		}
	}
	many := strconv.Itoa(len(names)) + " containers"
	return words{
		Title: many + " are gone", Body: listed(names) + " ended, and nothing took their place.",
		PastTitle: many + " were gone for " + long(took), PastBody: listed(names) + ". They run again.",
		OverTitle: many + " run again", OverBody: listed(names) + " were gone for " + long(took) + ".",
	}
}

func healthWords(name string, took time.Duration) words {
	return words{
		Title: name + " fails its health check", Body: "Docker calls it unhealthy.",
		PastTitle: name + " failed its health check", PastBody: "For " + long(took) + ".",
		OverTitle: name + " is healthy again", OverBody: "It failed its health check for " + long(took) + ".",
	}
}

func peerWords(peer, here string, took time.Duration) words {
	return words{
		Title: peer + " does not answer", Body: here + " has not reached it for " + long(took) + ".",
		PastTitle: peer + " did not answer", PastBody: here + " could not reach it for " + long(took) + ".",
		OverTitle: peer + " answers again", OverBody: here + " could not reach it for " + long(took) + ".",
	}
}
