package api

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
	"github.com/Phuzle/ferrybox/internal/sync/store"
)

// The timeline's lines about backups: names, sizes and results. Paths in a
// backup, where a restore went and error texts stay out of it.

func snapshotLink(tenant, job, tag string) string {
	return "/sync/snapshots/" + url.PathEscape(tag) + "?" + url.Values{"app": {tenant}, "job": {job}}.Encode()
}

// pushedLine is a backup a client pushed.
func pushedLine(tenant, job, tag string, receipt []byte) history.Event {
	e := history.Event{Kind: history.Backup, Object: tenant + "/" + job, Result: history.OK, Text: "Backed up", Link: snapshotLink(tenant, job, tag)}
	var r struct{ Receipt protocol.Receipt }
	if json.Unmarshal(receipt, &r) == nil {
		e.Detail = history.Size(r.Receipt.Bytes)
	}
	return e
}

// recordTask puts a restore or verify that ended in the timeline.
func (s *Service) recordTask(t Task) {
	if s.History == nil {
		return
	}
	e := history.Event{Kind: history.Restore, Object: t.Tenant + "/" + t.Job, Link: snapshotLink(t.Tenant, t.Job, t.Tag)}
	done, failed, stopped := "Restored", "Restore failed", "Restore cancelled"
	if t.Kind == TaskVerify {
		e.Kind = history.Backup
		done, failed, stopped = "Backup checked", "Backup check failed", "Backup check cancelled"
	}
	switch t.State {
	case TaskDone:
		e.Result, e.Text = history.OK, done
		if t.Result != nil {
			e.Detail = count1(int(t.Result.Files), "file")
		}
	case TaskCancelled:
		e.Result, e.Text = history.Info, stopped
	default:
		e.Result, e.Text = history.Failed, failed
		if t.ProblemCount > 0 && t.Kind == TaskVerify {
			e.Detail = count1(t.ProblemCount, "damaged part")
		} else if t.ProblemCount > 0 {
			e.Detail = count1(t.ProblemCount, "entry", "entries") + " not restored"
		}
	}
	s.History.Record(e)
}

// recordScrub puts a check of everything stored in the timeline. One that
// was cut short goes on later, and is no news.
func (s *Service) recordScrub(rep store.ScrubReport, err error) {
	if s.History == nil || (err != nil && rep.Bad == 0) || errors.Is(err, store.ErrScrubRunning) {
		return
	}
	e := history.Event{Kind: history.Backup, Object: "all apps", Result: history.OK, Text: "Backups checked", Link: "/sync/integrity",
		Detail: history.Size(rep.Bytes)}
	if rep.Bad > 0 {
		e.Result, e.Text, e.Detail = history.Failed, "Damaged backups found", count1(int(rep.Bad), "damaged part")
	}
	s.History.Record(e)
}

// recordChange puts what the user changed about an app or "app/job" in the
// timeline.
func (s *Service) recordChange(object, text, detail string) {
	if s.History == nil {
		return
	}
	link := "/sync/apps"
	if text != "App removed" {
		app, _, _ := strings.Cut(object, "/")
		link += "/" + url.PathEscape(app)
	}
	s.History.Record(history.Event{Kind: history.Change, Object: object, Result: history.Info, Text: text, Detail: detail, Link: link})
}

// keeps is a retention in words.
func keeps(days, last int) string {
	if days == 0 {
		return "the last " + count1(last, "backup")
	}
	return fmt.Sprintf("%s and at least the last %d", count1(days, "day"), last)
}

// count1 is n with its noun, whose plural may be given.
func count1(n int, one string, many ...string) string {
	switch {
	case n == 1:
		return "1 " + one
	case len(many) > 0:
		return fmt.Sprintf("%d %s", n, many[0])
	}
	return fmt.Sprintf("%d %ss", n, one)
}
