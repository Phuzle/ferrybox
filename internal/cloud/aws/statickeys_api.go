package aws

import (
	"errors"
	"net/http"
	"strings"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// The static keys routes (T-44), on the socket and, behind the dashboard
// session, on HTTP:
//
//	GET  /v1/aws/profiles/{name}/keys/move      what moving the keys into the secret store does (KeysPreview)
//	POST /v1/aws/profiles/{name}/keys/move      do it ({confirm}): KeysResult, or 409 {error, preview}
//	GET  /v1/aws/profiles/{name}/keys/restore   what putting them back into the file does
//	POST /v1/aws/profiles/{name}/keys/restore   do it ({confirm})
//
// No answer carries a secret: access key ids are masked, secret values in
// diffs are hidden.

// KeysRequest is the body of a POST.
type KeysRequest struct {
	Confirm string `json:"confirm"`
}

// secrets opens the secret store static keys go into.
func (w *Watcher) secrets() (store.Store, error) {
	if w.Secrets != nil {
		return w.Secrets()
	}
	w.mu.Lock()
	dir := w.wsDir
	w.mu.Unlock()
	if dir == "" {
		return nil, errors.New("no secret store: the daemon has no workspace")
	}
	return keys.OpenStore(dir)
}

// keyMover is a KeyMover on the daemon's store and binary.
func (w *Watcher) keyMover() (*KeyMover, error) {
	st, err := w.secrets()
	if err != nil {
		return nil, err
	}
	self := w.Self
	if self == nil {
		self = StableSelf
	}
	m := &KeyMover{Paths: w.Paths, Store: st}
	bin, err := self()
	if err != nil {
		m.CommandErr = err
	} else {
		w.mu.Lock()
		dir := w.wsDir
		w.mu.Unlock()
		m.Command = NewCredentialCommand(bin, st, dir)
	}
	return m, nil
}

// keysAction is "move" or "restore", from the route.
func keysAction(r *http.Request) string {
	if strings.HasSuffix(r.URL.Path, "/restore") {
		return "restore"
	}
	return "move"
}

func keysErr(rw http.ResponseWriter, err error) {
	code := http.StatusInternalServerError
	switch {
	case errors.Is(err, ErrNoProfile):
		code = http.StatusNotFound
	case errors.Is(err, ErrChanged), errors.Is(err, store.ErrDenied), errors.Is(err, store.ErrExists):
		code = http.StatusConflict
	case errors.Is(err, store.ErrUnavailable), errors.Is(err, store.ErrNoKeychain), errors.Is(err, store.ErrNotYourHome):
		code = http.StatusServiceUnavailable
	}
	apiErr(rw, code, err)
}

func (w *Watcher) handleKeysPreview(rw http.ResponseWriter, r *http.Request) {
	m, err := w.keyMover()
	if err != nil {
		keysErr(rw, err)
		return
	}
	var p KeysPreview
	if keysAction(r) == "restore" {
		p, err = m.PreviewRestore(r.PathValue("name"))
	} else {
		p, err = m.PreviewMove(r.PathValue("name"))
	}
	if err != nil {
		keysErr(rw, err)
		return
	}
	api.WriteJSON(rw, http.StatusOK, p)
}

func (w *Watcher) handleKeys(rw http.ResponseWriter, r *http.Request) {
	var req KeysRequest
	if !decode(rw, r, &req) {
		return
	}
	w.editMu.Lock()
	defer w.editMu.Unlock()
	m, err := w.keyMover()
	if err != nil {
		keysErr(rw, err)
		return
	}
	var res KeysResult
	var p KeysPreview
	if keysAction(r) == "restore" {
		res, p, err = m.Restore(r.PathValue("name"), req.Confirm)
	} else {
		res, p, err = m.Move(r.PathValue("name"), req.Confirm)
	}
	switch {
	case errors.Is(err, ErrStale), errors.Is(err, ErrKeysBlocked):
		api.WriteJSON(rw, http.StatusConflict, map[string]any{"error": err.Error(), "preview": p})
		return
	case err != nil:
		keysErr(rw, err)
		return
	}
	if res.History != "" {
		w.mu.Lock()
		log := w.log
		w.mu.Unlock()
		if log != nil {
			// Never the keys: the profile and what was done.
			log.Info("aws keys", "action", res.Action, "profile", res.Profile, "file", res.File, "history", res.History)
		}
	}
	w.reload()
	api.WriteJSON(rw, http.StatusOK, res)
}
