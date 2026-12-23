package main

import (
	"testing"

	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/sync/drill"
)

func TestTestRestoresGoToTheTimeline(t *testing.T) {
	for _, tc := range []struct {
		state, result string
		want          history.Result
		text          string
	}{
		{drill.StateDone, drill.Passed, history.OK, "Test restore passed"},
		{drill.StateDone, drill.Partial, history.OK, "Test restore passed"},
		{drill.StateDone, drill.OddResult, history.Info, "Test restore needs a look"},
		{drill.StateDone, drill.NotTested, history.Info, "Backup not tested"},
		{drill.StateDone, drill.Failed, history.Failed, "Test restore failed"},
		{drill.StateError, "", history.Failed, "Test restore could not run"},
		{drill.StateCancelled, "", history.Info, "Test restore cancelled"},
		{drill.StateInterrupted, "", history.Info, "Test restore stopped with ferrybox"},
	} {
		e := testEvent(drill.Test{ID: 7, Tenant: "shop", Job: "db", State: tc.state, Result: tc.result,
			Summary: "secret_table is empty", Error: "open /private/x"})
		if e.Kind != history.Restore || e.Object != "shop/db" || e.Link != "/sync/tests/7" || e.Result != tc.want || e.Text != tc.text {
			t.Errorf("%s %s: %+v", tc.state, tc.result, e)
		}
		if e.Detail == "secret_table is empty" || e.Detail == "open /private/x" {
			t.Errorf("%s %s says what was found: %+v", tc.state, tc.result, e)
		}
	}
}
