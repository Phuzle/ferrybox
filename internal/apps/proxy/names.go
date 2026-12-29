package proxy

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/crypto/bcrypt"
)

// Everything a person types that ends up in Caddy's config goes through one
// of the checks in this file first, and the site file is made only of what
// passed them, of ferrybox's own words, and of names that match
// apps.NamePattern. Each check allows a small set of bytes, none of which
// means anything to the Caddyfile beyond a word: no space, quote, brace,
// backslash, hash, newline or "{" placeholder. So no name, redirect or
// password can add a directive, a site or an import.

// ErrBadName is a domain, user or password that ferrybox does not take.
// The error that wraps it says why.
var ErrBadName = errors.New("not allowed")

var labelPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

// CheckDomain returns the domain in the one form ferrybox keeps (lower
// case), or an error saying what is wrong. A domain is two or more labels of
// letters, digits and "-", at most 253 bytes, no "*", no dot at the end, no
// IP address, no port, no scheme or path. Names in other scripts are written
// as punycode (xn--...).
func CheckDomain(name string) (string, error) {
	if name == "" {
		return "", fmt.Errorf("%w: the domain is empty", ErrBadName)
	}
	if !utf8.ValidString(name) || strings.IndexFunc(name, func(r rune) bool { return r > 0x7e || r < 0x21 }) >= 0 {
		return "", fmt.Errorf("%w: a domain has only letters a to z, digits, \"-\" and \".\"; write other letters as punycode (xn--...)", ErrBadName)
	}
	if len(name) > 253 {
		return "", fmt.Errorf("%w: the domain is longer than 253 characters", ErrBadName)
	}
	name = strings.ToLower(name)
	if strings.Contains(name, "://") || strings.ContainsAny(name, "/:") {
		return "", fmt.Errorf("%w: give only the name, like shop.example.com, without http://, a port or a path", ErrBadName)
	}
	if strings.HasSuffix(name, ".") {
		return "", fmt.Errorf("%w: the domain ends with a dot", ErrBadName)
	}
	labels := strings.Split(name, ".")
	if len(labels) < 2 {
		return "", fmt.Errorf("%w: a domain has at least two parts, like example.com", ErrBadName)
	}
	for _, l := range labels {
		if !labelPattern.MatchString(l) {
			return "", fmt.Errorf("%w: %q is not a valid part of a domain (letters a to z, digits and \"-\", not at the start or end, at most 63)", ErrBadName, l)
		}
	}
	tld := labels[len(labels)-1]
	if strings.Trim(tld, "0123456789") == "" {
		return "", fmt.Errorf("%w: an IP address is not a domain", ErrBadName)
	}
	if tld == "localhost" || tld == "local" || tld == "internal" || tld == "invalid" {
		return "", fmt.Errorf("%w: .%s names never reach a host from the internet", ErrBadName, tld)
	}
	return name, nil
}

// CheckDomains checks one environment's domains together: each name once,
// each redirect to another domain of the same environment that is not a
// redirect itself, each other domain to a service. services are the
// environment's web services. It returns the domains with clean names.
func CheckDomains(ds []Domain, services []string) ([]Domain, error) {
	out := make([]Domain, 0, len(ds))
	seen := map[string]bool{}
	for _, d := range ds {
		n, err := CheckDomain(d.Name)
		if err != nil {
			return nil, err
		}
		if seen[n] {
			return nil, fmt.Errorf("%w: %s is there twice", ErrBadName, n)
		}
		seen[n] = true
		d.Name = n
		out = append(out, d)
	}
	for i, d := range out {
		switch {
		case d.RedirectTo != "" && d.Service != "":
			return nil, fmt.Errorf("%w: %s either leads to a service or sends visitors on, not both", ErrBadName, d.Name)
		case d.RedirectTo != "":
			to, err := CheckDomain(d.RedirectTo)
			if err != nil {
				return nil, fmt.Errorf("redirect of %s: %w", d.Name, err)
			}
			if to == d.Name {
				return nil, fmt.Errorf("%w: %s cannot send visitors to itself", ErrBadName, d.Name)
			}
			j := indexOf(out, to)
			if j < 0 {
				return nil, fmt.Errorf("%w: %s can send visitors only to another domain of this environment, and %s is not one", ErrBadName, d.Name, to)
			}
			if out[j].RedirectTo != "" {
				return nil, fmt.Errorf("%w: %s sends visitors to %s, which sends them on again; point it at the last one", ErrBadName, d.Name, to)
			}
			out[i].RedirectTo = to
		case d.Service == "":
			return nil, fmt.Errorf("%w: %s leads nowhere: pick a web service", ErrBadName, d.Name)
		default:
			ok := false
			for _, s := range services {
				ok = ok || s == d.Service
			}
			if !ok {
				return nil, fmt.Errorf("%w: %s leads to %q, which is not a web service of this environment", ErrBadName, d.Name, d.Service)
			}
		}
		if d.Auth != nil && d.RedirectTo != "" {
			return nil, fmt.Errorf("%w: %s sends visitors on: put the password on %s", ErrBadName, d.Name, d.RedirectTo)
		}
		if d.Auth != nil {
			if err := d.Auth.check(); err != nil {
				return nil, fmt.Errorf("password of %s: %w", d.Name, err)
			}
		}
	}
	return out, nil
}

