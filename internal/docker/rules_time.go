package docker

import (
	"fmt"
	"os"
	"time"
)

// clockTime is a time of day, in minutes.
type clockTime int

func parseClock(s string) (clockTime, bool) {
	t, err := time.Parse("15:04", s)
	if err != nil || len(s) != 5 {
		return 0, false
	}
	return clockTime(t.Hour()*60 + t.Minute()), true
}

// hourText is "10 pm" or "10:30 pm".
func hourText(s string) string {
	c, ok := parseClock(s)
	if !ok {
		return s
	}
	h, m, half := int(c)/60, int(c)%60, "am"
	if h >= 12 {
		half = "pm"
	}
	if h %= 12; h == 0 {
		h = 12
	}
	if m == 0 {
		return fmt.Sprintf("%d %s", h, half)
	}
	return fmt.Sprintf("%d:%02d %s", h, m, half)
}

// on is this time of day days after the day of t. A time that the clock skips
// when summer time begins is when it goes on, and one that comes twice when
// it ends is the first of the two.
func (c clockTime) on(t time.Time, days int) time.Time {
	loc := t.Location()
	y, mo, d := t.Date()
	h, m := int(c)/60, int(c)%60
	at := time.Date(y, mo, d+days, h, m, 0, 0, loc)
	start, end := at.ZoneBounds()
	want, got := time.Date(y, mo, d+days, h, m, 0, 0, time.UTC), time.Date(at.Year(), at.Month(), at.Day(), at.Hour(), at.Minute(), 0, 0, time.UTC)
	switch {
	case got.Before(want):
		return end
	case got.After(want):
		return start
	}
	if !start.IsZero() {
		_, now := at.Zone()
		_, before := start.Add(-time.Nanosecond).Zone()
		if first := at.Add(-time.Duration(before-now) * time.Second); first.Before(start) {
			return first
		}
	}
	return at
}

// firstAt is the first time that it is c, at from or after it.
func (c clockTime) firstAt(from time.Time) time.Time {
	for day := 0; ; day++ {
		if at := c.on(from, day); !at.Before(from) || day > 2 {
			return at
		}
	}
}

// within says whether t is between two times of day, over midnight too.
func within(t time.Time, from, to clockTime) bool {
	c := clockTime(t.Hour()*60 + t.Minute())
	if from <= to {
		return c >= from && c < to
	}
	return c >= from || c < to
}

// lateStop is how late a stop still makes sense when nothing is to start
// again: some hours on, the user is there and uses the containers.
const lateStop = 4 * time.Hour

func (s *RuleSettings) dayOK(t time.Time) bool {
	weekend := t.Weekday() == time.Saturday || t.Weekday() == time.Sunday
	return s.Days == "daily" || (s.Days == "weekends") == weekend
}

// lastStop is the schedule's last stop that is not after now. ok is false when
// there is none in the last week.
func (s *RuleSettings) lastStop(now time.Time) (at time.Time, ok bool) {
	stop, _ := parseClock(s.StopAt)
	for day := 0; day >= -7; day-- {
		if at := stop.on(now, day); !at.After(now) && s.dayOK(at) {
			return at, true
		}
	}
	return time.Time{}, false
}

// offUntil is when what was stopped at stop is started again; without a start
// it is how long the stop can come late.
func (s *RuleSettings) offUntil(stop time.Time) time.Time {
	if start, ok := parseClock(s.StartAt); ok {
		return start.firstAt(stop)
	}
	return stop.Add(lateStop)
}

// localZone is this computer's time zone as it is now. Go reads the file
// once, so time.Local stays the zone in which ferrybox started when the user
// travels.
func localZone(file string) *time.Location {
	if _, fixed := os.LookupEnv("TZ"); !fixed {
		if data, err := os.ReadFile(file); err == nil {
			if z, err := time.LoadLocationFromTZData("Local", data); err == nil {
				return z
			}
		}
	}
	return time.Local
}
