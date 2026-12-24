package aws

import (
	"context"
	"errors"
	"log/slog"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/notify"
)

// Defaults of Sessions.
const (
	DefaultCheckInterval = time.Minute
	DefaultWhoAmITTL     = 5 * time.Minute
	DefaultRecheckAfter  = 15 * time.Second
)

// whoamiWorkers bounds the aws processes checking profiles at once.
const whoamiWorkers = 4

// ProfileStatus is a profile's health: who it is (sts get-caller-identity)
// and when its sign-in and role session expire. It holds no token.
type ProfileStatus struct {
	Profile    string `json:"profile"`
	Kind       string `json:"kind"`
	SSOSession string `json:"sso_session,omitempty"`
	Default    bool   `json:"default,omitempty"`
	// Healthy: the last check answered.
	Healthy bool `json:"healthy"`
	// NeedsSignIn: the last check said the sign-in is gone.
	NeedsSignIn bool      `json:"needs_sign_in,omitempty"`
	Error       string    `json:"error,omitempty"`
	Account     string    `json:"account,omitempty"`
	ARN         string    `json:"arn,omitempty"`
	Role        string    `json:"role,omitempty"`
	CheckedAt   time.Time `json:"checked_at,omitzero"`
	// SignInExpires is the SSO token's expiry; RoleExpires the cached role
	// credentials'. The *In fields count down from the time of the answer,
	// in seconds (negative once past).
	SignInExpires   time.Time `json:"sign_in_expires,omitzero"`
	SignInExpiresIn *int64    `json:"sign_in_expires_in,omitempty"`
	RoleExpires     time.Time `json:"role_expires,omitzero"`
	RoleExpiresIn   *int64    `json:"role_expires_in,omitempty"`
}

// configIdentity is the account and role p's config names: an SSO
// profile's sso_account_id and sso_role_name, or the parts of role_arn.
func configIdentity(p Profile) (account, role string) {
	if p.AccountID != "" || p.RoleName != "" {
		return p.AccountID, p.RoleName
	}
	// arn:aws:iam::123456789012:role/path/Name
	parts := strings.SplitN(p.RoleARN, ":", 6)
	if len(parts) == 6 && strings.HasPrefix(parts[5], "role/") {
		return parts[4], parts[5][strings.LastIndex(parts[5], "/")+1:]
	}
	return "", ""
}

// Status is every profile's health, and the settings.
type Status struct {
	Profiles []ProfileStatus `json:"profiles"`
	Settings Settings        `json:"settings"`
	// WarnMinutes is the alert's lead time in effect.
	WarnMinutes int `json:"warn_minutes_effective"`
}

type whoami struct {
	id  Identity
	err error
	at  time.Time
}

// flight is a whoami being asked: others asking about the same profile
// meanwhile wait for its answer instead of running aws again.
type flight struct {
	done    chan struct{}
	started time.Time // for Activity
	w       whoami
	ok      bool // false: the one asking was cancelled
}

// tracked is what the expiry check remembers about one SSO token.
type tracked struct {
	valid     bool
	expires   time.Time
	warned    time.Time // the expiry the "expiring" alert was for
	expired   time.Time // the expiry the "expired" alert was for
	refreshed time.Time // the expiry a silent refresh was tried for
}

// Sessions is the daemon service that tracks AWS sign-ins: each profile's
// identity (cached, rate limited), the SSO token's and role session's
// expiry from the AWS CLI's caches (read, never copied), alerts before and
// at expiry through Notify, and OnSignIn when a token comes back, so
// forwards waiting for a sign-in start again.
type Sessions struct {
	// Paths default to DefaultPaths().
	Paths Paths
	// AWSPath is the aws binary; empty means "aws" on $PATH.
	AWSPath string
	Notify  notify.Poster
	// History, when set, gets a timeline line when a sign-in begins and
	// ends; a token aws renewed by itself is no news.
	History history.Recorder
	// OnSignIn, if set, is called with the profiles of an SSO token that
	// became valid (a new sign-in, or a refresh that moved its expiry).
	OnSignIn func(profiles []string)
	// Now defaults to time.Now; tests set a fake clock.
	Now          func() time.Time
	Interval     time.Duration // expiry check; DefaultCheckInterval
	WhoAmITTL    time.Duration // DefaultWhoAmITTL
	RecheckAfter time.Duration // a forced check of one profile, at most this often; DefaultRecheckAfter

	mu      sync.Mutex
	setMu   sync.Mutex // one settings change at a time
	who     map[string]whoami
	flights map[string]*flight
	tokens  map[string]*tracked
	log     *slog.Logger
	ctx     context.Context
	setOnce sync.Once
}

