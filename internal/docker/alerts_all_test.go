package docker

import (
	"errors"
	"testing"
	"time"
)

func TestAlertsForAll(t *testing.T) {
	g := newAlertRig(t)
	p := &Places{}
	p.once.Do(func() { p.local = &Parts{Alerts: g.Alerts} })
	ctx := t.Context()
	if l := p.AllAlerts(ctx, time.Time{}, 10); len(l) != 0 {
		t.Errorf("before the start: %+v", l)
	}
	p.started.Store(true)
	g.machine.MemoryUsed = 15 * gb
	g.run(5 * time.Minute)
	g.said("alert: Memory is running low")
	l := p.AllAlerts(ctx, time.Time{}, 10)
	if len(l) != 1 || len(l[0].Open) != 1 || l[0].Open[0].Kind != AlertLowMemory {
		t.Fatalf("%+v", l)
	}
	if a, err := p.SnoozeAlert(ctx, "", "1", "2h0m0s"); err != nil || a.Snoozed == nil {
		t.Errorf("%+v %v", a, err)
	}
	if a, err := p.WakeAlert(ctx, "", "1"); err != nil || a.Snoozed != nil {
		t.Errorf("%+v %v", a, err)
	}
	g.machine.MemoryUsed = gb
	g.run(5 * time.Minute)
	if l = p.AllAlerts(ctx, time.Time{}, 10); len(l[0].Open) != 0 || len(l[0].Ended) != 1 || l[0].EndedTotal != 1 {
		t.Errorf("%+v", l)
	}
	if l = p.AllAlerts(ctx, *l[0].Ended[0].Ended, 10); len(l[0].Ended) != 0 || l[0].EndedTotal != 1 {
		t.Errorf("%+v", l)
	}
	for _, at := range []string{"", "web"} {
		_, err := p.OneAlert(ctx, at, "99")
		if status, r, ok := AlertRefusal(err); !ok || status != 404 || r.Error == "" {
			t.Errorf("%q: %v", at, err)
		}
	}
	if _, _, ok := AlertRefusal(errors.New("x")); ok {
		t.Error("any error is a refusal")
	}

	// The same quiet hours for all, and whoever changes them says so.
	var heard []QuietHours
	g.OnQuiet = func(q QuietHours) { heard = append(heard, q) }
	if err := p.SetQuiet(ctx, "", QuietHours{On: true, From: "21:00", To: "07:00"}); err != nil {
		t.Fatal(err)
	}
	if q := p.QuietAt()[""]; q != (QuietHours{On: true, From: "21:00", To: "07:00", Urgent: true}) || len(heard) != 0 {
		t.Errorf("%+v %+v", q, heard)
	}
	g.ask("PUT", "/settings", `{"quiet":{"on":true,"from":"20:00"}}`, 200, nil)
	if len(heard) != 1 || heard[0].From != "20:00" {
		t.Errorf("%+v", heard)
	}
}
