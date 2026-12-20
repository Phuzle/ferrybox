package aws

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// DefaultScopes is what an SSO session asks for when no scopes are given.
const DefaultScopes = "sso:account:access"

// SSOSession is one [sso-session name] block of the config file.
type SSOSession struct {
	Name     string   `json:"name"`
	StartURL string   `json:"start_url"`
	Region   string   `json:"region"`
	Scopes   []string `json:"scopes,omitempty"`
	Owner    Owner    `json:"owner"`
	Line     int      `json:"line,omitempty"`
}

var (
	sessionNameRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_-]*$`)
	regionRE      = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]+$`)
	accountIDRE   = regexp.MustCompile(`^[0-9]{12}$`)
	roleNameRE    = regexp.MustCompile(`^[A-Za-z0-9+=,.@_-]+$`)
)

// Validate checks the fields ferrybox writes.
func (s SSOSession) Validate() error {
	if !sessionNameRE.MatchString(s.Name) {
		return fmt.Errorf("session name %q: start with a letter or digit; then letters, digits, - and _", s.Name)
	}
	u, err := url.Parse(s.StartURL)
	if err != nil || u.Scheme != "https" || u.Host == "" || strings.ContainsAny(s.StartURL, " \t") {
		return fmt.Errorf("start URL %q: want https://…", s.StartURL)
	}
	if !regionRE.MatchString(s.Region) {
		return fmt.Errorf("SSO region %q: want e.g. eu-west-1", s.Region)
	}
	for _, sc := range s.Scopes {
		if sc == "" || strings.ContainsAny(sc, ", \t") {
			return fmt.Errorf("scope %q", sc)
		}
	}
	return nil
}

// SSOSessions lists the config file's [sso-session] blocks in file order.
func (c *Config) SSOSessions() []SSOSession {
	var out []SSOSession
	for _, s := range c.Config.Sections {
		if s.Kind != "sso-session" || s.Name == "" || slices.ContainsFunc(out, func(o SSOSession) bool { return o.Name == s.Name }) {
			continue
		}
		out = append(out, sessionOf(s))
	}
	return out
}

// SSOSession returns the session called name, and false if there is none.
func (c *Config) SSOSession(name string) (SSOSession, bool) {
	s := c.Config.Section("sso-session " + name)
	if s == nil {
		return SSOSession{}, false
	}
	return sessionOf(s), true
}

func sessionOf(s *Section) SSOSession {
	out := SSOSession{Name: s.Name, Owner: s.Owner, Line: s.Line}
	out.StartURL, _ = s.Get("sso_start_url")
	out.Region, _ = s.Get("sso_region")
	if sc, _ := s.Get("sso_registration_scopes"); sc != "" {
		for _, p := range strings.Split(sc, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out.Scopes = append(out.Scopes, p)
			}
		}
	}
	return out
}

// SetSSOSession writes s as [sso-session name] in f (a config file):
// a new block marked as ferrybox's, or the changed keys of an existing one
// (its other lines stay). Ask before saving.
func (f *File) SetSSOSession(s SSOSession) error {
	if f.Kind != ConfigKind {
		return errors.New("aws config: SSO sessions live in the config file")
	}
	if err := s.Validate(); err != nil {
		return err
	}
	scopes := DefaultScopes
	if len(s.Scopes) > 0 {
		scopes = strings.Join(s.Scopes, ",")
	}
	h := "sso-session " + s.Name
	if old := f.Section(h); old != nil && old.Owner != OwnerFerrybox {
		return fmt.Errorf("sso-session %s %w", s.Name, ErrYours)
	}
	for _, kv := range [][2]string{{"sso_start_url", s.StartURL}, {"sso_region", s.Region}, {"sso_registration_scopes", scopes}} {
		if err := f.Set(h, kv[0], kv[1]); err != nil {
			return err
		}
	}
	return nil
}

// RoleProfile is a profile for one account and role of an SSO session.
type RoleProfile struct {
	Name      string `json:"name"`
	Session   string `json:"session"`
	AccountID string `json:"account_id"`
	RoleName  string `json:"role_name"`
	Region    string `json:"region,omitempty"`
}

// Validate checks the fields ferrybox writes.
func (r RoleProfile) Validate() error {
	switch {
	case !profileNameRE.MatchString(r.Name):
		return fmt.Errorf("profile name %q: use letters, digits and - _ . @ +", r.Name)
	case !sessionNameRE.MatchString(r.Session):
		return fmt.Errorf("session name %q", r.Session)
	case !accountIDRE.MatchString(r.AccountID):
		return fmt.Errorf("account id %q: want 12 digits", r.AccountID)
	case !roleNameRE.MatchString(r.RoleName):
		return fmt.Errorf("role name %q", r.RoleName)
	case r.Region != "" && !regionRE.MatchString(r.Region):
		return fmt.Errorf("region %q: want e.g. eu-west-1", r.Region)
	}
	return nil
}

// ErrYours means a profile or sso-session of that name is the user's:
// ferrybox does not overwrite it. Pick another name.
var ErrYours = errors.New("is yours; ferrybox does not overwrite it (pick another name)")

// ErrRepoint means a ferrybox profile of that name exists for another
// account or role: changing it needs the name given on purpose.
var ErrRepoint = errors.New("already exists for another account or role; give its name explicitly to repoint it")

