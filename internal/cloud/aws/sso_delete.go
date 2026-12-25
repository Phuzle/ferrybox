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
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/cli"
)

// Deleting an SSO session: GET /v1/aws/sso/{name}/delete previews it (what
// blocks it, what else it does, a confirm token), DELETE /v1/aws/sso/{name}
// with that token does it. Nothing is revoked at AWS.

// Tunnel is an SSM forward as the AWS side sees it: which profile it runs
// as, and whether it is switched on.
type Tunnel struct {
	ID      int64  `json:"id"`
	Title   string `json:"title"`
	Profile string `json:"profile"`
	State   string `json:"state"`
	Enabled bool   `json:"enabled"`
}

// Tunnels is what a delete or a revert needs of the SSM forwards
// (sshm.Forwards; serve.go wires it).
type Tunnels interface {
	// AWSTunnels lists the SSM forwards.
	AWSTunnels(ctx context.Context) ([]Tunnel, error)
	// SwitchTunnels switches forwards on or off; why goes in their history.
	SwitchTunnels(ctx context.Context, ids []int64, on bool, why string) error
}

// Notice is one thing a preview says: a reason the delete cannot go ahead
// (Blocked) or something else it does (Effects). Action names what unblocks
// it from the dashboard ("cancel_sign_in").
type Notice struct {
	Code    string   `json:"code"`
	Message string   `json:"message"`
	Items   []string `json:"items,omitempty"`
	Action  string   `json:"action,omitempty"`
}

// DeletePreview is the answer to GET /v1/aws/sso/{name}/delete.
type DeletePreview struct {
	Session  string   `json:"session"`
	Owner    Owner    `json:"owner"`
	Blocked  []Notice `json:"blocked"`
	Effects  []Notice `json:"effects"`
	Profiles []string `json:"profiles"`
	Forwards []Tunnel `json:"forwards"`
	SignedIn bool     `json:"signed_in"`
	// ConfirmName: running tunnels or a sign-in go with it, so the
	// dashboard asks for the session's name to be typed.
	ConfirmName bool `json:"confirm_name"`
	// Confirm is the token DELETE needs: it changes when anything shown
	// here does (or the config file).
	Confirm string `json:"confirm"`
}

// Blocker and effect codes.
const (
	BlockSignInRunning  = "sign_in_running"
	BlockConfigWarnings = "config_warnings"
	BlockDefaultProfile = "default_profile"
	BlockDependents     = "dependent_profiles"
	BlockCredentials    = "credentials_file"

	EffectSignOut        = "sign_out"
	EffectRemoveProfiles = "remove_profiles"
	EffectStopTunnels    = "stop_tunnels"
	EffectUnlinkTunnels  = "unlink_tunnels"
	EffectDropCache      = "drop_cache"
	EffectNotFerrybox    = "not_ferrybox"
	EffectBackup         = "backup"
)

// deleteInput is what a preview is made from.
type deleteInput struct {
	c            *Config
	name         string
	tunnels      []Tunnel
	loginRunning bool
	signedIn     bool
	settings     Settings
}

