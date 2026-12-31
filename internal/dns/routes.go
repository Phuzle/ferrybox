package dns

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	secrets "github.com/Phuzle/ferrybox/internal/keys/store"
)

// Routes implements daemon.Service. No answer has a token.
func (s *Service) Routes() []api.Route {
	return []api.Route{
		{Pattern: "GET /v1/dns/providers", Handler: http.HandlerFunc(s.listProviders)},
		{Pattern: "POST /v1/dns/providers", Handler: http.HandlerFunc(s.postProvider)},
		{Pattern: "DELETE /v1/dns/providers/{id}", Handler: http.HandlerFunc(s.deleteProvider)},
		{Pattern: "GET /v1/dns/zones", Handler: http.HandlerFunc(s.listZones)},
		{Pattern: "GET /v1/dns/zones/{zone}/records", Handler: http.HandlerFunc(s.listRecords)},
		{Pattern: "POST /v1/dns/zones/{zone}/changes", Handler: http.HandlerFunc(s.postChange)},
		{Pattern: "GET /v1/dns/changes", Handler: http.HandlerFunc(s.listChanges)},
		{Pattern: "POST /v1/dns/changes/{id}/undo", Handler: http.HandlerFunc(s.postUndo)},
		{Pattern: "POST /v1/dns/changes/{id}/check", Handler: http.HandlerFunc(s.postCheck)},
		{Pattern: "GET /v1/dns/domains/{domain}", Handler: http.HandlerFunc(s.getHelp)},
	}
}

type errorAnswer struct {
	Error   string     `json:"error"`
	Code    string     `json:"code"`
	Confirm string     `json:"confirm,omitempty"`
	Expires *time.Time `json:"expires,omitempty"`
}

// PlanAnswer is the question before a change (409): old, new, and the token
// of the yes. Step 2 is the second yes of MX, TXT and NS.
type PlanAnswer struct {
	errorAnswer
	Zone     ZoneAnswer   `json:"zone"`
	Was      *apps.Record `json:"was,omitempty"`
	Want     *apps.Record `json:"want,omitempty"`
	Warnings []string     `json:"warnings"`
	Steps    int          `json:"steps"`
	Step     int          `json:"step"`
}

// ZoneAnswer is a zone with its provider.
type ZoneAnswer struct {
	ID           string `json:"id"`
	Name         string `json:"name"`
	Provider     int64  `json:"provider"`
	ProviderName string `json:"provider_name"`
	Kind         string `json:"kind"`
	Note         string `json:"note,omitempty"`
}

func zoneAnswer(p Provider, z apps.Zone) ZoneAnswer {
	return ZoneAnswer{ID: zoneKey(p.ID, z.ID), Name: z.Name, Provider: p.ID, ProviderName: p.Name, Kind: p.Kind, Note: z.Note}
}

// wordOf is the status and the machine word of an error; other is the word
// of what the provider said, which has none of ours.
func wordOf(err error, other string) (int, string) {
	switch {
	case errors.Is(err, apps.ErrNotFound):
		return http.StatusNotFound, "not_found"
	case errors.Is(err, ErrProtected):
		return http.StatusUnprocessableEntity, "protected"
	case errors.Is(err, apps.ErrExists):
		return http.StatusConflict, "exists"
	case errors.Is(err, apps.ErrChanged):
		return http.StatusConflict, "changed"
	case errors.Is(err, ErrReadOnly):
		return http.StatusConflict, "read_only"
	case errors.Is(err, ErrUnsettled):
		return http.StatusConflict, "unsettled"
	case errors.Is(err, ErrTaken):
		return http.StatusConflict, "taken"
	case errors.Is(err, ErrSame):
		return http.StatusConflict, "same"
	case errors.Is(err, ErrBad), errors.Is(err, aws.ErrNoProfile):
		return http.StatusBadRequest, "bad_request"
	case errors.Is(err, aws.ErrSignedOut):
		return http.StatusBadGateway, "signed_out"
	case errors.Is(err, ErrToken):
		return http.StatusBadGateway, "token"
	}
	return http.StatusBadGateway, other
}

func fail(w http.ResponseWriter, err error, other string) {
	code, word := wordOf(err, other)
	apps.WriteJSON(w, code, errorAnswer{Error: apps.Sentence(clip(err.Error(), 600)), Code: word})
}

// readBody takes only the fields the route has: a field that would point
// ferrybox at another address is an error, not ignored. The error never has
// what was sent.
func readBody(r *http.Request, v any) error {
	d := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 64<<10))
	d.DisallowUnknownFields()
	if err := d.Decode(v); err != nil {
		return fmt.Errorf("%w: the body is not the JSON this route takes", ErrBad)
	}
	if _, err := d.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: the body has more than one value", ErrBad)
	}
	return nil
}

