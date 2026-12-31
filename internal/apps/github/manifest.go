package github

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"regexp"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// Making the App. The page asks for a manifest and posts it to GitHub, where
// the user says yes. GitHub sends the browser back to the dashboard with a
// code; the same page gives ferrybox the code, which GitHub changes for the
// App's key, once.
//
// The state ties the way back to the page that began: it is random, counts
// for an hour, is spent by the first try, right or wrong, and is good only
// together with a second random word (key) that the page keeps in its own
// tab and GitHub never sees. So a link made by someone else, with a code of
// an App of theirs, gives ferrybox nothing.

const (
	beginFor  = time.Hour
	mostBegun = 4
)

type begun struct {
	state, key [32]byte // hashes
	until      time.Time
}

func random() string {
	b := make([]byte, 32)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// permissions is all the App may do. metadata: read comes with any other.
var permissions = map[string]string{"contents": "read", "statuses": "write", "metadata": "read"}

type manifest struct {
	Name        string            `json:"name"`
	URL         string            `json:"url"`
	Hook        hook              `json:"hook_attributes"`
	RedirectURL string            `json:"redirect_url"`
	SetupURL    string            `json:"setup_url"`
	Public      bool              `json:"public"`
	Permissions map[string]string `json:"default_permissions"`
	Events      []string          `json:"default_events"`
}

type hook struct {
	URL    string `json:"url"` // GitHub asks for one, also when it is off
	Active bool   `json:"active"`
}

const homepage = "https://github.com/Phuzle/ferrybox"

func manifestFor(origin string) manifest {
	b := make([]byte, 3)
	_, _ = rand.Read(b)
	return manifest{
		Name: "ferrybox-" + hex.EncodeToString(b), // a name is one App's in all of GitHub
		URL:  homepage, Hook: hook{URL: homepage}, RedirectURL: origin + "/apps/code", SetupURL: origin + "/apps/code",
		Permissions: permissions, Events: []string{},
	}
}

// pageOrigin is the dashboard's address as the page that asks has it. The
// browser writes Origin itself, and it has to be the address asked.
func pageOrigin(r *http.Request) (string, error) {
	o := r.Header.Get("Origin")
	u, err := url.Parse(o)
	if err != nil || u.Host == "" || u.Host != r.Host || u.Scheme != "http" && u.Scheme != "https" || o != u.Scheme+"://"+u.Host {
		return "", errors.New("the GitHub App is made from the dashboard, in a browser")
	}
	return o, nil
}

func (s *Service) begin(w http.ResponseWriter, r *http.Request) {
	if !s.unlocked(w, r) {
		return
	}
	var body struct {
		Org string `json:"org"`
	}
	if !readBody(w, r, &body) {
		return
	}
	origin, err := pageOrigin(r)
	if err != nil {
		apps.WriteError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	action := "https://github.com/settings/apps/new"
	if body.Org != "" {
		if !login.MatchString(body.Org) {
			apps.WriteError(w, http.StatusBadRequest, "bad_request", "that is no name of an organization on GitHub")
			return
		}
		action = "https://github.com/organizations/" + body.Org + "/settings/apps/new"
	}
	if !s.none(w, r) {
		return
	}
	m, err := json.Marshal(manifestFor(origin))
	if err != nil {
		apps.WriteError(w, http.StatusInternalServerError, "", err.Error())
		return
	}
	state, key := random(), random()
	b := begun{state: sha256.Sum256([]byte(state)), key: sha256.Sum256([]byte(key)), until: s.now().Add(beginFor)}
	s.mu.Lock()
	s.begun = append(s.begun, b)
	if n := len(s.begun); n > mostBegun {
		s.begun = s.begun[n-mostBegun:]
	}
	s.mu.Unlock()
	apps.WriteJSON(w, http.StatusOK, struct {
		Action   string    `json:"action"`
		Manifest string    `json:"manifest"`
		State    string    `json:"state"`
		Key      string    `json:"key"`
		Expires  time.Time `json:"expires"`
	}{action + "?state=" + state, string(m), state, key, b.until})
}

// none answers 409 when there is an App already.
func (s *Service) none(w http.ResponseWriter, r *http.Request) bool {
	_, err := s.app(r.Context())
	switch {
	case errors.Is(err, errNoApp):
		return true
	case err != nil:
		apps.WriteError(w, http.StatusInternalServerError, "", err.Error())
	default:
		apps.WriteError(w, http.StatusConflict, "exists", "ferrybox has a GitHub App already. Remove it here first to make another.")
	}
	return false
}

// take spends state: it is gone whether key is right or not.
func (s *Service) take(state, key string) bool {
	hs, hk := sha256.Sum256([]byte(state)), sha256.Sum256([]byte(key))
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, b := range s.begun {
		if subtle.ConstantTimeCompare(b.state[:], hs[:]) == 1 {
			s.begun = append(s.begun[:i:i], s.begun[i+1:]...)
			return subtle.ConstantTimeCompare(b.key[:], hk[:]) == 1 && s.now().Before(b.until)
		}
	}
	return false
}

var manifestCode = regexp.MustCompile(`^[A-Za-z0-9_-]{1,200}$`)

func (s *Service) callback(w http.ResponseWriter, r *http.Request) {
	if !s.unlocked(w, r) {
		return // nothing is spent: the page asks for the password, then again
	}
	var body struct {
		Code  string `json:"code"`
		State string `json:"state"`
		Key   string `json:"key"`
	}
	if !readBody(w, r, &body) {
		return
	}
	if !s.take(body.State, body.Key) {
		apps.WriteError(w, http.StatusBadRequest, "state", "This way back from GitHub is not from this page, or it is used or more than an hour old. Nothing was saved: begin again, and delete the App on GitHub if one was made.")
		return
	}
	if !manifestCode.MatchString(body.Code) {
		apps.WriteError(w, http.StatusBadRequest, "bad_request", "GitHub's code makes no sense")
		return
	}
	s.saving.Lock()
	defer s.saving.Unlock()
	if !s.none(w, r) {
		return
	}
	// Only what is used is read: GitHub also sends a client secret and a
	// webhook secret, and those are not kept.
	var x struct {
		ID    int64  `json:"id"`
		Slug  string `json:"slug"`
		Name  string `json:"name"`
		Owner struct {
			Login string `json:"login"`
			Type  string `json:"type"`
		} `json:"owner"`
		PEM         string            `json:"pem"`
		Permissions map[string]string `json:"permissions"`
		Events      []string          `json:"events"`
	}
	if err := s.ask(r.Context(), "POST", "/app-manifests/"+body.Code+"/conversions", "", nil, &x); err != nil {
		apps.WriteError(w, http.StatusBadGateway, "no_answer", err.Error())
		return
	}
	a := app{ID: x.ID, Slug: x.Slug, Name: x.Name, Owner: x.Owner.Login, Org: x.Owner.Type == "Organization"}
	pem := []byte(x.PEM)
	defer store.Wipe(pem)
	if _, err := parseKey(pem); err != nil || a.ID <= 0 || !slug.MatchString(a.Slug) || !login.MatchString(a.Owner) || a.Name == "" || len(a.Name) > 100 {
		apps.WriteError(w, http.StatusBadGateway, "no_answer", "GitHub's answer makes no sense. Nothing was saved.")
		return
	}
	if !maps.Equal(x.Permissions, permissions) || len(x.Events) != 0 {
		apps.WriteError(w, http.StatusBadGateway, "permissions", fmt.Sprintf("The App on GitHub may do something else than what ferrybox asked for, so ferrybox did not keep it. Delete it there: %s", a.settings()))
		return
	}
	if err := s.save(r.Context(), a, pem); err != nil {
		apps.WriteError(w, http.StatusInternalServerError, "", err.Error())
		return
	}
	s.get(w, r)
}
