package main

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/sync/pull"
)

var syncScheduleCommands = []command{
	{"ls", "show when jobs run, and which are late: ls [app/job]", syncScheduleList},
	{"set", "run a job every few hours, daily or weekly; or only watch it for late backups", syncScheduleSet},
	{"pause", "stop a job's scheduled runs and late alerts for now", syncSchedulePause},
	{"resume", "start them again", syncScheduleResume},
	{"rm", "remove a job's schedule; Run now still works", syncScheduleRemove},
}

// schedulePath is the API path of an app/job's schedule.
func schedulePath(ref string) (string, error) {
	app, job, ok := strings.Cut(ref, "/")
	if !ok || app == "" || job == "" {
		return "", fmt.Errorf("%q is not <app>/<job>", ref)
	}
	return "/v1/sync/schedules/" + url.PathEscape(app) + "/" + url.PathEscape(job), nil
}

func syncScheduleList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("sync schedule ls", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	pos, code, ok := syncArgs(fs, args, "[<app>/<job>] [-json]", 0, 1, stderr)
	if !ok {
		return code
	}
	var resp struct {
		Schedules []pull.Schedule `json:"schedules"`
	}
	if err := syncCall(http.MethodGet, "/v1/sync/schedules", nil, &resp); err != nil {
		return syncFail(fs, stderr, err)
	}
	list := resp.Schedules
	if len(pos) == 1 {
		list = []pull.Schedule{}
		for _, s := range resp.Schedules {
			if s.Tenant+"/"+s.Job == pos[0] {
				list = append(list, s)
			}
		}
		if len(list) == 0 {
			return syncFail(fs, stderr, fmt.Errorf("%s has no schedule", pos[0]))
		}
	}
	if *asJSON {
		return printJSON(stdout, stderr, list)
	}
	if len(list) == 0 {
		fmt.Fprintln(stdout, "No schedules yet. Add one: "+prog+" sync schedule set <app>/<job> -daily 03:00")
		return exitOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "APP/JOB\tRUNS\tNEXT\tLAST GOOD BACKUP\tLATE AFTER\tSTATE")
	for _, s := range list {
		next, good, late, state := "-", "none yet", "never", s.State
		if s.Next != "" {
			next = localTime(s.Next)
		}
		if s.RetryAt != "" {
			next = localTime(s.RetryAt) + " (try " + strconv.Itoa(s.Attempt) + ")"
		}
		if s.LastGood != "" {
			good = localTime(s.LastGood)
		}
		if s.AlertAfterSeconds > 0 {
			late = spanText(time.Duration(s.AlertAfterSeconds) * time.Second)
		}
		if s.Failing {
			state += ", failing"
		}
		if s.Late {
			state += ", LATE"
		}
		fmt.Fprintf(tw, "%s/%s\t%s\t%s\t%s\t%s\t%s\n", s.Tenant, s.Job, timingText(s.Timing), next, good, late, state)
	}
	tw.Flush()
	return exitOK
}

func timingText(t pull.Timing) string {
	switch t.Kind {
	case pull.EveryHours:
		if t.Hours == 1 {
			return "every hour"
		}
		return fmt.Sprintf("every %d hours", t.Hours)
	case pull.Daily:
		return "daily at " + t.At
	case pull.Weekly:
		return t.Weekday + " at " + t.At
	}
	return "not by ferrybox"
}

func spanText(d time.Duration) string {
	if d%(24*time.Hour) == 0 {
		return strconv.Itoa(int(d/(24*time.Hour))) + "d"
	}
	return strings.TrimSuffix(strings.TrimSuffix(d.String(), "0s"), "0m")
}