func indexOf(ds []Domain, name string) int {
	for i, d := range ds {
		if d.Name == name {
			return i
		}
	}
	return -1
}

// Password is the password in front of a site, as the site file holds it:
// a user name and a bcrypt hash. The password itself is never kept.
type Password struct {
	User string `json:"user"`
	Hash string `json:"hash"`
}

var (
	userPattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,31}$`)
	hashPattern = regexp.MustCompile(`^\$2[aby]\$(1[0-4]|0[4-9])\$[./A-Za-z0-9]{53}$`)
)

// PasswordCost is bcrypt's cost for the password in front of a site. Caddy
// checks it on every request, so it is lower than bcrypt's usual 14.
const PasswordCost = 11

// Password limits. bcrypt reads at most 72 bytes.
const (
	MinPassword = 8
	MaxPassword = 72
)

// CheckUser checks the user name of a site's password.
func CheckUser(user string) error {
	if !userPattern.MatchString(user) {
		return fmt.Errorf("%w: a user name is 1 to 32 letters, digits, \".\", \"_\" or \"-\", starting with a letter or digit", ErrBadName)
	}
	if strings.EqualFold(user, "import") {
		// Caddy would read the line as its import directive.
		return fmt.Errorf("%w: the user name %q is a word of Caddy's; take another", ErrBadName, user)
	}
	return nil
}

// NewPassword checks user and password and returns the hash for the site
// file. The password is never written anywhere.
func NewPassword(user, password string) (Password, error) {
	if err := CheckUser(user); err != nil {
		return Password{}, err
	}
	if len(password) < MinPassword || len(password) > MaxPassword {
		return Password{}, fmt.Errorf("%w: a password is %d to %d bytes long", ErrBadName, MinPassword, MaxPassword)
	}
	if !utf8.ValidString(password) || strings.IndexFunc(password, func(r rune) bool { return r < 0x20 || r == 0x7f }) >= 0 {
		return Password{}, fmt.Errorf("%w: a password has no control characters or line breaks", ErrBadName)
	}
	h, err := bcrypt.GenerateFromPassword([]byte(password), PasswordCost)
	if err != nil {
		return Password{}, err
	}
	return Password{User: user, Hash: string(h)}, nil
}

func (p Password) check() error {
	if err := CheckUser(p.User); err != nil {
		return err
	}
	if !hashPattern.MatchString(p.Hash) {
		return fmt.Errorf("%w: the stored password is not a bcrypt hash", ErrBadName)
	}
	return nil
}

var upstreamPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.-]{0,127}:([1-9][0-9]{0,4})$`)

// checkUpstream checks "<container>:<port>" on the environment's network.
func checkUpstream(u string) error {
	m := upstreamPattern.FindStringSubmatch(u)
	if m == nil || len(m[1]) == 5 && m[1] > "65535" {
		return fmt.Errorf("%w: %q is not <container>:<port>", ErrBadName, u)
	}
	return nil
}
