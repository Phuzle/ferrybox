package keysapi

import (
	"errors"
	"slices"
	"testing"

	"github.com/Phuzle/ferrybox/internal/history/historytest"
	"github.com/Phuzle/ferrybox/internal/keys"
)

func TestJobLine(t *testing.T) {
	hist := &historytest.Log{}
	k := keys.Key{ID: "abc", Name: "deploy"}
	failed := errors.New("ssh: exec sh -c secret-command")
	hist.Record(jobLine("install", k, "web", keys.Present, nil))
	hist.Record(jobLine("install", k, "web", "", failed))
	hist.Record(jobLine("uninstall", k, "web", "", nil))
	hist.Record(jobLine("uninstall", k, "web", "", failed))
	hist.Record(jobLine("uninstall", k, "web", keys.Absent, nil))
	if got := hist.Take(); !slices.Equal(got, []string{"key ok deploy: Key installed on web (It was there already)", "key failed deploy: Key not installed on web",
		"key ok deploy: Key removed from web", "key failed deploy: Key not removed from web",
		"key ok deploy: Key removed from web (It was not there)"}) {
		t.Errorf("%q", got)
	}
}
