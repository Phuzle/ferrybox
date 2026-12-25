package aws

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/cli"
)

// The history routes:
//
//	GET  /v1/aws/config/history                 the entries, newest first
//	GET  /v1/aws/config/history/{id}/revert     what reverting one does
//	POST /v1/aws/config/history/{id}/revert     revert it ({confirm,
//	                                            restore_forwards, acknowledge})
//
// A revert writes the file from before the change (its backup) through
// the same save as every edit: it has its own backup and entry, so it can
// be reverted too. Entries are for ~/.aws/config or ~/.aws/credentials
// (a keys.move or keys.restore); a revert writes the entry's own file.

// HistoryList is the answer to GET /v1/aws/config/history.
type HistoryList struct {
	File    string         `json:"file"`
	Entries []HistoryEntry `json:"entries"`
}

func (w *Watcher) handleHistory(rw http.ResponseWriter, r *http.Request) {
	list, err := w.Paths.History()
	if err != nil {
		apiErr(rw, http.StatusInternalServerError, err)
		return
	}
	api.WriteJSON(rw, http.StatusOK, HistoryList{File: w.Paths.ConfigPath(), Entries: list})
}

// RevertTunnel is a tunnel the entry switched off, and whether reverting
// switches it back on.
type RevertTunnel struct {
	HistoryTunnel
	// Restore: it was on, it still exists with the same profile, and the
	// profile exists after the revert.
	Restore bool `json:"restore"`
	// Why it is not restored, when it is not.
	Reason string `json:"reason,omitempty"`
}

// Conflict is a change made after the entry that reverting it also undoes:
// a later entry, or an edit made outside ferrybox (Entry nil).
type Conflict struct {
	Kind    string        `json:"kind"` // "entry" or "outside"
	Entry   *HistoryEntry `json:"entry,omitempty"`
	Message string        `json:"message"`
}

// RevertPreview is the answer to GET /v1/aws/config/history/{id}/revert.
type RevertPreview struct {
	Entry HistoryEntry `json:"entry"`
	// Unavailable says why it cannot be reverted (the backup is gone);
	// nothing else is set then.
	Unavailable string `json:"unavailable,omitempty"`
	// Changes are what the revert does to the file as it is now.
	Changes []SectionChange `json:"changes"`
	// Diff is the same as lines ("- " removed, "+ " added).
	Diff string `json:"diff"`
	// Tunnels are switched back on with restore_forwards (those with
	// Restore).
	Tunnels []RevertTunnel `json:"tunnels"`
	// CannotUndo are things the change did that a revert cannot undo.
	CannotUndo []string `json:"cannot_undo"`
	// Notes are other things to know before reverting (a keys.move's
	// copy in the secret store stays).
	Notes []string `json:"notes"`
	// Conflicts are later changes that are lost too; reverting then needs
	// acknowledge.
	Conflicts []Conflict `json:"conflicts"`
	Confirm   string     `json:"confirm"`
}

// revertInput is what a revert preview is made from.
type revertInput struct {
	c       *Config
	entry   HistoryEntry
	later   []HistoryEntry // entries after entry, oldest first
	target  []byte
	err     error // the target cannot be read
	tunnels []Tunnel
	// keysStored: for a keys.restore, whether the secret store still has
	// the profile's keys (nil when it could not be asked).
	keysStored *bool
	storeName  string
}

// file is the file in.c that the entry changed.
func (in revertInput) file() *File {
	if in.entry.File == in.c.Credentials.Path {
		return in.c.Credentials
	}
	return in.c.Config
}

func (w *Watcher) revertInput(ctx context.Context, id string) (revertInput, int, error) {
	e, err := w.Paths.HistoryEntry(id)
	if errors.Is(err, ErrNoHistory) {
		return revertInput{}, http.StatusNotFound, err
	}
	if err != nil {
		return revertInput{}, http.StatusBadRequest, err
	}
	if e.File != w.Paths.ConfigPath() && e.File != w.Paths.CredentialsPath() {
		return revertInput{}, http.StatusConflict, fmt.Errorf("this change was made to %s, not %s or %s", e.File, w.Paths.ConfigPath(), w.Paths.CredentialsPath())
	}
	c, err := Load(w.Paths)
	if err != nil {
		return revertInput{}, http.StatusInternalServerError, err
	}
	in := revertInput{c: c, entry: e}
	all, err := w.Paths.History()
	if err != nil {
		return revertInput{}, http.StatusInternalServerError, err
	}
	for i := len(all) - 1; i >= 0; i-- { // oldest first
		x := all[i]
		if x.File == e.File && (x.Time.After(e.Time) || x.Time.Equal(e.Time) && historyLess(e.ID, x.ID)) {
			in.later = append(in.later, x)
		}
	}
	in.target, in.err = w.Paths.historyContent(e)
	if e.Action == "keys.restore" && e.KeysProfile != "" {
		if st, err := w.secrets(); err == nil {
			in.storeName = storeName(st)
			if has, err := HasKeys(st, e.KeysProfile); err == nil {
				in.keysStored = &has
			}
		}
	}
	if w.Tunnels != nil && len(e.Tunnels) > 0 {
		if in.tunnels, err = w.Tunnels.AWSTunnels(ctx); err != nil {
			return revertInput{}, http.StatusServiceUnavailable, fmt.Errorf("tunnels: %w", err)
		}
	}
	return in, http.StatusOK, nil
}

