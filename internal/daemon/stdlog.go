package daemon

import (
	"bytes"
	"log"
	"log/slog"
)

// stdlogWriter takes lines from the standard library's log package (which
// golang.org/x/crypto's agent server writes to) and logs them through the
// daemon's slog logger, so they land in logs/ferrybox.log.
type stdlogWriter struct {
	log *slog.Logger
}

func (w *stdlogWriter) Write(p []byte) (int, error) {
	for line := range bytes.Lines(p) {
		if msg := string(bytes.TrimRight(line, "\r\n")); msg != "" {
			w.log.Warn(msg, "from", "log")
		}
	}
	return len(p), nil
}

// captureStdlog points the log package at d.log until restoreStdlog.
func (d *Daemon) captureStdlog() {
	d.stdlog = &stdlogWriter{log: d.log}
	d.prevLogOut, d.prevLogFlags = log.Writer(), log.Flags()
	log.SetFlags(0) // slog adds the time
	log.SetOutput(d.stdlog)
}

func (d *Daemon) restoreStdlog() {
	if d.stdlog == nil {
		return
	}
	if log.Writer() == d.stdlog { // only undo our own redirect
		log.SetOutput(d.prevLogOut)
		log.SetFlags(d.prevLogFlags)
	}
	d.stdlog = nil
}
