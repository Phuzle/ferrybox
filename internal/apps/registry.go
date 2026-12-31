package apps

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Registry reads images' manifests from their registries over HTTPS, with
// the anonymous token a registry gives for public images. It never pulls a
// layer. A login goes to a registry only when it was saved for that registry
// and the image can't be read without one; else a private image ends in
// ErrNeedsLogin.
type Registry struct {
	// HTTP is the client; nil is one with a 30 s timeout.
	HTTP *http.Client
	// Base maps a registry's name to its address, for tests ("" is
	// https://<name>, and registry-1.docker.io for Docker Hub).
	Base map[string]string
	// Logins gives the login saved for a registry (NormalRegistry's name);
	// nil: there are none.
	Logins func(ctx context.Context, registry string) (Login, bool, error)

	mu    sync.Mutex
	cache map[string]cached
}

type cached struct {
	info ImageInfo
	at   time.Time
}

// ImageInfo is what a registry says of an image.
type ImageInfo struct {
	// Ref is the image as written; Digest the digest to pin: the index's
	// when the image has one, so any processor finds its own.
	Ref    string
	Digest string
	// Login: it could be read only with the login of its registry.
	Login bool
	// Platforms are the processors it is made for, with what the image of
	// each needs and says.
	Platforms map[Platform]PlatformInfo
}

// PlatformInfo is the image for one processor.
type PlatformInfo struct {
	// Size is the layers' size, packed.
	Size int64
	// Ports it says it listens on (EXPOSE), Volumes its VOLUME folders,
	// Health whether it has a HEALTHCHECK.
	Ports   []int
	Volumes []string
	Health  bool
}

// ErrNoImage is an image or tag the registry does not have.
var ErrNoImage = errors.New("the registry has no such image")

var refPattern = regexp.MustCompile(`^(?:([a-zA-Z0-9.-]+(?::[0-9]{1,5})?)/)?([a-z0-9]+(?:[._-]+[a-z0-9]+)*(?:/[a-z0-9]+(?:[._-]+[a-z0-9]+)*)*)(?::([A-Za-z0-9_][A-Za-z0-9_.-]{0,127}))?(?:@(sha256:[0-9a-f]{64}))?$`)

// ParseRef splits an image reference: registry (docker.io when none),
// repository (library/x for a Docker Hub name with no slash), tag (latest
// when none and no digest) and digest.
func ParseRef(ref string) (registry, repo, tag, digest string, err error) {
	m := refPattern.FindStringSubmatch(ref)
	if m == nil || len(ref) > 255 {
		return "", "", "", "", fmt.Errorf("%q is not an image name", ref)
	}
	registry, repo, tag, digest = m[1], m[2], m[3], m[4]
	if registry != "" && !strings.ContainsAny(registry, ".:") && registry != "localhost" {
		// "example/shop": the first part is a Docker Hub user, not a registry.
		repo, registry = registry+"/"+repo, ""
	}
	if registry == "" || registry == "index.docker.io" {
		registry = "docker.io"
		if !strings.Contains(repo, "/") {
			repo = "library/" + repo
		}
	}
	if tag == "" && digest == "" {
		tag = "latest"
	}
	return registry, repo, tag, digest, nil
}

const (
	mediaIndex      = "application/vnd.oci.image.index.v1+json"
	mediaList       = "application/vnd.docker.distribution.manifest.list.v2+json"
	mediaManifest   = "application/vnd.oci.image.manifest.v1+json"
	mediaManifestV2 = "application/vnd.docker.distribution.manifest.v2+json"
	maxManifest     = 4 << 20
)

type manifest struct {
	MediaType string `json:"mediaType"`
	Manifests []struct {
		MediaType string `json:"mediaType"`
		Digest    string `json:"digest"`
		Platform  struct {
			OS           string `json:"os"`
			Architecture string `json:"architecture"`
			Variant      string `json:"variant"`
		} `json:"platform"`
	} `json:"manifests"`
	Config struct {
		Digest string `json:"digest"`
		Size   int64  `json:"size"`
	} `json:"config"`
	Layers []struct {
		Size int64 `json:"size"`
	} `json:"layers"`
}

