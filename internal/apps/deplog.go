package apps

import (
	"context"
	"strings"
)

// logPart reads d's log from off and hides its secrets (T-122 must 8). A
// part begins and ends at a line, so that no secret is cut in two by its
// edges: an offset inside a line goes on from the next one, and the part's
// last line waits for its end unless the deployment has ended. A line longer
// than a whole part is not shown. If the secrets can't be read, nothing is.
func (s *Daemon) logPart(ctx context.Context, d Deployment, off int64) (LogPartAnswer, error) {
	e, err := s.store.Environment(ctx, d.App, d.Environment)
	if err != nil {
		return LogPartAnswer{}, err
	}
	h, err := HiderFor(ctx, s.store, e, d.To, d.From)
	if err != nil {
		return LogPartAnswer{}, err
	}
	start := max(off-1, 0) // one byte before, to see whether off begins a line
	rctx, cancel := context.WithTimeout(ctx, readTimeout)
	defer cancel()
	rd, err := Read(rctx, s.engine.Runner, d.Host, d.App, d.Environment, d.ID, d.Run, start)
	if err != nil {
		return LogPartAnswer{}, err
	}
	text, full := rd.Log, len(rd.Log) >= LogPart
	end := start + int64(len(text))
	done := IsEnd(d.State) && end >= rd.LogSize
	from := 0 // bytes of text before the part
	if off > 0 && text != "" {
		if text[0] == '\n' {
			from = 1
		} else if i := strings.IndexByte(text, '\n'); i >= 0 {
			from = i + 1
		} else if full || done {
			from = len(text) // inside a line longer than a part, or the last one
		} else {
			return LogPartAnswer{Offset: off}, nil
		}
	}
	text = text[from:]
	shown, to := text, len(text)
	if !done {
		if i := strings.LastIndexByte(text, '\n'); i >= 0 {
			shown, to = text[:i+1], i+1
		} else if full && from <= 1 { // the part began at a line start (T-122 second c1)
			shown = Hidden + " (a line too long to show)\n"
		} else {
			shown, to = "", 0
		}
	}
	next := start + int64(from) + int64(to)
	return LogPartAnswer{Text: h.Hide(strings.ToValidUTF8(shown, "\uFFFD")), Offset: next, Done: done && next >= rd.LogSize}, nil
}
