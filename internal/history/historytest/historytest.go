// Package historytest stands in for the history service in tests.
package historytest

import (
	"fmt"
	"sync"

	"github.com/Phuzle/ferrybox/internal/history"
)

// Log is a history.Recorder that keeps the lines in memory.
type Log struct {
	mu     sync.Mutex
	events []history.Event
}

var _ history.Recorder = (*Log)(nil)

// Record implements history.Recorder.
func (l *Log) Record(e history.Event) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.events = append(l.events, e)
}

// Take returns the lines since the last call as
// "kind result object: text (detail)".
func (l *Log) Take() []string {
	var out []string
	for _, e := range l.Events() {
		s := fmt.Sprintf("%s %s %s: %s", e.Kind, e.Result, e.Object, e.Text)
		if e.Detail != "" {
			s += " (" + e.Detail + ")"
		}
		out = append(out, s)
	}
	return out
}

// Events returns the lines since the last call.
func (l *Log) Events() []history.Event {
	l.mu.Lock()
	defer l.mu.Unlock()
	out := l.events
	l.events = nil
	return out
}