type imageConfig struct {
	Architecture string `json:"architecture"`
	OS           string `json:"os"`
	Config       struct {
		ExposedPorts map[string]struct{} `json:"ExposedPorts"`
		Volumes      map[string]struct{} `json:"Volumes"`
		Healthcheck  *struct {
			Test []string `json:"Test"`
		} `json:"Healthcheck"`
	} `json:"config"`
}

// Inspect reads an image's manifest (and, per processor, its config). A
// result is kept for 5 minutes.
func (r *Registry) Inspect(ctx context.Context, ref string) (ImageInfo, error) {
	r.mu.Lock()
	if c, ok := r.cache[ref]; ok && time.Since(c.at) < 5*time.Minute {
		r.mu.Unlock()
		return c.info, nil
	}
	r.mu.Unlock()
	registry, repo, tag, digest, err := ParseRef(ref)
	if err != nil {
		return ImageInfo{}, err
	}
	s := &registrySession{r: r, image: ref, registry: strings.ToLower(registry), base: r.base(registry), repo: repo}
	m, d, err := s.manifest(ctx, cmpStr(digest, tag))
	if err != nil {
		return ImageInfo{}, fmt.Errorf("%s: %w", ref, err)
	}
	if digest != "" && d != digest {
		return ImageInfo{}, fmt.Errorf("%s: the registry gave %s", ref, d)
	}
	info := ImageInfo{Ref: ref, Digest: d, Platforms: map[Platform]PlatformInfo{}}
	switch m.MediaType {
	case mediaIndex, mediaList, "":
		if len(m.Manifests) > 0 {
			for _, p := range m.Manifests {
				pl := Platform(p.Platform.OS + "/" + p.Platform.Architecture)
				if (pl != AMD64 && pl != ARM64) || p.Platform.Variant != "" && p.Platform.Variant != "v8" {
					continue
				}
				sub, _, err := s.manifest(ctx, p.Digest)
				if err != nil {
					return ImageInfo{}, fmt.Errorf("%s for %s: %w", ref, pl, err)
				}
				pi, _, err := s.platform(ctx, sub)
				if err != nil {
					return ImageInfo{}, fmt.Errorf("%s for %s: %w", ref, pl, err)
				}
				info.Platforms[pl] = pi
			}
			break
		}
		fallthrough
	default:
		pi, pl, err := s.platform(ctx, m)
		if err != nil {
			return ImageInfo{}, fmt.Errorf("%s: %w", ref, err)
		}
		info.Platforms[pl] = pi
	}
	if len(info.Platforms) == 0 {
		return ImageInfo{}, fmt.Errorf("%s is made for no processor ferrybox knows (linux/amd64, linux/arm64)", ref)
	}
	info.Login = s.login != nil
	r.mu.Lock()
	if r.cache == nil {
		r.cache = map[string]cached{}
	}
	r.cache[ref] = cached{info, time.Now()}
	r.mu.Unlock()
	return info, nil
}

func (r *Registry) base(registry string) string {
	if b := r.Base[registry]; b != "" {
		return strings.TrimRight(b, "/")
	}
	if registry == "docker.io" {
		return "https://registry-1.docker.io"
	}
	return "https://" + registry
}

func (r *Registry) client() *http.Client {
	c := &http.Client{Timeout: 30 * time.Second}
	if r.HTTP != nil {
		cp := *r.HTTP
		c = &cp
	}
	c.CheckRedirect = noDowngrade
	return c
}