// previewDelete works out what deleting SSO session in.name does.
func previewDelete(in deleteInput) DeletePreview {
	c, name := in.c, in.name
	s, _ := c.SSOSession(name)
	out := DeletePreview{Session: name, Owner: s.Owner, Blocked: []Notice{}, Effects: []Notice{},
		Profiles: []string{}, Forwards: []Tunnel{}, SignedIn: in.signedIn}
	var creds []string
	for _, p := range c.Profiles() {
		if p.SSOSession != name {
			continue
		}
		out.Profiles = append(out.Profiles, p.Name)
		if p.Credentials != nil {
			creds = append(creds, p.Name)
		}
	}
	for _, t := range in.tunnels {
		if slices.Contains(out.Profiles, t.Profile) {
			out.Forwards = append(out.Forwards, t)
		}
	}

	// What stops it.
	if in.loginRunning {
		out.Blocked = append(out.Blocked, Notice{Code: BlockSignInRunning, Action: "cancel_sign_in",
			Message: "A sign-in to " + name + " is running. Cancel it (or let it finish) first."})
	}
	if w := c.Config.Warnings; len(w) > 0 {
		out.Blocked = append(out.Blocked, Notice{Code: BlockConfigWarnings, Items: w,
			Message: c.Config.Path + " has lines the AWS CLI would refuse. Fix them first, so ferrybox does not write over a file it cannot read safely."})
	}
	var defaults []string
	if slices.Contains(out.Profiles, "default") {
		defaults = append(defaults, "[default] in "+c.Config.Path+" uses this session: point it at another session or remove it there first")
	}
	if d := in.settings.DefaultProfile; d != "" && d != "default" && slices.Contains(out.Profiles, d) {
		defaults = append(defaults, d+" is ferrybox's default profile: pick another default on the AWS Sessions page (or "+cli.Command("aws", "default", "-clear")+") first")
	}
	if len(defaults) > 0 {
		out.Blocked = append(out.Blocked, Notice{Code: BlockDefaultProfile, Items: defaults,
			Message: "A default profile uses this session."})
	}
	var deps []string
	for _, p := range c.Profiles() {
		if slices.Contains(out.Profiles, p.Name) {
			continue
		}
		for _, sec := range []*Section{p.Config, p.Credentials} {
			if sec == nil {
				continue
			}
			if src, ok := sec.Get("source_profile"); ok && slices.Contains(out.Profiles, src) {
				deps = append(deps, p.Name+" (source_profile = "+src+")")
				break
			}
		}
	}
	if len(deps) > 0 {
		out.Blocked = append(out.Blocked, Notice{Code: BlockDependents, Items: deps,
			Message: "Other profiles get their credentials from this session's profiles. Point them elsewhere or remove them first."})
	}
	if len(creds) > 0 {
		out.Blocked = append(out.Blocked, Notice{Code: BlockCredentials, Items: creds,
			Message: "These profiles also have a section in " + c.Credentials.Path + ", which ferrybox does not edit. Remove those sections first."})
	}

	// What else it does.
	if in.signedIn {
		out.Effects = append(out.Effects, Notice{Code: EffectSignOut,
			Message: "You are signed in: you will be signed out on this machine (the cached token and role credentials are removed; nothing is revoked at AWS)."})
	}
	if len(out.Profiles) > 0 {
		out.Effects = append(out.Effects, Notice{Code: EffectRemoveProfiles, Items: out.Profiles,
			Message: fmt.Sprintf("%s removed from %s: a profile whose SSO session is gone breaks aws.", countOf(len(out.Profiles), "profile is", "profiles are"), c.Config.Path)})
	}
	var on, off []string
	for _, t := range out.Forwards {
		item := fmt.Sprintf("%s (profile %s, %s)", t.Title, t.Profile, t.State)
		if t.Enabled {
			on = append(on, item)
		} else {
			off = append(off, item)
		}
	}
	if len(on) > 0 {
		out.Effects = append(out.Effects, Notice{Code: EffectStopTunnels, Items: on,
			Message: countOf(len(on), "tunnel is", "tunnels are") + " switched off. They are kept: pick another profile for them to use them again."})
	}
	if len(off) > 0 {
		out.Effects = append(out.Effects, Notice{Code: EffectUnlinkTunnels, Items: off,
			Message: countOf(len(off), "switched-off tunnel needs", "switched-off tunnels need") + " another profile before it can run again."})
	}
	if len(out.Profiles) > 0 {
		out.Effects = append(out.Effects, Notice{Code: EffectDropCache,
			Message: "The databases and instances listed for these profiles are dropped from ferrybox's cache."})
	}
	if out.Owner == OwnerYours {
		out.Effects = append(out.Effects, Notice{Code: EffectNotFerrybox,
			Message: "ferrybox did not create this SSO session: you (or another tool) wrote it in " + c.Config.Path + "."})
	}
	out.Effects = append(out.Effects, Notice{Code: EffectBackup,
		Message: "A backup of " + c.Config.Path + " is saved first, and the change can be reverted from the history."})

	out.ConfirmName = in.signedIn || len(on) > 0
	out.Confirm = deleteToken(out, c.Config.Bytes())
	return out
}