// previewRevert works out what reverting in.entry does now.
func previewRevert(in revertInput) RevertPreview {
	e := in.entry
	out := RevertPreview{Entry: e, Changes: []SectionChange{}, Tunnels: []RevertTunnel{},
		CannotUndo: []string{}, Notes: []string{}, Conflicts: []Conflict{}}
	if in.err != nil {
		out.Unavailable = in.err.Error()
		return out
	}
	switch {
	case e.Action == "keys.restore" && in.keysStored == nil:
		out.Unavailable = "ferrybox cannot tell whether its secret store still has the keys of " + e.KeysProfile +
			", and without them reverting this would lose the keys"
		return out
	case e.Action == "keys.restore" && !*in.keysStored:
		out.Unavailable = "the keys of " + e.KeysProfile + " are no longer in " + in.storeName +
			", so reverting this would lose them; move them again with " + cli.Command("aws", "keys", "move", e.KeysProfile)
		return out
	}
	cur := in.file()
	target := Parse(cur.Path, cur.Kind, in.target)
	out.Changes = SemanticDiff(cur, target)
	out.Diff = Diff(cur, target)

	// Later changes are lost: each later entry, and any outside edit (a
	// break in the chain of hashes).
	want := e.After
	for i := range in.later {
		x := in.later[i]
		if x.Before != want {
			out.Conflicts = append(out.Conflicts, Conflict{Kind: "outside",
				Message: "The file was edited outside ferrybox before “" + x.Summary + "”; that edit is undone too."})
		}
		out.Conflicts = append(out.Conflicts, Conflict{Kind: "entry", Entry: &x,
			Message: "“" + x.Summary + "” (" + x.Time.Local().Format("Jan 2 15:04") + ") is undone too."})
		want = x.After
	}
	if hashOf(cur.Bytes()) != want {
		out.Conflicts = append(out.Conflicts, Conflict{Kind: "outside",
			Message: cur.Path + " was edited outside ferrybox since; those edits are undone too."})
	}

	profiles := map[string]bool{}
	tc := &Config{Config: target, Credentials: in.c.Credentials}
	if cur.Kind == CredentialsKind {
		tc = &Config{Config: in.c.Config, Credentials: target}
	}
	for _, p := range tc.Profiles() {
		profiles[p.Name] = true
	}
	for _, h := range e.Tunnels {
		rt := RevertTunnel{HistoryTunnel: h}
		i := slices.IndexFunc(in.tunnels, func(t Tunnel) bool { return t.ID == h.ID })
		switch {
		case !h.WasOn:
			rt.Reason = "it was already switched off"
		case i < 0:
			rt.Reason = "it was deleted since"
		case in.tunnels[i].Profile != h.Profile:
			rt.Reason = "it uses profile " + in.tunnels[i].Profile + " now"
		case in.tunnels[i].Enabled:
			rt.Reason = "it is switched on already"
		case !profiles[h.Profile]:
			rt.Reason = "profile " + h.Profile + " does not come back with this revert"
		default:
			rt.Restore = true
		}
		out.Tunnels = append(out.Tunnels, rt)
	}
	for _, s := range e.SignedOut {
		out.CannotUndo = append(out.CannotUndo, "You will need to sign in to "+s+" again: a sign-out cannot be reverted.")
	}
	if e.Action == "sso.delete" && len(e.RemovedProfiles) > 0 {
		out.CannotUndo = append(out.CannotUndo, "The databases cached for its profiles are listed again from AWS when you open them.")
	}
	switch e.Action {
	case "keys.move":
		out.Notes = append(out.Notes, "The keys of "+e.KeysProfile+" come back in plaintext from the backup. The copy in ferrybox's secret store stays; remove it with "+cli.Command("aws", "keys", "forget", e.KeysProfile)+".")
	case "keys.restore":
		out.Notes = append(out.Notes, "Profile "+e.KeysProfile+" reads its keys from "+in.storeName+" again; the plaintext keys go from "+cur.Path+".")
	}
	out.Confirm = revertToken(out, cur.Bytes(), in.target)
	return out
}