// noDowngrade follows a registry's redirects (blobs often move to a CDN)
// only to https, or to http when the registry itself was asked over http (a
// registry at home set so in Base). At most 10. What signs in to the registry
// never goes along to another address (another port is another one too).
func noDowngrade(req *http.Request, via []*http.Request) error {
	if len(via) >= 10 {
		return errors.New("the registry sent more than 10 redirects")
	}
	if req.URL.Scheme != "https" && (req.URL.Scheme != "http" || via[0].URL.Scheme != "http") {
		return fmt.Errorf("the registry sent ferrybox to %s://%s, which is not https", req.URL.Scheme, req.URL.Host)
	}
	if req.URL.Host != via[0].URL.Host {
		req.Header.Del("Authorization")
	}
	return nil
}

type registrySession struct {
	r        *Registry
	image    string // as written, for errors
	registry string
	base     string
	repo     string
	// auth is the Authorization header: a token, or the login itself where
	// the registry takes it so (Basic). challenge is how the registry asked.
	auth, challenge string
	// login is the registry's login, once it was needed.
	login *Login
}

func (s *registrySession) get(ctx context.Context, path string, accept ...string) (*http.Response, []byte, error) {
	for try := 0; ; try++ {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, s.base+path, nil)
		if err != nil {
			return nil, nil, err
		}
		if len(accept) > 0 {
			req.Header.Set("Accept", strings.Join(accept, ", "))
		}
		if s.auth != "" {
			req.Header.Set("Authorization", s.auth)
		}
		resp, err := s.r.client().Do(req)
		if err != nil {
			return nil, nil, err
		}
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxManifest+1))
		resp.Body.Close()
		if err != nil {
			return nil, nil, err
		}
		if len(body) > maxManifest {
			return nil, nil, errors.New("the registry's answer is too long")
		}
		switch {
		case resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden:
			if err := s.signIn(ctx, resp.Header.Get("WWW-Authenticate"), try); err != nil {
				return nil, nil, err
			}
			continue
		case resp.StatusCode == http.StatusNotFound:
			return nil, nil, ErrNoImage
		case resp.StatusCode != http.StatusOK:
			return nil, nil, fmt.Errorf("the registry answered %s", resp.Status)
		}
		return resp, body, nil
	}
}

var authParam = regexp.MustCompile(`([a-zA-Z]+)="([^"]*)"`)

func (s *registrySession) needsLogin(refused bool) error {
	return &NeedsLoginError{Registry: s.registry, Image: s.image, Refused: refused}
}

// signIn answers a registry that refused a request: first with the anonymous
// token it gives for a public image, then, when that is refused too, with the
// login saved for it.
func (s *registrySession) signIn(ctx context.Context, challenge string, try int) error {
	if challenge != "" {
		s.challenge = challenge
	}
	if try == 0 && s.auth == "" {
		if err := s.token(ctx, nil); err == nil || !errors.Is(err, ErrNeedsLogin) {
			return err
		}
	}
	if s.login != nil {
		return s.needsLogin(true)
	}
	if s.r.Logins == nil {
		return s.needsLogin(false)
	}
	l, ok, err := s.r.Logins(ctx, s.registry)
	if err != nil {
		return fmt.Errorf("the login for %s could not be read: %w", s.registry, err)
	}
	if !ok {
		return s.needsLogin(false)
	}
	s.login = &l
	if err := s.token(ctx, &l); errors.Is(err, ErrNeedsLogin) {
		return s.needsLogin(true)
	} else {
		return err
	}
}

