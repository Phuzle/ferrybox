package aws

import (
	"net/url"
	"path/filepath"
	"strconv"
	"time"

	"github.com/Phuzle/ferrybox/internal/history"
)

// The timeline's lines about AWS: names and ferrybox's own words, never
// what aws wrote.

// tellHistory hands History the changes ferrybox made to the files since
// the last time. After a start that is all of them: one that History has
// already is kept once (Ref). The caller holds loadMu.
func (w *Watcher) tellHistory() {
	if w.History == nil {
		return
	}
	list, err := w.Paths.History()
	if err != nil {
		return // the config history's own page says so
	}
	for i := len(list) - 1; i >= 0; i-- { // oldest first
		e := list[i]
		if w.told != "" && !historyLess(w.told, e.ID) {
			continue
		}
		w.told = e.ID
		w.History.Record(history.Event{At: e.Time, Kind: history.Change, Object: "~/.aws/" + filepath.Base(e.File), Result: history.Info,
			Text: e.Summary, Link: "/aws/history", Ref: "aws-change:" + e.ID})
	}
}

// signInRef makes the two that see one sign-in (the Watcher that ran it and
// Sessions, which sees every new token) one line.
func signInRef(session string, expires time.Time) string {
	return "aws-sign-in:" + session + ":" + strconv.FormatInt(expires.Unix(), 10)
}

func signedInLine(session string, expires time.Time, link string) history.Event {
	return history.Event{Kind: history.SignIn, Object: session, Result: history.OK, Text: "Signed in to AWS", Link: link, Ref: signInRef(session, expires)}
}

// loginLine is how `aws sso login` ended.
func loginLine(session string, st TokenStatus, err error, late bool) history.Event {
	link := "/aws/sso/" + url.PathEscape(session)
	if err == nil {
		return signedInLine(session, st.ExpiresAt, link)
	}
	e := history.Event{Kind: history.SignIn, Object: session, Result: history.Failed, Text: "AWS sign-in failed", Link: link}
	if late {
		e.Detail = "It was not approved in time"
	}
	return e
}

// endedLine is a sign-in that ran out. A restart sees it again: one line.
func endedLine(session string, expired time.Time, link string) history.Event {
	return history.Event{At: expired, Kind: history.SignIn, Object: session, Result: history.Failed, Text: "AWS sign-in ended", Link: link,
		Ref: "aws-ended:" + session + ":" + strconv.FormatInt(expired.Unix(), 10)}
}