func revertToken(p RevertPreview, current, target []byte) string {
	v := struct {
		ID        string
		Current   string
		Target    string
		Tunnels   []RevertTunnel
		Conflicts int
	}{p.Entry.ID, hashOf(current), hashOf(target), p.Tunnels, len(p.Conflicts)}
	b, _ := json.Marshal(v)
	h := sha256.Sum256(append([]byte("aws-revert\x00"), b...))
	return hex.EncodeToString(h[:12])
}

func (w *Watcher) handleRevertPreview(rw http.ResponseWriter, r *http.Request) {
	in, code, err := w.revertInput(r.Context(), r.PathValue("id"))
	if err != nil {
		apiErr(rw, code, err)
		return
	}
	api.WriteJSON(rw, http.StatusOK, previewRevert(in))
}

// RevertRequest is the body of POST /v1/aws/config/history/{id}/revert.
type RevertRequest struct {
	Confirm string `json:"confirm"`
	// RestoreForwards switches back on the tunnels the change switched off
	// (those the preview marks Restore).
	RestoreForwards bool `json:"restore_forwards"`
	// Acknowledge: the later changes the preview lists as conflicts may be
	// lost. Needed when there are any.
	Acknowledge bool `json:"acknowledge"`
}

// RevertResult is the answer to a revert.
type RevertResult struct {
	Reverted bool   `json:"reverted"`
	Summary  string `json:"summary"`
	Backup   string `json:"backup,omitempty"`
	// History is the revert's own entry (it can be reverted too).
	History          string   `json:"history,omitempty"`
	RestoredForwards []int64  `json:"restored_forwards"`
	Warnings         []string `json:"warnings,omitempty"`
}

func (w *Watcher) handleRevert(rw http.ResponseWriter, r *http.Request) {
	var req RevertRequest
	if !decode(rw, r, &req) {
		return
	}
	w.editMu.Lock()
	defer w.editMu.Unlock()
	in, code, err := w.revertInput(r.Context(), r.PathValue("id"))
	if err != nil {
		apiErr(rw, code, err)
		return
	}
	p := previewRevert(in)
	switch {
	case p.Unavailable != "":
		api.WriteJSON(rw, http.StatusConflict, map[string]any{"error": p.Unavailable, "preview": p})
		return
	case req.Confirm == "" || req.Confirm != p.Confirm:
		api.WriteJSON(rw, http.StatusConflict, map[string]any{"error": ErrStale.Error(), "preview": p})
		return
	case len(p.Conflicts) > 0 && !req.Acknowledge:
		api.WriteJSON(rw, http.StatusConflict, map[string]any{"error": "later changes are lost too: acknowledge them to revert", "preview": p})
		return
	}
	e := in.entry
	res := RevertResult{Summary: "Reverted: " + e.Summary, RestoredForwards: []int64{}}
	if p.Diff != "" {
		cur := in.file()
		f := Parse(cur.Path, cur.Kind, in.target)
		saved, err := in.c.SaveChange(f, time.Now(), Change{Action: "revert", Summary: res.Summary, RevertOf: e.ID})
		if errors.Is(err, ErrChanged) {
			apiErr(rw, http.StatusConflict, err)
			return
		}
		if err != nil {
			apiErr(rw, http.StatusInternalServerError, err)
			return
		}
		w.historyWarn(saved)
		res.Backup = saved.Backup
		if saved.Entry != nil {
			res.History = saved.Entry.ID
		}
		w.reload()
	} else {
		res.Warnings = append(res.Warnings, "the file is already as it was before this change")
	}
	res.Reverted = true
	if req.RestoreForwards && w.Tunnels != nil {
		var ids []int64
		for _, t := range p.Tunnels {
			if t.Restore {
				ids = append(ids, t.ID)
			}
		}
		if len(ids) > 0 {
			if err := w.Tunnels.SwitchTunnels(r.Context(), ids, true, "its AWS profile came back with a revert"); err != nil {
				res.Warnings = append(res.Warnings, "switching tunnels back on: "+err.Error())
			} else {
				res.RestoredForwards = ids
			}
		}
	}
	api.WriteJSON(rw, http.StatusOK, res)
}
