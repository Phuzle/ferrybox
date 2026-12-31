package apps

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"
)

// Login is a user's login at an image registry. It prints without its
// password, so that no log line can show one.
type Login struct {
	Username string `json:"username"`
	Password string `json:"-"`
}

// String and GoString leave the password out.
func (l Login) String() string   { return "login of " + l.Username }
func (l Login) GoString() string { return l.String() }

func (l Login) pair() string {
	return base64.StdEncoding.EncodeToString([]byte(l.Username + ":" + l.Password))
}

// Basic is the Authorization header for l.
func (l Login) Basic() string { return "Basic " + l.pair() }

// ErrNeedsLogin is a private image that ferrybox has no login for, or one
// whose login does not open it. NeedsLoginError says which registry.
var ErrNeedsLogin = errors.New("this image needs a login")

// NeedsLoginError is ErrNeedsLogin with its registry. Refused: there is a
// login, and the registry did not take it for this image.
type NeedsLoginError struct {
	Registry, Image string
	Refused         bool
}

func (e *NeedsLoginError) Error() string {
	if e.Refused {
		return fmt.Sprintf("the login for %s does not open the image %s: its token has ended, or can't read this package", e.Registry, e.Image)
	}
	return fmt.Sprintf("the image %s needs a login for %s", e.Image, e.Registry)
}

func (e *NeedsLoginError) Is(target error) bool { return target == ErrNeedsLogin }

var registryPattern = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?(:[0-9]{1,5})?$`)

// NormalRegistry gives a registry's name as images name it (ghcr.io,
// registry.example.com:5000), from what a person types: capitals, https://
// and a slash at the end go, and Docker Hub's names are docker.io.
func NormalRegistry(s string) (string, error) {
	n := strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(strings.TrimSpace(s)), "https://"), "/")
	switch n {
	case "docker.io", "index.docker.io", "registry-1.docker.io", "hub.docker.com", "index.docker.io/v1":
		return "docker.io", nil
	}
	if !registryPattern.MatchString(n) || strings.Contains(n, "..") || n != "localhost" && !strings.ContainsAny(n, ".:") {
		return "", fmt.Errorf("%q is not a registry: type its name, such as ghcr.io", s)
	}
	return n, nil
}

// CheckLogin asks registry whether it takes l: nil when it does, ErrNeedsLogin
// when it refuses it. It reads no image.
func (r *Registry) CheckLogin(ctx context.Context, registry string, l Login) error {
	s := &registrySession{r: r, registry: registry, base: r.base(registry)}
	ask := func() (*http.Response, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base+"/v2/", nil)
		if err != nil {
			return nil, err
		}
		if s.auth != "" {
			req.Header.Set("Authorization", s.auth)
		}
		resp, err := r.client().Do(req)
		if err == nil {
			resp.Body.Close()
		}
		return resp, err
	}
	for try := 0; ; try++ {
		resp, err := ask()
		switch {
		case err != nil:
			return err
		case resp.StatusCode == http.StatusOK:
			return nil
		case resp.StatusCode != http.StatusUnauthorized && resp.StatusCode != http.StatusForbidden:
			return fmt.Errorf("%s answered %s: is it a registry?", registry, resp.Status)
		case try > 0:
			return ErrNeedsLogin
		}
		s.challenge = resp.Header.Get("WWW-Authenticate")
		if err := s.token(ctx, &l); err != nil {
			return err
		}
	}
}

// Forget drops what was read of images, after a login changed: what one
// opened must not stay open without it, nor the other way round.
func (r *Registry) Forget() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cache = nil
}

// dockerLogins gives docker's config file, on one line, with the logins the
// images need: those of registries of which an image could not be read
// without one (or can't be read now). nil when none is needed.
func (r *Registry) dockerLogins(ctx context.Context, images []ImagePin) ([]byte, error) {
	if r == nil || r.Logins == nil {
		return nil, nil
	}
	type auth struct {
		Auth string `json:"auth"`
	}
	auths := map[string]auth{}
	for _, p := range images {
		registry, _, _, _, err := ParseRef(p.Ref)
		if err != nil {
			return nil, err
		}
		registry = strings.ToLower(registry)
		key := registry
		if registry == "docker.io" {
			key = "https://index.docker.io/v1/" // docker's own name for it
		}
		if _, ok := auths[key]; ok {
			continue
		}
		if info, err := r.Inspect(ctx, p.Ref); err == nil && !info.Login {
			continue
		}
		l, ok, err := r.Logins(ctx, registry)
		if err != nil {
			return nil, fmt.Errorf("the login for %s could not be read: %w", registry, err)
		}
		if ok {
			auths[key] = auth{l.pair()}
		}
	}
	if len(auths) == 0 {
		return nil, nil
	}
	return json.Marshal(map[string]any{"auths": auths})
}