// CheckRoleProfiles checks a batch of profiles before they are written: no
// two share a name; none takes the name of a profile of the user's, in the
// config or the credentials file; none repoints an existing ferrybox
// profile to another account or role unless repoint (the user named it).
func (c *Config) CheckRoleProfiles(rs []RoleProfile, repoint bool) error {
	seen := map[string]RoleProfile{}
	for _, r := range rs {
		if err := r.Validate(); err != nil {
			return err
		}
		if o, dup := seen[r.Name]; dup {
			return fmt.Errorf("profile name %s is wanted for both %s/%s and %s/%s: name one of them with -name", r.Name, o.AccountID, o.RoleName, r.AccountID, r.RoleName)
		}
		seen[r.Name] = r
		p, ok := c.Profile(r.Name)
		if !ok {
			continue
		}
		if p.Credentials != nil && p.Credentials.Owner != OwnerFerrybox || p.Config != nil && p.Config.Owner != OwnerFerrybox {
			return fmt.Errorf("profile %s %w", r.Name, ErrYours)
		}
		if !repoint && (p.AccountID != r.AccountID || p.RoleName != r.RoleName || p.SSOSession != r.Session) {
			return fmt.Errorf("profile %s (%s/%s) %w", r.Name, p.AccountID, p.RoleName, ErrRepoint)
		}
	}
	return nil
}

// SetRoleProfile writes r as [profile name] in f (a config file), marked as
// ferrybox's. A ferrybox profile of that name is updated; one of the
// user's is refused with ErrYours. Ask before saving.
func (f *File) SetRoleProfile(r RoleProfile) error {
	if f.Kind != ConfigKind {
		return errors.New("aws config: SSO profiles live in the config file")
	}
	if err := r.Validate(); err != nil {
		return err
	}
	if s := f.Profile(r.Name); s != nil && s.Owner != OwnerFerrybox {
		return fmt.Errorf("profile %s %w", r.Name, ErrYours)
	}
	h := f.ProfileHeader(r.Name)
	kvs := [][2]string{{"sso_session", r.Session}, {"sso_account_id", r.AccountID}, {"sso_role_name", r.RoleName}}
	if r.Region != "" {
		kvs = append(kvs, [2]string{"region", r.Region})
	}
	for _, kv := range kvs {
		if err := f.Set(h, kv[0], kv[1]); err != nil {
			return err
		}
	}
	return nil
}

var nameJunkRE = regexp.MustCompile(`[^A-Za-z0-9_.@+-]+`)

// DefaultProfileName is <account>-<role>: the account's name (lower case,
// other characters as -) or, without one, its id.
func DefaultProfileName(a Account, role string) string {
	acct := strings.Trim(nameJunkRE.ReplaceAllString(strings.ToLower(a.Name), "-"), "-.")
	if acct == "" {
		acct = a.ID
	}
	return acct + "-" + role
}

// Stale lists the profiles of session whose account and role are no longer
// in accounts (as just listed from AWS). They are flagged, never removed.
func (c *Config) Stale(session string, accounts []Account) []Profile {
	have := map[string]bool{}
	for _, a := range accounts {
		for _, r := range a.Roles {
			have[a.ID+"/"+r] = true
		}
	}
	var out []Profile
	for _, p := range c.Profiles() {
		if p.SSOSession == session && p.AccountID != "" && p.RoleName != "" && !have[p.AccountID+"/"+p.RoleName] {
			out = append(out, p)
		}
	}
	return out
}

// TokenStatus is whether an SSO session is signed in. It never holds the
// token.
type TokenStatus struct {
	Session   string    `json:"session"`
	SignedIn  bool      `json:"signed_in"`
	ExpiresAt time.Time `json:"expires_at,omitzero"`
}

// TokenPath is where the AWS CLI caches session's token:
// ~/.aws/sso/cache/<sha1 of the session name>.json.
func (p Paths) TokenPath(session string) string {
	sum := sha1.Sum([]byte(session))
	return filepath.Join(p.Home, ".aws", "sso", "cache", hex.EncodeToString(sum[:])+".json")
}

// cachedToken is the part of the CLI's cache file ferrybox reads. The token
// stays in this value: it is handed to the aws CLI in a private input file
// that is removed as soon as aws exits (inputFile), and nowhere else.
type cachedToken struct {
	AccessToken secret `json:"accessToken"`
	ExpiresAt   string `json:"expiresAt"`
}

// secret is a token that does not print, log or marshal.
type secret string

func (secret) String() string               { return Hidden }
func (secret) GoString() string             { return Hidden }
func (secret) MarshalJSON() ([]byte, error) { return json.Marshal(Hidden) }
func (s *secret) UnmarshalJSON(b []byte) error {
	var v string
	err := json.Unmarshal(b, &v)
	*s = secret(v)
	return err
}

func (t cachedToken) expiry() time.Time {
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05UTC", "2006-01-02T15:04:05Z0700"} {
		if e, err := time.Parse(layout, t.ExpiresAt); err == nil {
			return e
		}
	}
	return time.Time{}
}

// readToken reads session's cached token. A missing file is (zero, nil).
func (p Paths) readToken(session string) (cachedToken, error) {
	data, err := readFile(p.TokenPath(session))
	if err != nil || data == nil {
		return cachedToken{}, err
	}
	var t cachedToken
	if err := json.Unmarshal(data, &t); err != nil {
		// The error could quote the file: say only which file.
		return cachedToken{}, fmt.Errorf("aws sso: cannot read the token cache %s", p.TokenPath(session))
	}
	return t, nil
}

// Token reports whether session has a token that has not expired at now.
func (p Paths) Token(session string, now time.Time) (TokenStatus, error) {
	st := TokenStatus{Session: session}
	t, err := p.readToken(session)
	if err != nil {
		return st, err
	}
	st.ExpiresAt = t.expiry()
	st.SignedIn = t.AccessToken != "" && now.Before(st.ExpiresAt)
	return st, nil
}

// ErrSignedOut means the session has no valid token: sign in first.
var ErrSignedOut = errors.New("not signed in, or the sign-in expired")
