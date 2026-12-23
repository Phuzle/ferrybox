package pull

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/sync/store"
)

// draftRoutes are the browser's drafts, and their approval:
//
//	POST   /v1/sync/drafts                    Draft; 201 with the DraftState
//	GET    /v1/sync/drafts                    newest first
//	GET    /v1/sync/drafts/{id}
//	DELETE /v1/sync/drafts/{id}               take it back
//	GET    /v1/sync/approvals/{code}          Approval; socket only
//	POST   /v1/sync/approvals/{code}/approve  make it all; socket only
//	POST   /v1/sync/approvals/{code}/refuse   socket only
//
// Never put an approval on HTTP: it is what keeps someone in the dashboard
// from choosing which files are read.
func (p *Puller) draftRoutes(route func(string, bool, func(*pullStore, *http.Request) (int, any, error)) api.Route) []api.Route {
	const approval = "/v1/sync/approvals/{code}"
	return []api.Route{
		route("POST /v1/sync/drafts", false, func(st *pullStore, r *http.Request) (int, any, error) {
			d, err := decodeDraft(r.Body)
			if err != nil {
				return 0, nil, err
			}
			s, err := p.propose(r.Context(), st, d)
			return http.StatusCreated, s, err
		}),
		route("GET /v1/sync/drafts", false, func(*pullStore, *http.Request) (int, any, error) {
			return http.StatusOK, map[string]any{"drafts": p.listDrafts()}, nil
		}),
		route("GET /v1/sync/drafts/{id}", false, func(_ *pullStore, r *http.Request) (int, any, error) {
			for _, d := range p.listDrafts() {
				if d.ID == r.PathValue("id") {
					return http.StatusOK, d, nil
				}
			}
			return 0, nil, fmt.Errorf("draft: %w", ErrUnknown)
		}),
		route("DELETE /v1/sync/drafts/{id}", false, func(_ *pullStore, r *http.Request) (int, any, error) {
			return http.StatusOK, struct{}{}, p.dropDraft(r.PathValue("id"))
		}),
		route("GET "+approval, true, func(st *pullStore, r *http.Request) (int, any, error) {
			a, err := p.approval(r.Context(), st, r.PathValue("code"))
			return http.StatusOK, a, err
		}),
		route("POST "+approval+"/approve", true, func(_ *pullStore, r *http.Request) (int, any, error) {
			return http.StatusOK, struct{}{}, p.answer(r.Context(), r.PathValue("code"), true)
		}),
		route("POST "+approval+"/refuse", true, func(_ *pullStore, r *http.Request) (int, any, error) {
			return http.StatusOK, struct{}{}, p.answer(r.Context(), r.PathValue("code"), false)
		}),
	}
}

func decodeDraft(body io.Reader) (Draft, error) {
	d := Draft{KeepDays: store.DefaultKeepDays, KeepLast: store.DefaultKeepLast}
	b, err := io.ReadAll(io.LimitReader(body, maxDraftBytes+1))
	if err != nil {
		return d, invalid("the body could not be read")
	}
	if len(b) > maxDraftBytes {
		return d, invalid("a request has at most %d KiB", maxDraftBytes>>10)
	}
	dec := json.NewDecoder(bytes.NewReader(b))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&d); err != nil || dec.More() {
		return d, invalid("the body is not the JSON this route takes")
	}
	return d, nil
}