func idOf(r *http.Request) (int64, error) {
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		return 0, fmt.Errorf("%w: there is no such number", apps.ErrNotFound)
	}
	return id, nil
}

func (s *Service) listProviders(w http.ResponseWriter, r *http.Request) {
	list, err := s.providers(r.Context())
	if err != nil {
		fail(w, err, "failed")
		return
	}
	apps.WriteJSON(w, http.StatusOK, map[string]any{"providers": list})
}

func (s *Service) postProvider(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Kind    string `json:"kind"`
		Name    string `json:"name"`
		Token   string `json:"token"`
		Profile string `json:"profile"`
	}
	// The lock first: what a locked page sends is not even read.
	if api.ViaHTTP(r.Context()) && (s.Unlocked == nil || !s.Unlocked(r)) {
		apps.WriteJSON(w, http.StatusLocked, errorAnswer{Error: "Type the dashboard password first.", Code: "locked"})
		return
	}
	if err := readBody(r, &req); err != nil {
		fail(w, err, "failed")
		return
	}
	tok := []byte(req.Token)
	defer secrets.Wipe(tok)
	if req.Kind == KindCloudflare && req.Profile != "" {
		fail(w, fmt.Errorf("%w: Cloudflare takes a token, not a profile", ErrBad), "failed")
		return
	}
	p, zones, err := s.addProvider(r.Context(), req.Kind, req.Name, req.Profile, tok)
	if err != nil {
		fail(w, err, "provider")
		return
	}
	out := []ZoneAnswer{}
	for _, z := range zones {
		out = append(out, zoneAnswer(p, z))
	}
	apps.WriteJSON(w, http.StatusCreated, map[string]any{"provider": p, "zones": out})
}

