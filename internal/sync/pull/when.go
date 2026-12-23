package pull

import (
	"fmt"
	"slices"
	"strings"
	"time"
)

// Kinds of a Timing.
const (
	EveryHours = "hours"
	Daily      = "daily"
	Weekly     = "weekly"
	// NoTimes is a job ferrybox does not start, but may call late.
	NoTimes = "none"
)

const (
	maxHours = 168
	// defaultAlertAfter is how long a job may go without a good backup,
	// unless its runs are further apart than that; then it is the time
	// between them and alertSlack.
	defaultAlertAfter = 48 * time.Hour
	alertSlack        = 24 * time.Hour
	minAlertSlack     = time.Hour
	maxAlertAfter     = 366 * 24 * time.Hour
)

var weekdays = []string{"sun", "mon", "tue", "wed", "thu", "fri", "sat"}

// Timing says when a job runs, and when it is late.
type Timing struct {
	Kind string `json:"kind"`
	// Hours is for EveryHours.
	Hours int `json:"hours,omitempty"`
	// At is HH:MM in this machine's time zone, for Daily and Weekly.
	At string `json:"at,omitempty"`
	// Weekday is sun to sat, for Weekly.
	Weekday string `json:"weekday,omitempty"`
	// AlertAfter is how many seconds without a good backup make the job
	// late: 0 is the default for the kind, -1 never.
	AlertAfter int64 `json:"alertAfter"`
}

func (t Timing) check() error {
	want := Timing{Kind: t.Kind, AlertAfter: t.AlertAfter}
	switch t.Kind {
	case EveryHours:
		want.Hours = t.Hours
		if t.Hours < 1 || t.Hours > maxHours {
			return invalid("a job runs every 1 to %d hours", maxHours)
		}
	case Daily, Weekly:
		want.At = t.At
		if _, err := time.Parse("15:04", t.At); err != nil || len(t.At) != 5 {
			return invalid("%q is not a time of day, such as 03:00", t.At)
		}
		if t.Kind == Weekly {
			want.Weekday = t.Weekday
			if !slices.Contains(weekdays, t.Weekday) {
				return invalid("%q is not a day: %s", t.Weekday, strings.Join(weekdays, ", "))
			}
		}
	case NoTimes:
	default:
		return invalid("%q is not a kind of schedule: %s, %s, %s or %s", t.Kind, EveryHours, Daily, Weekly, NoTimes)
	}
	if t != want {
		return invalid("a %s schedule does not take all of these fields", t.Kind)
	}
	after := time.Duration(t.AlertAfter) * time.Second
	switch {
	case t.Kind == NoTimes && t.AlertAfter <= 0:
		return invalid("without a schedule, say after how long the job is late")
	case t.AlertAfter < -1 || t.AlertAfter > int64(maxAlertAfter/time.Second):
		return invalid("a job is late after at most a year; 0 is the default and -1 is never")
	case t.AlertAfter > 0 && after < t.gap()+minAlertSlack:
		return invalid("this job would be late between two runs: allow at least %s", hours(t.gap()+minAlertSlack))
	}
	return nil
}

func hours(d time.Duration) string {
	if d == time.Hour {
		return "1 hour"
	}
	return fmt.Sprintf("%d hours", d/time.Hour)
}

// gap is the time between two runs.
func (t Timing) gap() time.Duration {
	switch t.Kind {
	case EveryHours:
		return time.Duration(t.Hours) * time.Hour
	case Daily:
		return 24 * time.Hour
	case Weekly:
		return 7 * 24 * time.Hour
	}
	return 0
}

// lateAfter is how old the last good backup may be; 0 means never late.
func (t Timing) lateAfter() time.Duration {
	switch {
	case t.AlertAfter > 0:
		return time.Duration(t.AlertAfter) * time.Second
	case t.AlertAfter < 0 || t.Kind == NoTimes:
		return 0
	}
	return max(defaultAlertAfter, t.gap()+alertSlack)
}

// first is the first run of a job whose last good backup was good (which
// may be zero).
func (t Timing) first(now, good time.Time, zone *time.Location) time.Time {
	if t.Kind != EveryHours {
		return t.next(now, now, zone)
	}
	if at := good.Add(t.gap()); !good.IsZero() && at.After(now) && !good.After(now) {
		return at
	}
	return now
}

// next is the run after the one planned for slot, which starts at now: one
// run stands for all that were missed.
func (t Timing) next(slot, now time.Time, zone *time.Location) time.Time {
	if t.Kind == EveryHours {
		// Keeping to the slots, unless that is soon after a late start.
		if at := slot.Add(t.gap()); at.Sub(now) >= t.gap()/2 {
			return at
		}
		return now.Add(t.gap())
	}
	at, _ := time.Parse("15:04", t.At)
	y, m, d := now.In(zone).Date()
	for i := 0; ; i++ {
		day := time.Date(y, m, d+i, 12, 0, 0, 0, time.UTC)
		if t.Kind == Weekly && weekdays[day.Weekday()] != t.Weekday {
			continue
		}
		if s := onDay(day, at.Hour(), at.Minute(), zone); s.After(now) {
			return s
		}
	}
}

// onDay is hour:minute of a day in zone. Where the clock skips it, it is as
// long after midnight as on other days (02:30 becomes 03:30), and where it
// comes twice, the first. time.Date leaves both open.
func onDay(day time.Time, hour, minute int, zone *time.Location) time.Time {
	y, m, d := day.Date()
	utc := time.Date(y, m, d, hour, minute, 0, 0, time.UTC)
	at := func(offsetOf time.Time) time.Time {
		_, off := offsetOf.In(zone).Zone()
		return utc.Add(-time.Duration(off) * time.Second).In(zone)
	}
	before, after := at(utc.Add(-24*time.Hour)), at(utc.Add(24*time.Hour))
	right := func(t time.Time) bool { return t.Hour() == hour && t.Minute() == minute && t.Day() == d }
	if !right(before) && right(after) {
		return after
	}
	return before
}