func countOf(n int, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// deleteToken stands for the preview as shown and the file it was made
// from. A tunnel's state is left out (it flips while retrying); whether it
// is on is not.
func deleteToken(p DeletePreview, config []byte) string {
	type tun struct {
		ID      int64
		Profile string
		Enabled bool
	}
	v := struct {
		Session  string
		Owner    Owner
		Blocked  []Notice
		Profiles []string
		Tunnels  []tun
		SignedIn bool
		Config   string
	}{p.Session, p.Owner, p.Blocked, p.Profiles, nil, p.SignedIn, hashOf(config)}
	for _, t := range p.Forwards {
		v.Tunnels = append(v.Tunnels, tun{t.ID, t.Profile, t.Enabled})
	}
	b, _ := json.Marshal(v)
	h := sha256.Sum256(append([]byte("sso-delete\x00"), b...))
	return hex.EncodeToString(h[:12])
}

// deleteInput gathers what a preview of deleting name needs; the config is
// read fresh.
func (w *Watcher) deleteInput(ctx context.Context, name string) (deleteInput, int, error) {
	c, err := Load(w.Paths)
	if err != nil {
		return deleteInput{}, http.StatusInternalServerError, err
	}
	if _, ok := c.SSOSession(name); !ok {
		return deleteInput{}, http.StatusNotFound, fmt.Errorf("no sso-session %q", name)
	}
	in := deleteInput{c: c, name: name}
	if w.Tunnels != nil {
		if in.tunnels, err = w.Tunnels.AWSTunnels(ctx); err != nil {
			return deleteInput{}, http.StatusServiceUnavailable, fmt.Errorf("tunnels: %w", err)
		}
	}
	w.mu.Lock()
	l := w.logins[name]
	in.loginRunning = l != nil && l.Running
	w.mu.Unlock()
	st, _ := w.Paths.Token(name, time.Now())
	in.signedIn = st.SignedIn
	in.settings, _ = w.Paths.LoadSettings()
	return in, http.StatusOK, nil
}

func (w *Watcher) handleDeletePreview(rw http.ResponseWriter, r *http.Request) {
	in, code, err := w.deleteInput(r.Context(), r.PathValue("name"))
	if err != nil {
		apiErr(rw, code, err)
		return
	}
	api.WriteJSON(rw, http.StatusOK, previewDelete(in))
}

// DeleteRequest is the body of DELETE /v1/aws/sso/{name}.
type DeleteRequest struct {
	Confirm string `json:"confirm"`
}

// DeleteResult is the answer to DELETE /v1/aws/sso/{name}.
type DeleteResult struct {
	Deleted         bool     `json:"deleted"`
	Session         string   `json:"session"`
	Backup          string   `json:"backup,omitempty"`
	History         string   `json:"history,omitempty"`
	StoppedForwards []int64  `json:"stopped_forwards"`
	RemovedProfiles []string `json:"removed_profiles"`
	SignedOut       bool     `json:"signed_out"`
	// Warnings are steps after the write that failed (the session is
	// deleted all the same).
	Warnings []string `json:"warnings,omitempty"`
}

// ErrStale is the error of a request whose confirm token no longer matches
// what it would do: the answer carries a fresh preview.
var ErrStale = errors.New("something changed since the preview; look again")

// handleDelete deletes an SSO session: 409 with a fresh preview when the
// token is stale or something blocks it. In order: the profiles and the
// [sso-session] go from ~/.aws/config in one write (backup and history
// entry), the tunnels of those profiles are switched off, the session is
// signed out, and the caches forget it.
func (w *Watcher) handleDelete(rw http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req DeleteRequest
	if !decode(rw, r, &req) {
		return
	}
	w.editMu.Lock()
	defer w.editMu.Unlock()
	in, code, err := w.deleteInput(r.Context(), name)
	if err != nil {
		apiErr(rw, code, err)
		return
	}
	p := previewDelete(in)
	if len(p.Blocked) > 0 {
		api.WriteJSON(rw, http.StatusConflict, map[string]any{"error": "this SSO session cannot be deleted now: " + p.Blocked[0].Message, "preview": p})
		return
	}
	if req.Confirm == "" || req.Confirm != p.Confirm {
		api.WriteJSON(rw, http.StatusConflict, map[string]any{"error": ErrStale.Error(), "preview": p})
		return
	}
	c := in.c
	f := c.Config.Clone()
	for _, n := range p.Profiles {
		for s := f.Profile(n); s != nil; s = f.Profile(n) {
			if !f.RemoveSection(s.Header) {
				break
			}
		}
	}
	f.RemoveSection("sso-session " + name)

	var hist []HistoryTunnel
	var stop []int64
	for _, t := range p.Forwards {
		hist = append(hist, HistoryTunnel{ID: t.ID, Title: t.Title, Profile: t.Profile, WasOn: t.Enabled})
		if t.Enabled {
			stop = append(stop, t.ID)
		}
	}
	var signedOut []string
	if p.SignedIn {
		signedOut = []string{name}
	}
	summary := "Deleted SSO session " + name
	var extra []string
	if n := len(p.Profiles); n > 0 {
		extra = append(extra, "removed "+countOf(n, "profile", "profiles"))
	}
	if n := len(stop); n > 0 {
		extra = append(extra, "stopped "+countOf(n, "tunnel", "tunnels"))
	}
	if p.SignedIn {
		extra = append(extra, "signed out")
	}
	if len(extra) > 0 {
		summary += ": " + strings.Join(extra, ", ")
	}
	// Role credentials are found from the profiles, so list them before
	// the profiles go.
	before := *c
	saved, err := c.SaveChange(f, time.Now(), Change{Action: "sso.delete", Summary: summary,
		Tunnels: hist, RemovedProfiles: p.Profiles, SignedOut: signedOut})
	if errors.Is(err, ErrChanged) {
		apiErr(rw, http.StatusConflict, err)
		return
	}
	if err != nil {
		apiErr(rw, http.StatusInternalServerError, err)
		return
	}
	w.historyWarn(saved)
	res := DeleteResult{Deleted: true, Session: name, Backup: saved.Backup,
		StoppedForwards: []int64{}, RemovedProfiles: p.Profiles}
	if saved.Entry != nil {
		res.History = saved.Entry.ID
	}
	if len(stop) > 0 && w.Tunnels != nil {
		if err := w.Tunnels.SwitchTunnels(r.Context(), stop, false, "its AWS profile went with the SSO session "+name); err != nil {
			res.Warnings = append(res.Warnings, "switching tunnels off: "+err.Error())
		} else {
			res.StoppedForwards = stop
		}
	}
	if _, err := w.signOut(&before, name); err != nil {
		res.Warnings = append(res.Warnings, err.Error())
	} else {
		res.SignedOut = p.SignedIn
	}
	w.accounts.forget(name)
	w.mu.Lock()
	delete(w.logins, name) // its sign-in in the activity list links to a session that is gone
	w.mu.Unlock()
	if w.OnProfilesRemoved != nil && len(p.Profiles) > 0 {
		w.OnProfilesRemoved(p.Profiles)
	}
	w.reload()
	api.WriteJSON(rw, http.StatusOK, res)
}

// historyWarn logs a history entry that could not be written.
func (w *Watcher) historyWarn(s Saved) {
	if s.HistoryErr == nil {
		return
	}
	w.mu.Lock()
	log := w.log
	w.mu.Unlock()
	if log != nil {
		log.Warn("the change was saved but not added to the history", "err", s.HistoryErr)
	}
}