func syncScheduleSet(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("sync schedule set", stderr)
	every := fs.String("every", "", "run every so many `hours`, such as 6h")
	daily := fs.String("daily", "", "run every day at this `time`, such as 03:00")
	weekly := fs.String("weekly", "", "run on one `day@time` of the week, such as sun@03:00")
	alert := fs.String("alert-after", "", "call the job late, and say so, after this `long` without a good backup, such as 3d or 36h; off for never\n(default: 2d, or a day more than the time between runs)")
	pos, code, ok := syncArgs(fs, args, "<app>/<job> (-every 6h | -daily 03:00 | -weekly sun@03:00) [-alert-after 3d]\n       "+prog+" sync schedule set <app>/<job> -alert-after 3d   for a job its app sends itself", 1, 1, stderr)
	if !ok {
		return code
	}
	t, err := parseTiming(*every, *daily, *weekly, *alert)
	path := ""
	if err == nil {
		path, err = schedulePath(pos[0])
	}
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
		return exitUsage
	}
	var s pull.Schedule
	if err := syncCall(http.MethodPut, path, t, &s); err != nil {
		return syncFail(fs, stderr, err)
	}
	fmt.Fprintf(stdout, "%s: %s", pos[0], timingText(s.Timing))
	switch {
	case s.Paused:
		fmt.Fprintf(stdout, "; paused, resume it with %s sync schedule resume %s", prog, pos[0])
	case s.State == pull.ScheduleQueued:
		fmt.Fprint(stdout, "; the first run starts now")
	case s.Next != "":
		fmt.Fprint(stdout, "; next run "+localTime(s.Next))
	}
	if s.AlertAfterSeconds > 0 {
		fmt.Fprint(stdout, "; late after "+spanText(time.Duration(s.AlertAfterSeconds)*time.Second)+" without a good backup")
	}
	fmt.Fprintln(stdout, ".")
	return exitOK
}

func parseTiming(every, daily, weekly, alert string) (pull.Timing, error) {
	t := pull.Timing{Kind: pull.NoTimes}
	n := 0
	if every != "" {
		n++
		h, err := strconv.Atoi(strings.TrimSuffix(every, "h"))
		if err != nil {
			return t, fmt.Errorf("-every %q is not a number of hours, such as 6h", every)
		}
		t.Kind, t.Hours = pull.EveryHours, h
	}
	if daily != "" {
		n++
		t.Kind, t.At = pull.Daily, daily
	}
	if weekly != "" {
		n++
		day, at, ok := strings.Cut(weekly, "@")
		if !ok {
			return t, fmt.Errorf("-weekly %q is not a day and a time, such as sun@03:00", weekly)
		}
		t.Kind, t.Weekday, t.At = pull.Weekly, strings.ToLower(day), at
	}
	if n > 1 {
		return t, fmt.Errorf("give one of -every, -daily and -weekly")
	}
	switch alert {
	case "":
		if n == 0 {
			return t, fmt.Errorf("say when it runs: -every, -daily or -weekly")
		}
	case "off":
		t.AlertAfter = -1
	default:
		unit, num := time.Hour, strings.TrimSuffix(alert, "h")
		if d, ok := strings.CutSuffix(alert, "d"); ok {
			unit, num = 24*time.Hour, d
		} else if num == alert {
			num = "" // no unit
		}
		v, err := strconv.Atoi(num)
		if err != nil || v < 1 || v > 9999 {
			return t, fmt.Errorf("-alert-after %q is not a time, such as 3d or 36h", alert)
		}
		t.AlertAfter = int64(time.Duration(v) * unit / time.Second)
	}
	return t, nil
}

func syncSchedulePause(args []string, stdout, stderr io.Writer) int {
	return syncScheduleTurn("pause", "Paused", args, stdout, stderr)
}

func syncScheduleResume(args []string, stdout, stderr io.Writer) int {
	return syncScheduleTurn("resume", "Resumed", args, stdout, stderr)
}

func syncScheduleTurn(verb, done string, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("sync schedule "+verb, stderr)
	pos, code, ok := syncArgs(fs, args, "<app>/<job>", 1, 1, stderr)
	if !ok {
		return code
	}
	path, err := schedulePath(pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "%s: %v\n", fs.Name(), err)
		return exitUsage
	}
	if err := syncCall(http.MethodPost, path+"/"+verb, nil, nil); err != nil {
		return syncFail(fs, stderr, err)
	}
	fmt.Fprintf(stdout, "%s %s.\n", done, pos[0])
	return exitOK
}

func syncScheduleRemove(args []string, stdout, stderr io.Writer) int {
	return syncRemove("sync schedule rm", "<app>/<job>", args, stdout, stderr, schedulePath)
}
