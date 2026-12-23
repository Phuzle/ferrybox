package pull

import (
	"strconv"

	"github.com/Phuzle/ferrybox/internal/history"
)

// codeWords say why a run failed, for the timeline. The error itself may
// name a path or a command on the server, so it stays on the run's page.
var codeWords = map[string]string{
	CodeUnreachable: "The host could not be reached",
	CodeAuth:        "The host refused the login",
	CodeHostKey:     "The host's key is new or has changed",
	CodeNoRuntime:   "The Node it should use does not work",
	CodeNoContainer: "The container is missing",
	CodeSizeLimit:   "It was larger than its limit",
	CodeDiskFull:    "This machine's disk is too full",
	CodeConfig:      "A source or the setup is wrong",
	CodeClient:      "The backup client failed on the host",
	CodeInterrupted: "ferrybox stopped during it",
}

// record puts a run that ended in the timeline.
func (p *Puller) record(run Run) {
	if p.History == nil {
		return
	}
	e := history.Event{At: parseStamp(run.Ended), Kind: history.Backup, Object: run.Tenant + "/" + run.Job,
		Link: "/sync/runs/" + strconv.FormatInt(run.ID, 10)}
	switch run.State {
	case StateDone:
		e.Result, e.Text = history.OK, "Backed up"
		e.Detail = history.Size(run.Bytes) + ", " + history.Size(run.Stored) + " new"
	case StateCancelled:
		e.Result, e.Text = history.Info, "Backup cancelled"
	default:
		e.Result, e.Text, e.Detail = history.Failed, "Backup failed", codeWords[run.Code]
	}
	p.History.Record(e)
}
