package aws

import "slices"

// Profile kinds: how a profile gets its credentials.
const (
	KindSSO     = "sso"     // sso_session or sso_start_url
	KindRole    = "role"    // role_arn (assumes a role from another profile)
	KindProcess = "process" // credential_process
	KindKeys    = "keys"    // aws_access_key_id, usually in the credentials file
	KindOther   = "other"   // settings only (region, output...)
)

// Profile is one AWS profile as the CLI sees it: its section in the config
// file, its section in the credentials file, or both.
type Profile struct {
	Name string `json:"name"`
	// Owner is ferrybox when the config section (or, with none, the
	// credentials section) carries the Marker.
	Owner  Owner  `json:"owner"`
	Kind   string `json:"kind"`
	Region string `json:"region,omitempty"`
	// SSOSession names the [sso-session] block, for KindSSO.
	SSOSession string `json:"sso_session,omitempty"`
	// StartURL is a legacy SSO profile's sso_start_url (one with no
	// [sso-session] block).
	StartURL  string `json:"sso_start_url,omitempty"`
	AccountID string `json:"account_id,omitempty"`
	RoleName  string `json:"role_name,omitempty"`
	RoleARN   string `json:"role_arn,omitempty"`
	// Keys says where its static keys are: KeysPlaintext (in a file) or
	// KeysFerrybox (in ferrybox's secret store, read through its
	// credential_process); "" when it has none.
	Keys string `json:"keys,omitempty"`
	// KeysFile is the file with the keys, or with the credential_process
	// that reads them.
	KeysFile string `json:"keys_file,omitempty"`
	// Config and Credentials are the profile's sections (nil when absent).
	Config      *Section `json:"-"`
	Credentials *Section `json:"-"`
}

// Settings are the profile's settings, config file first, then the
// credentials file's; secret values are replaced by Hidden.
func (p Profile) Settings() []Setting {
	var out []Setting
	for _, s := range []*Section{p.Config, p.Credentials} {
		if s == nil {
			continue
		}
		for _, st := range s.Settings {
			st.Value = shownValue(st.Key, st.Value)
			out = append(out, st)
		}
	}
	return out
}

// Profiles lists every profile, in the order of the config file, then the
// profiles only the credentials file has. A repeated section counts once
// (the first, as for the CLI).
func (c *Config) Profiles() []Profile {
	var names []string
	for _, f := range []*File{c.Config, c.Credentials} {
		for _, s := range f.Sections {
			if (s.Kind == "profile" && s.Name != "" || s.Kind == "default") && !slices.Contains(names, s.Name) {
				names = append(names, s.Name)
			}
		}
	}
	out := make([]Profile, 0, len(names))
	for _, n := range names {
		p, _ := c.Profile(n)
		out = append(out, p)
	}
	return out
}

// Profile returns profile name, and false if neither file has it.
func (c *Config) Profile(name string) (Profile, bool) {
	p := Profile{Name: name, Config: c.Config.Profile(name), Credentials: c.Credentials.Profile(name), Owner: OwnerYours}
	if p.Config == nil && p.Credentials == nil {
		return Profile{}, false
	}
	switch {
	case p.Config != nil:
		p.Owner = p.Config.Owner
	default:
		p.Owner = p.Credentials.Owner
	}
	get := func(key string) string {
		for _, s := range []*Section{p.Config, p.Credentials} {
			if s == nil {
				continue
			}
			if v, ok := s.Get(key); ok {
				return v
			}
		}
		return ""
	}
	p.Region = get("region")
	p.SSOSession = get("sso_session")
	if p.SSOSession == "" {
		p.StartURL = get("sso_start_url")
	}
	p.AccountID = get("sso_account_id")
	p.RoleName = get("sso_role_name")
	p.RoleARN = get("role_arn")
	for _, f := range []*File{c.Credentials, c.Config} {
		s := f.Profile(name)
		if s == nil {
			continue
		}
		if _, ok := s.Get("aws_access_key_id"); ok {
			p.Keys, p.KeysFile = KeysPlaintext, f.Path
			break
		}
		if v, ok := s.Get("credential_process"); ok && p.Keys == "" {
			if n, ok := CredentialProcessProfile(v); ok && n == name {
				p.Keys, p.KeysFile = KeysFerrybox, f.Path
			}
		}
	}
	switch {
	case p.SSOSession != "" || p.StartURL != "":
		p.Kind = KindSSO
	case p.RoleARN != "":
		p.Kind = KindRole
	case get("credential_process") != "":
		p.Kind = KindProcess
	case get("aws_access_key_id") != "":
		p.Kind = KindKeys
	default:
		p.Kind = KindOther
	}
	return p, true
}