func (s *Service) deleteProvider(w http.ResponseWriter, r *http.Request) {
	id, err := idOf(r)
	if err != nil {
		fail(w, err, "failed")
		return
	}
	p, err := s.providerByID(r.Context(), id)
	if err != nil {
		fail(w, err, "failed")
		return
	}
	target := fmt.Sprintf("dns-provider-remove %d %q", p.ID, p.Name)
	if ok, _ := s.first.Take(s.now(), r.URL.Query().Get("confirm"), target); !ok {
		t, exp := s.first.Issue(s.now(), target)
		msg := "Remove " + p.Name + "? Its records stay as they are. ferrybox forgets which ones it made, and earlier changes can't be undone here any more."
		if p.Kind == KindCloudflare {
			msg += " The token goes from this computer; delete it at Cloudflare too."
		}
		apps.WriteJSON(w, http.StatusConflict, errorAnswer{Error: msg, Code: "confirm_needed", Confirm: t, Expires: &exp})
		return
	}
	if err := s.removeProvider(r.Context(), p); err != nil {
		fail(w, err, "failed")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (s *Service) listZones(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	list, err := s.providers(ctx)
	if err != nil {
		fail(w, err, "failed")
		return
	}
	type problem struct {
		Provider int64  `json:"provider"`
		Name     string `json:"name"`
		Code     string `json:"code"`
		Error    string `json:"error"`
	}
	zones, problems := []ZoneAnswer{}, []problem{}
	for _, p := range list {
		dns, err := s.open(ctx, p)
		var zs []apps.Zone
		if err == nil {
			zs, err = s.zonesOf(ctx, p, dns)
		}
		if err != nil {
			_, word := wordOf(err, "provider")
			problems = append(problems, problem{p.ID, p.Name, word, apps.Sentence(clip(err.Error(), 600))})
			continue
		}
		for _, z := range zs {
			zones = append(zones, zoneAnswer(p, z))
		}
	}
	apps.WriteJSON(w, http.StatusOK, map[string]any{"zones": zones, "errors": problems})
}

func (s *Service) listRecords(w http.ResponseWriter, r *http.Request) {
	p, dns, z, err := s.zone(r.Context(), r.PathValue("zone"))
	if err != nil {
		fail(w, err, "provider")
		return
	}
	list, err := s.records(r.Context(), p, dns, z)
	if err != nil {
		fail(w, err, "provider")
		return
	}
	apps.WriteJSON(w, http.StatusOK, map[string]any{"zone": zoneAnswer(p, z), "records": list})
}

// changeBody is what a page sends: which record it saw, and what it wants.
type changeBody struct {
	Was *struct {
		Name string `json:"name"`
		Type string `json:"type"`
		Sum  string `json:"sum"`
	} `json:"was"`
	Want *struct {
		Name    string   `json:"name"`
		Type    string   `json:"type"`
		Values  []string `json:"values"`
		TTL     int      `json:"ttl"`
		Proxied bool     `json:"proxied"`
	} `json:"want"`
}

func (s *Service) postChange(w http.ResponseWriter, r *http.Request) {
	var b changeBody
	if err := readBody(r, &b); err != nil {
		fail(w, err, "failed")
		return
	}
	var was, want *apps.Record
	if b.Was != nil {
		was = &apps.Record{Name: b.Was.Name, Type: b.Was.Type, Sum: b.Was.Sum}
	}
	if b.Want != nil {
		want = &apps.Record{Name: b.Want.Name, Type: b.Want.Type, Values: b.Want.Values, TTL: b.Want.TTL, Proxied: b.Want.Proxied}
	}
	p, err := s.plan(r.Context(), r.PathValue("zone"), was, want, 0)
	s.answerPlan(w, r, p, err)
}

func (s *Service) postUndo(w http.ResponseWriter, r *http.Request) {
	id, err := idOf(r)
	if err != nil {
		fail(w, err, "failed")
		return
	}
	p, err := s.undo(r.Context(), id)
	s.answerPlan(w, r, p, err)
}

// answerPlan asks, or with the right yes does it. A token is good for this
// plan only, and for the step it was made for: the second yes has tokens of
// its own, so the first one's never passes for it.
func (s *Service) answerPlan(w http.ResponseWriter, r *http.Request, p plan, err error) {
	if err != nil {
		fail(w, err, "provider")
		return
	}
	steps := 1
	if p.careful() {
		steps = 2
	}
	token := r.URL.Query().Get("confirm")
	ask := func(step int) {
		tokens, code, msg := &s.first, "confirm_needed", p.question()
		if step == 2 {
			tokens, code = &s.second, "confirm_again"
			msg = "Are you sure? " + p.question()
		}
		t, exp := tokens.Issue(s.now(), p.target())
		apps.WriteJSON(w, http.StatusConflict, PlanAnswer{errorAnswer: errorAnswer{Error: msg, Code: code, Confirm: t, Expires: &exp},
			Zone: zoneAnswer(p.p, p.zone), Was: p.was, Want: p.want, Warnings: p.warnings, Steps: steps, Step: step})
	}
	yes, _ := s.second.Take(s.now(), token, p.target())
	if !yes {
		first, _ := s.first.Take(s.now(), token, p.target())
		switch {
		case !first:
			ask(1)
			return
		case steps == 2:
			ask(2)
			return
		}
	}
	c, err := s.run(r.Context(), p)
	if err != nil {
		fail(w, err, "not_done")
		return
	}
	apps.WriteJSON(w, http.StatusOK, c)
}

func (p plan) question() string {
	switch {
	case p.undoOf != 0:
		return "Put " + p.name() + " back as it was?"
	case p.was == nil:
		return "Make this " + p.want.Type + " record for " + p.name() + "?"
	case p.want == nil:
		return "Delete the " + p.was.Type + " record of " + p.name() + "?"
	}
	return "Change the " + p.was.Type + " record of " + p.name() + "?"
}

func (s *Service) listChanges(w http.ResponseWriter, r *http.Request) {
	where, args := "", []any{}
	if key := r.URL.Query().Get("zone"); key != "" {
		m := zoneKeyRE.FindStringSubmatch(key)
		if m == nil {
			fail(w, fmt.Errorf("%w: zone", apps.ErrNotFound), "failed")
			return
		}
		where, args = "WHERE c.provider_id = ? AND c.zone_id = ? ", []any{m[1], m[2]}
	}
	list, err := s.changes(r.Context(), where+"ORDER BY c.id DESC LIMIT 100", args...)
	if err != nil {
		fail(w, err, "failed")
		return
	}
	apps.WriteJSON(w, http.StatusOK, map[string]any{"changes": list})
}

func (s *Service) postCheck(w http.ResponseWriter, r *http.Request) {
	id, err := idOf(r)
	var c Change
	if err == nil {
		c, err = s.checkAgain(context.WithoutCancel(r.Context()), id)
	}
	if err != nil {
		fail(w, err, "provider")
		return
	}
	apps.WriteJSON(w, http.StatusOK, c)
}

func (s *Service) getHelp(w http.ResponseWriter, r *http.Request) {
	h, err := s.help(r.Context(), r.PathValue("domain"))
	if err != nil {
		fail(w, err, "provider")
		return
	}
	apps.WriteJSON(w, http.StatusOK, h)
}
