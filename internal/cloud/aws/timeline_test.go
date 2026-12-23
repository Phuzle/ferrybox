package aws

import (
	"errors"
	"os"
	"slices"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/history/historytest"
)

// Each change ferrybox made to the files gets one line, also those the CLI
// made while the daemon was not running.
func TestConfigChangesGoToTheTimeline(t *testing.T) {
	p := Paths{Home: t.TempDir()}
	if err := os.MkdirAll(p.HistoryDir(), 0o700); err != nil {
		t.Fatal(err)
	}
	now := time.Now().UTC().Truncate(time.Second)
	change := func(summary string) {
		t.Helper()
		if err := p.recordHistory(&HistoryEntry{Time: now, File: "/home/x/.aws/config", FileKind: HistoryKind, Summary: summary}, now); err != nil {
			t.Fatal(err)
		}
	}
	change("Added profile dev")
	hist := &historytest.Log{}
	w := &Watcher{Paths: p, History: hist}
	take := func() []string {
		t.Helper()
		if _, err := w.reload(); err != nil {
			t.Fatal(err)
		}
		return hist.Take()
	}
	if got := take(); !slices.Equal(got, []string{"change info ~/.aws/config: Added profile dev"}) {
		t.Errorf("at the start: %q", got)
	}
	change("Removed profile dev") // in the same second
	change("Added profile ops")
	if got := take(); !slices.Equal(got, []string{"change info ~/.aws/config: Removed profile dev", "change info ~/.aws/config: Added profile ops"}) {
		t.Errorf("after two changes: %q", got)
	}
	if got := take(); len(got) != 0 {
		t.Errorf("nothing new: %q", got)
	}
}

func TestLoginLine(t *testing.T) {
	until := time.Date(2026, 12, 23, 20, 0, 0, 0, time.UTC)
	ok := loginLine("corp", TokenStatus{SignedIn: true, ExpiresAt: until}, nil, false)
	if seen := signedInLine("corp", until, ""); ok.Ref == "" || ok.Ref != seen.Ref || ok.Text != seen.Text {
		t.Errorf("a sign-in here and its token must be one line: %+v, %+v", ok, seen)
	}
	hist := &historytest.Log{}
	hist.Record(loginLine("corp", TokenStatus{}, errors.New("aws said: token abc"), false))
	hist.Record(loginLine("corp", TokenStatus{}, errors.New("killed"), true))
	if got := hist.Take(); !slices.Equal(got, []string{"sign-in failed corp: AWS sign-in failed", "sign-in failed corp: AWS sign-in failed (It was not approved in time)"}) {
		t.Errorf("%q", got)
	}
}