// token sets auth for the way the registry asked: a bearer token, for l or
// (nil) anonymous, or l itself where it asks for a password (Basic).
func (s *registrySession) token(ctx context.Context, l *Login) error {
	scheme, rest, _ := strings.Cut(s.challenge, " ")
	if strings.EqualFold(scheme, "Basic") && l != nil {
		s.auth = l.Basic()
		return nil
	}
	if !strings.EqualFold(scheme, "Bearer") {
		return ErrNeedsLogin
	}
	params := map[string]string{}
	for _, m := range authParam.FindAllStringSubmatch(rest, -1) {
		params[strings.ToLower(m[1])] = m[2]
	}
	realm, err := url.Parse(params["realm"])
	if err != nil || realm.Host == "" || realm.Scheme != "https" && !strings.HasPrefix(s.base, "http://") {
		return ErrNeedsLogin
	}
	q := realm.Query()
	if v := params["service"]; v != "" {
		q.Set("service", v)
	}
	if s.repo != "" {
		q.Set("scope", "repository:"+s.repo+":pull")
	}
	realm.RawQuery = q.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, realm.String(), nil)
	if err != nil {
		return err
	}
	if l != nil {
		req.Header.Set("Authorization", l.Basic())
	}
	resp, err := s.r.client().Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode >= 500 || resp.StatusCode == http.StatusTooManyRequests {
		return fmt.Errorf("the registry answered %s", resp.Status)
	}
	if resp.StatusCode != http.StatusOK {
		return ErrNeedsLogin
	}
	var t struct {
		Token       string `json:"token"`
		AccessToken string `json:"access_token"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&t); err != nil {
		return fmt.Errorf("the registry's token makes no sense: %w", err)
	}
	tok := cmpStr(t.Token, t.AccessToken)
	if tok == "" {
		return ErrNeedsLogin
	}
	s.auth = "Bearer " + tok
	return nil
}

// manifest gets a manifest by tag or digest, and its digest (checked against
// the content when asked by digest).
func (s *registrySession) manifest(ctx context.Context, ref string) (manifest, string, error) {
	resp, body, err := s.get(ctx, "/v2/"+s.repo+"/manifests/"+ref, mediaIndex, mediaList, mediaManifest, mediaManifestV2)
	if err != nil {
		return manifest{}, "", err
	}
	sum := sha256.Sum256(body)
	digest := "sha256:" + hex.EncodeToString(sum[:])
	if h := resp.Header.Get("Docker-Content-Digest"); h != "" && h != digest {
		return manifest{}, "", fmt.Errorf("the registry's digest %s is not that of what it sent", h)
	}
	if strings.HasPrefix(ref, "sha256:") && ref != digest {
		return manifest{}, "", fmt.Errorf("the registry sent something else than %s", ref)
	}
	var m manifest
	if err := json.Unmarshal(body, &m); err != nil {
		return manifest{}, "", fmt.Errorf("the manifest makes no sense: %w", err)
	}
	if m.MediaType == "" {
		m.MediaType = resp.Header.Get("Content-Type")
	}
	return m, digest, nil
}

func (s *registrySession) platform(ctx context.Context, m manifest) (PlatformInfo, Platform, error) {
	var pi PlatformInfo
	for _, l := range m.Layers {
		pi.Size += l.Size
	}
	if !strings.HasPrefix(m.Config.Digest, "sha256:") {
		return pi, "", errors.New("the manifest names no config")
	}
	_, body, err := s.get(ctx, "/v2/"+s.repo+"/blobs/"+m.Config.Digest)
	if err != nil {
		return pi, "", err
	}
	if sum := sha256.Sum256(body); "sha256:"+hex.EncodeToString(sum[:]) != m.Config.Digest {
		return pi, "", errors.New("the image's config is not what its manifest says")
	}
	var c imageConfig
	if err := json.Unmarshal(body, &c); err != nil {
		return pi, "", fmt.Errorf("the image's config makes no sense: %w", err)
	}
	for p := range c.Config.ExposedPorts {
		n, proto, _ := strings.Cut(p, "/")
		if port, err := strconv.Atoi(n); err == nil && (proto == "" || proto == "tcp") {
			pi.Ports = append(pi.Ports, port)
		}
	}
	slices.Sort(pi.Ports)
	for v := range c.Config.Volumes {
		pi.Volumes = append(pi.Volumes, v)
	}
	slices.Sort(pi.Volumes)
	pi.Health = c.Config.Healthcheck != nil && len(c.Config.Healthcheck.Test) > 0 && c.Config.Healthcheck.Test[0] != "NONE"
	return pi, Platform(c.OS + "/" + c.Architecture), nil
}