// Name implements daemon.Service.
func (s *Sessions) Name() string { return "aws-sessions" }

func (s *Sessions) defaults() {
	s.setOnce.Do(func() {
		if s.Now == nil {
			s.Now = time.Now
		}
		if s.Interval <= 0 {
			s.Interval = DefaultCheckInterval
		}
		if s.WhoAmITTL <= 0 {
			s.WhoAmITTL = DefaultWhoAmITTL
		}
		if s.RecheckAfter <= 0 {
			s.RecheckAfter = DefaultRecheckAfter
		}
		if s.log == nil {
			s.log = slog.New(slog.DiscardHandler)
		}
		s.who = map[string]whoami{}
		s.flights = map[string]*flight{}
		s.tokens = map[string]*tracked{}
	})
}

// Start implements daemon.Service: it checks expiries every Interval.
func (s *Sessions) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	if s.Paths.Home == "" {
		p, err := DefaultPaths()
		if err != nil {
			return nil, err
		}
		s.Paths = p
	}
	s.log = h.Logger().With("service", s.Name())
	s.defaults()
	ctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.mu.Lock()
	s.ctx = ctx
	s.mu.Unlock()
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(s.Interval)
		defer t.Stop()
		for {
			s.Check(ctx)
			// Keeps the SSO profiles' identities the dashboard reads
			// fresh (each is asked again only once older than WhoAmITTL).
			if _, err := s.status(ctx, "", Normal, true); err != nil && ctx.Err() == nil {
				s.log.Warn("aws sessions: checking profiles", "err", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	}()
	return func(context.Context) error { cancel(); <-done; return nil }, nil
}

// cli runs AWSPath, or the aws found on $PATH or in Homebrew's folders
// (the daemon under launchd has neither on its PATH).
func (s *Sessions) cli() *CLI {
	path := s.AWSPath
	if path == "" {
		path = ToolPath("aws")
	}
	return &CLI{Paths: s.Paths, Path: path, Log: s.log}
}

// Check modes: how fresh an identity must be.
type checkMode int

const (
	Cached  checkMode = iota // only what was asked before; never runs aws
	Normal                   // asks again once older than WhoAmITTL
	Refresh                  // asks again once older than RecheckAfter
)

// identity is profile's whoami: the cached answer while younger than
// WhoAmITTL (or, with Refresh, than RecheckAfter), else a new one. With
// Cached, ok is false when there is no answer yet. One aws runs per profile
// at a time: two refreshes at once share its answer (two aws renewing one
// SSO token together could race on its refresh token).
func (s *Sessions) identity(ctx context.Context, profile string, mode checkMode) (whoami, bool) {
	s.defaults()
	if mode == Cached {
		s.mu.Lock()
		w, ok := s.who[profile]
		s.mu.Unlock()
		return w, ok
	}
	fresh := s.WhoAmITTL
	if mode == Refresh {
		fresh = s.RecheckAfter
	}
	for {
		now := s.Now()
		s.mu.Lock()
		if w, ok := s.who[profile]; ok && now.Sub(w.at) < fresh {
			s.mu.Unlock()
			return w, true
		}
		if f := s.flights[profile]; f != nil {
			s.mu.Unlock()
			select {
			case <-f.done:
			case <-ctx.Done():
				return whoami{err: ctx.Err(), at: now}, true
			}
			if f.ok {
				return f.w, true
			}
			continue // the one asking gave up: ask again
		}
		f := &flight{done: make(chan struct{}), started: now}
		s.flights[profile] = f
		s.mu.Unlock()

		id, err := s.cli().WhoAmI(ctx, profile)
		at := s.Now()
		s.mu.Lock()
		delete(s.flights, profile)
		if ctx.Err() == nil {
			f.w, f.ok = whoami{id: id, err: err, at: at}, true
			s.who[profile] = f.w
		}
		s.mu.Unlock()
		close(f.done)
		if !f.ok {
			return whoami{err: ctx.Err(), at: now}, true
		}
		return f.w, true
	}
}

// Status checks the profiles (all, or only the one named) and reports
// them. Refresh asks aws again now (within RecheckAfter of the last ask,
// the answer is reused): for an SSO profile aws renews the token from its
// refresh token if it can. Cached runs nothing.
func (s *Sessions) Status(ctx context.Context, only string, mode checkMode) (Status, error) {
	return s.status(ctx, only, mode, false)
}

// status is Status; ssoOnly asks aws only about SSO profiles (the others
// are reported from what was asked before). The background check uses it:
// a credential_process or MFA role could prompt the user every time.
func (s *Sessions) status(ctx context.Context, only string, mode checkMode, ssoOnly bool) (Status, error) {
	s.defaults()
	c, err := Load(s.Paths)
	if err != nil {
		return Status{}, err
	}
	set, err := s.Paths.LoadSettings()
	if err != nil {
		return Status{}, err
	}
	var profiles []Profile
	for _, p := range c.Profiles() {
		if only == "" || p.Name == only {
			profiles = append(profiles, p)
		}
	}
	if only != "" && len(profiles) == 0 {
		return Status{}, errors.New("no AWS profile " + only)
	}
	out := make([]ProfileStatus, len(profiles))
	var wg sync.WaitGroup
	sem := make(chan struct{}, whoamiWorkers)
	for i, p := range profiles {
		out[i] = ProfileStatus{Profile: p.Name, Kind: p.Kind, SSOSession: p.SSOSession, Default: p.Name == set.DefaultProfile}
		// Until a check answers, the account and role the config names.
		out[i].Account, out[i].Role = configIdentity(p)
		if p.Kind == KindOther || ValidProfileName(p.Name) != nil {
			out[i].Error = "nothing to sign in with"
			if p.Kind != KindOther {
				out[i].Error = "ferrybox does not check profiles with this name"
			}
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			m := mode
			if ssoOnly && p.Kind != KindSSO {
				m = Cached
			}
			w, ok := s.identity(ctx, p.Name, m)
			if !ok {
				return // not checked yet
			}
			st := &out[i]
			st.CheckedAt = w.at.UTC()
			if w.err != nil {
				st.Error = w.err.Error()
				st.NeedsSignIn = errors.Is(w.err, ErrSignedOut)
			} else {
				st.Healthy, st.Account, st.ARN, st.Role = true, w.id.Account, w.id.ARN, w.id.Role()
			}
		}()
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return Status{}, err
	}
	now := s.Now()
	for i, p := range profiles {
		if key := p.TokenKey(); key != "" {
			if t, err := s.Paths.Token(key, now); err == nil && !t.ExpiresAt.IsZero() {
				out[i].SignInExpires = t.ExpiresAt.UTC()
				out[i].SignInExpiresIn = secondsUntil(now, t.ExpiresAt)
			}
		}
		if e, err := s.Paths.RoleExpiry(p); err == nil && !e.IsZero() {
			out[i].RoleExpires = e.UTC()
			out[i].RoleExpiresIn = secondsUntil(now, e)
		}
	}
	return Status{Profiles: out, Settings: set, WarnMinutes: int(set.Warn() / time.Minute)}, nil
}

func secondsUntil(now, t time.Time) *int64 {
	n := int64(t.Sub(now) / time.Second)
	return &n
}

// Check looks at each SSO token's expiry once: the first time it is
// within the warning time (or past expiry) it asks aws (which renews the
// token from its refresh token when it can), then alerts within the
// warning time and again at expiry, once each, unless the expiry moved. A
// token that became valid calls OnSignIn with its profiles.
func (s *Sessions) Check(ctx context.Context) {
	s.defaults()
	c, err := Load(s.Paths)
	if err != nil {
		s.log.Warn("aws sessions: reading the config", "err", err)
		return
	}
	set, err := s.Paths.LoadSettings()
	if err != nil {
		s.log.Warn("aws sessions: reading the settings", "err", err)
	}
	byKey := map[string]*tokenProfiles{}
	for _, p := range c.Profiles() {
		k := p.TokenKey()
		if k == "" || ValidProfileName(p.Name) != nil {
			continue
		}
		g := byKey[k]
		if g == nil {
			g = &tokenProfiles{}
			byKey[k] = g
		}
		g.names = append(g.names, p.Name)
		g.session = p.SSOSession != ""
		// aws renews the token only for a profile it can get role
		// credentials for (not one kept only for `aws sso login`).
		if g.renew == "" && p.AccountID != "" && p.RoleName != "" {
			g.renew = p.Name
		}
	}
	keys := make([]string, 0, len(byKey))
	for k := range byKey {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, key := range keys {
		if ctx.Err() != nil {
			return
		}
		s.checkToken(ctx, key, byKey[key], set.Warn())
	}
}

// tokenProfiles are the profiles that use one SSO token, and the one aws
// can renew it through ("" if none).
type tokenProfiles struct {
	names   []string
	renew   string
	session bool // the key is an sso-session's name (not a legacy start URL)
}

// signInLink is the dashboard page of a sign-in's alerts: the SSO
// session's page, else (a legacy start URL) its one profile's page, else
// the Sessions list. notify.Page and the dashboard's notificationPage
// (web/src/lib/links.ts) open it.
func signInLink(key string, g *tokenProfiles) string {
	switch {
	case g.session:
		return "/aws/sso/" + url.PathEscape(key)
	case len(g.names) == 1:
		return "/aws/sessions/" + url.PathEscape(g.names[0])
	}
	return "/aws/sessions"
}

// oldExpiry: a sign-in that had already expired this long before ferrybox
// first saw it gets no alert (an SSO session not used for days would
// otherwise alert at every daemon start).
const oldExpiry = time.Hour

func (s *Sessions) checkToken(ctx context.Context, key string, g *tokenProfiles, warn time.Duration) {
	profiles := g.names
	now := s.Now()
	st, err := s.Paths.Token(key, now)
	if err != nil {
		s.log.Warn("aws sessions: reading the token cache", "session", key, "err", err)
		return
	}
	s.mu.Lock()
	t := s.tokens[key]
	first := t == nil
	if first {
		t = &tracked{}
		s.tokens[key] = t
	}
	was := t.valid
	came := st.SignedIn && (!t.valid || st.ExpiresAt.After(t.expires)) && !first
	if first && !st.SignedIn && !st.ExpiresAt.IsZero() && now.Sub(st.ExpiresAt) > oldExpiry {
		t.warned, t.expired, t.refreshed = st.ExpiresAt, st.ExpiresAt, st.ExpiresAt
	}
	t.valid, t.expires = st.SignedIn, st.ExpiresAt
	s.mu.Unlock()
	if came {
		if s.History != nil && !was {
			s.History.Record(signedInLine(key, st.ExpiresAt, signInLink(key, g)))
		}
		s.signedIn(ctx, key, profiles)
		return
	}
	if st.ExpiresAt.IsZero() {
		return // never signed in: nothing to warn about
	}
	due := !now.Before(st.ExpiresAt)
	soon := warn > 0 && !due && st.ExpiresAt.Sub(now) <= warn
	if !due && !soon {
		return
	}
	s.mu.Lock()
	tried := t.refreshed.Equal(st.ExpiresAt) && !t.refreshed.IsZero()
	alerted := (soon && t.warned.Equal(st.ExpiresAt)) || (due && t.expired.Equal(st.ExpiresAt))
	if !tried {
		t.refreshed = st.ExpiresAt
	}
	s.mu.Unlock()
	if alerted {
		return
	}
	if !tried && g.renew != "" {
		// aws renews the token on use if it still can.
		s.identity(ctx, g.renew, Refresh)
		if again, err := s.Paths.Token(key, s.Now()); err == nil && again.SignedIn && again.ExpiresAt.After(st.ExpiresAt) {
			s.mu.Lock()
			t.valid, t.expires = true, again.ExpiresAt
			s.mu.Unlock()
			s.signedIn(ctx, key, profiles)
			return
		}
	}
	s.mu.Lock()
	if due {
		t.expired = st.ExpiresAt
		t.warned = st.ExpiresAt
	} else {
		t.warned = st.ExpiresAt
	}
	s.mu.Unlock()
	if due {
		if s.History != nil {
			s.History.Record(endedLine(key, st.ExpiresAt, signInLink(key, g)))
		}
		// The "expiring" row is out of date now.
		s.dismissKeys(ctx, ExpiringKey(key))
		s.post(ctx, notify.Event{Kind: notify.AWSSessionExpired, Severity: notify.Error,
			Title: "AWS sign-in expired: " + key,
			Body:  "Sign in again to use " + joinNames(profiles) + ".",
			Link:  signInLink(key, g), Key: ExpiredKey(key)})
		return
	}
	mins := int(st.ExpiresAt.Sub(now).Round(time.Minute) / time.Minute)
	s.post(ctx, notify.Event{Kind: notify.AWSSessionExpiring, Severity: notify.Warning,
		Title: "AWS sign-in expires soon: " + key,
		Body:  "In " + plural(mins, "minute") + "; sign in again to keep using " + joinNames(profiles) + ".",
		Link:  signInLink(key, g), Key: ExpiringKey(key)})
}

// ExpiringKey and ExpiredKey are the notification keys of a sign-in's two
// alerts. They differ, so the "expired" alert is not held back by the
// per-key alert limit right after "expiring" (with a short warn time).
func ExpiringKey(session string) string { return "aws:session:expiring:" + session }
func ExpiredKey(session string) string  { return "aws:session:expired:" + session }

func legacyKey(session string) string { return "aws:session:" + session }

// dismissKeys dismisses the alerts with these keys, when Notify can.
func (s *Sessions) dismissKeys(ctx context.Context, keys ...string) {
	d, ok := s.Notify.(interface {
		DismissKey(ctx context.Context, key string) error
	})
	if !ok {
		return
	}
	for _, k := range keys {
		if err := d.DismissKey(ctx, k); err != nil {
			s.log.Warn("aws sessions: dismissing the alert", "err", err)
		}
	}
}

// signedIn forgets the profiles' cached answers (they were for the old
// sign-in), clears the alert and calls OnSignIn.
func (s *Sessions) signedIn(ctx context.Context, key string, profiles []string) {
	s.mu.Lock()
	for _, p := range profiles {
		delete(s.who, p)
	}
	s.mu.Unlock()
	// legacyKey: alerts posted before expiring and expired had keys of
	// their own.
	s.dismissKeys(ctx, ExpiringKey(key), ExpiredKey(key), legacyKey(key))
	if s.OnSignIn != nil {
		s.OnSignIn(append([]string(nil), profiles...))
	}
}

func (s *Sessions) post(ctx context.Context, e notify.Event) {
	if s.Notify == nil {
		return
	}
	if err := s.Notify.Post(ctx, e); err != nil {
		s.log.Warn("aws sessions: notification failed", "err", err)
	}
}

func joinNames(names []string) string {
	switch len(names) {
	case 0:
		return "its profiles"
	case 1:
		return names[0]
	case 2:
		return names[0] + " and " + names[1]
	case 3:
		return names[0] + ", " + names[1] + " and " + names[2]
	}
	return names[0] + ", " + names[1] + " and " + plural(len(names)-2, "other profile")
}

func plural(n int, word string) string {
	if n == 1 {
		return "1 " + word
	}
	return strconv.Itoa(n) + " " + word + "s"
}
