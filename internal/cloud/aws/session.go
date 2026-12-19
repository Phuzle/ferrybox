package aws

import (
	"bytes"
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// Identity is what `aws sts get-caller-identity` says a profile is.
type Identity struct {
	Account string `json:"account"`
	ARN     string `json:"arn"`
	UserID  string `json:"user_id"`
}

// Role is the role name in an assumed-role ARN
// (arn:aws:sts::123:assumed-role/Role/session), or "".
func (i Identity) Role() string {
	_, rest, ok := strings.Cut(i.ARN, ":assumed-role/")
	if !ok {
		return ""
	}
	role, _, _ := strings.Cut(rest, "/")
	return role
}

// signedOutRE matches what aws prints when a profile's sign-in is gone:
// an expired or missing SSO token, or expired role credentials.
var signedOutRE = regexp.MustCompile(`(?i)(token has expired|sso session .*(expired|invalid)|ExpiredToken|UnauthorizedException|Error loading SSO Token|aws sso login|InvalidGrantException)`)

// whoamiTimeout bounds one sts get-caller-identity (after the wait for
// its SSO session's other aws calls).
var whoamiTimeout = 30 * time.Second

// WhoAmI runs `aws sts get-caller-identity --profile profile`. An error
// that says the sign-in is gone wraps ErrSignedOut.
func (a *CLI) WhoAmI(ctx context.Context, profile string) (Identity, error) {
	if err := ValidProfileName(profile); err != nil {
		return Identity{}, err
	}
	stdout, stderr, err := a.runAWS(ctx, call{profile: profile, timeout: whoamiTimeout,
		args: []string{"sts", "get-caller-identity", "--profile", profile, "--output", "json", "--no-cli-pager"}})
	if err != nil {
		if ctx.Err() != nil || errNoAnswer(err) {
			return Identity{}, err
		}
		msg := lastLine(stderr)
		if signedOutRE.MatchString(stderr) {
			return Identity{}, fmt.Errorf("%w: %s", ErrSignedOut, msg)
		}
		return Identity{}, fmt.Errorf("aws sts get-caller-identity: %v: %s", err, msg)
	}
	var out struct {
		UserID  string `json:"UserId"`
		Account string `json:"Account"`
		ARN     string `json:"Arn"`
	}
	if err := json.Unmarshal(stdout, &out); err != nil {
		return Identity{}, fmt.Errorf("aws sts get-caller-identity: unexpected output: %v", err)
	}
	return Identity{Account: out.Account, ARN: out.ARN, UserID: out.UserID}, nil
}

// lastLine is the last non-blank line of s, cut to 300 bytes: aws's error.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	l := strings.TrimSpace(lines[len(lines)-1])
	if len(l) > 300 {
		l = l[:300] + "…"
	}
	return l
}

// TokenKey is the name the CLI caches p's SSO token under: its
// sso_session, or a legacy profile's sso_start_url. "" for other kinds.
func (p Profile) TokenKey() string {
	if p.SSOSession != "" {
		return p.SSOSession
	}
	return p.StartURL
}

// RoleCachePath is where the AWS CLI caches the role credentials of SSO
// profile p: ~/.aws/cli/cache/<sha1 of the JSON of its account, role and
// session (or start URL)>.json, as botocore's SSO credential fetcher names
// it. "" when p is not an SSO profile with an account and role.
func (paths Paths) RoleCachePath(p Profile) string {
	if p.Kind != KindSSO || p.AccountID == "" || p.RoleName == "" {
		return ""
	}
	args := map[string]string{"accountId": p.AccountID, "roleName": p.RoleName}
	if p.SSOSession != "" {
		args["sessionName"] = p.SSOSession
	} else {
		args["startUrl"] = p.StartURL
	}
	// Python's json.dumps(sort_keys=True, separators=(",", ":")): Go sorts
	// map keys; HTML escaping off, as Python does not escape <, > or &.
	var b bytes.Buffer
	enc := json.NewEncoder(&b)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(args); err != nil {
		return ""
	}
	sum := sha1.Sum(bytes.TrimSuffix(b.Bytes(), []byte("\n")))
	return filepath.Join(paths.Home, ".aws", "cli", "cache", hex.EncodeToString(sum[:])+".json")
}

// RoleExpiry is when p's cached role credentials expire; zero when none
// are cached. Only the expiry is read: the keys in the file are never
// decoded.
func (paths Paths) RoleExpiry(p Profile) (time.Time, error) {
	path := paths.RoleCachePath(p)
	if path == "" {
		return time.Time{}, nil
	}
	data, err := readFile(path)
	if err != nil || data == nil {
		return time.Time{}, err
	}
	var c struct {
		Credentials struct {
			Expiration string `json:"Expiration"`
		} `json:"Credentials"`
	}
	if err := json.Unmarshal(data, &c); err != nil {
		return time.Time{}, fmt.Errorf("aws: cannot read the credentials cache %s", path)
	}
	return cachedToken{ExpiresAt: c.Credentials.Expiration}.expiry(), nil
}

// Settings are ferrybox's own AWS settings, in ~/.aws/ferrybox/settings.json
// (never in ~/.aws/config).
type Settings struct {
	// DefaultProfile is the AWS_PROFILE `fbx aws env` prints.
	DefaultProfile string `json:"default_profile,omitempty"`
	// WarnMinutes is how long before a sign-in expires the alert comes;
	// 0 means DefaultWarn, a negative value no early alert.
	WarnMinutes int `json:"warn_minutes,omitempty"`
}

// DefaultWarn is how long before a sign-in expires the alert comes.
const DefaultWarn = 15 * time.Minute

// Warn is the alert's lead time (0: no early alert).
func (s Settings) Warn() time.Duration {
	switch {
	case s.WarnMinutes < 0:
		return 0
	case s.WarnMinutes == 0:
		return DefaultWarn
	}
	return time.Duration(s.WarnMinutes) * time.Minute
}

// SettingsPath is ~/.aws/ferrybox/settings.json.
func (p Paths) SettingsPath() string { return filepath.Join(p.FerryboxDir(), "settings.json") }

// LoadSettings reads the settings; a missing file is the defaults.
func (p Paths) LoadSettings() (Settings, error) {
	var s Settings
	data, err := readFile(p.SettingsPath())
	if err != nil || data == nil {
		return s, err
	}
	if err := json.Unmarshal(data, &s); err != nil {
		return Settings{}, fmt.Errorf("%s: %v", p.SettingsPath(), err)
	}
	return s, nil
}

// SaveSettings writes the settings (0600, atomically) after checking
// them.
func (p Paths) SaveSettings(s Settings) error {
	if s.DefaultProfile != "" {
		if err := ValidProfileName(s.DefaultProfile); err != nil {
			return err
		}
	}
	if s.WarnMinutes > 24*60 {
		return errors.New("warn: at most 24 hours")
	}
	if err := (&Config{Paths: p}).ensureDir(); err != nil {
		return err
	}
	data, err := json.MarshalIndent(s, "", "  ")
	if err != nil {
		return err
	}
	return writeAtomic(p.SettingsPath(), append(data, '\n'), 0o600)
}

// EnvLines are the shell lines that set AWS_PROFILE to profile: sh
// ("export AWS_PROFILE='p';") or, with csh, csh's setenv.
func EnvLines(profile string, csh bool) (string, error) {
	if err := ValidProfileName(profile); err != nil {
		return "", err
	}
	// ValidProfileName allows no quote, so single quotes are enough.
	if csh {
		return "setenv AWS_PROFILE '" + profile + "';\n", nil
	}
	return "export AWS_PROFILE='" + profile + "';\n", nil
}
