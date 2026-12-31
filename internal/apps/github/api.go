package github

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps/code"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// apiError is an answer of GitHub that is no yes.
type apiError struct {
	status int
	msg    string
}

func (e *apiError) Error() string { return e.msg }

func notFound(err error) bool {
	var e *apiError
	return errors.As(err, &e) && e.status == http.StatusNotFound
}

// answer is a body GitHub gave with an ETag: asked again with it, an answer
// that did not change costs none of the App's requests.
type answer struct {
	etag string
	body []byte
}

const maxAnswer = 16 << 20

// do asks GitHub's API. A redirect is never followed: a repo with a new name
// is another repo until the user picks it.
func (s *Service) do(ctx context.Context, method, path, bearer, etag string, in any) (status int, body []byte, tag string, err error) {
	var send io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return 0, nil, "", err
		}
		send = bytes.NewReader(b)
	}
	base := s.API
	if base == "" {
		base = "https://api.github.com"
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	r, err := http.NewRequestWithContext(ctx, method, base+path, send)
	if err != nil {
		return 0, nil, "", errors.New("GitHub can't be asked that")
	}
	r.Header.Set("Accept", "application/vnd.github+json")
	r.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	r.Header.Set("User-Agent", "ferrybox")
	if bearer != "" {
		r.Header.Set("Authorization", "Bearer "+bearer)
	}
	if etag != "" {
		r.Header.Set("If-None-Match", etag)
	}
	c := http.Client{}
	if s.HTTP != nil {
		c = *s.HTTP
	}
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	res, err := c.Do(r)
	if err != nil {
		return 0, nil, "", errors.New("GitHub does not answer")
	}
	defer res.Body.Close()
	body, err = io.ReadAll(io.LimitReader(res.Body, maxAnswer+1))
	if err != nil || len(body) > maxAnswer {
		return 0, nil, "", errors.New("GitHub's answer could not be read")
	}
	return res.StatusCode, body, res.Header.Get("ETag"), nil
}

// ask is do for an answer in JSON. The errors never repeat what was sent.
func (s *Service) ask(ctx context.Context, method, path, bearer string, in, out any) error {
	status, body, _, err := s.do(ctx, method, path, bearer, "", in)
	if err != nil {
		return err
	}
	return read(status, body, out)
}

// askAgain is ask for a GET that is asked often.
func (s *Service) askAgain(ctx context.Context, path, bearer string, out any) error {
	s.mu.Lock()
	had := s.asked[path]
	s.mu.Unlock()
	status, body, tag, err := s.do(ctx, http.MethodGet, path, bearer, had.etag, nil)
	if err != nil {
		return err
	}
	if status == http.StatusNotModified && had.etag != "" {
		return read(http.StatusOK, had.body, out)
	}
	s.mu.Lock()
	if status == http.StatusOK && tag != "" {
		s.asked[path] = answer{tag, body}
	} else {
		delete(s.asked, path)
	}
	s.mu.Unlock()
	return read(status, body, out)
}

func read(status int, body []byte, out any) error {
	switch {
	case status == http.StatusOK || status == http.StatusCreated:
		if out == nil {
			return nil
		}
		if err := json.Unmarshal(body, out); err != nil {
			return errors.New("GitHub's answer makes no sense")
		}
		return nil
	case status >= 300 && status < 400:
		return &apiError{status, "the repo has another name now: pick it again"}
	case status == http.StatusUnauthorized:
		return &apiError{status, "GitHub does not take the App's key: was the App deleted there? Remove it here and make a new one"}
	case status == http.StatusNotFound:
		return &apiError{status, "GitHub does not know it, or the App may not read it: give the App the repo"}
	case status == http.StatusForbidden || status == http.StatusTooManyRequests:
		return &apiError{status, "GitHub refused: the App may not do it, or it asked too often"}
	}
	return &apiError{status, fmt.Sprintf("GitHub answered with an error (%d)", status)}
}

// ---- Tokens

func parseKey(b []byte) (*rsa.PrivateKey, error) {
	p, _ := pem.Decode(b)
	if p == nil {
		return nil, errors.New("the key makes no sense")
	}
	if k, err := x509.ParsePKCS1PrivateKey(p.Bytes); err == nil {
		return k, nil
	}
	k, err := x509.ParsePKCS8PrivateKey(p.Bytes)
	if err != nil {
		return nil, errors.New("the key makes no sense")
	}
	if r, ok := k.(*rsa.PrivateKey); ok {
		return r, nil
	}
	return nil, errors.New("the key is no RSA key")
}

// jwt says to GitHub that this is the App, for nine minutes.
func (s *Service) jwt(ctx context.Context, a app) (string, error) {
	b, err := s.key(ctx)
	if err != nil {
		return "", err
	}
	defer store.Wipe(b)
	key, err := parseKey(b)
	if err != nil {
		return "", err
	}
	now := s.now()
	claims, _ := json.Marshal(map[string]any{"iss": fmt.Sprint(a.ID), "iat": now.Add(-time.Minute).Unix(), "exp": now.Add(9 * time.Minute).Unix()})
	enc := base64.RawURLEncoding
	text := enc.EncodeToString([]byte(`{"alg":"RS256","typ":"JWT"}`)) + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(text))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", errors.New("the App's key could not sign")
	}
	return text + "." + enc.EncodeToString(sig), nil
}

type granted struct {
	token string
	until time.Time
}

type installation struct {
	ID      int64 `json:"id"`
	Account struct {
		Login string `json:"login"`
	} `json:"account"`
	Selection string  `json:"repository_selection"`
	Suspended *string `json:"suspended_at"`
}

func (s *Service) installations(ctx context.Context, a app) ([]installation, error) {
	jwt, err := s.jwt(ctx, a)
	if err != nil {
		return nil, err
	}
	var list []installation
	if err := s.ask(ctx, http.MethodGet, "/app/installations?per_page=100", jwt, nil, &list); err != nil {
		return nil, err
	}
	out := list[:0]
	for _, x := range list {
		if x.ID > 0 && x.Suspended == nil && login.MatchString(x.Account.Login) {
			out = append(out, x)
		}
	}
	return out, nil
}

// token gives a token of installation id that may do one thing (what, such
// as contents: read) in one repo; repo "" is every repo it was given.
func (s *Service) token(ctx context.Context, a app, id int64, repo, what, how string) (string, error) {
	key := fmt.Sprintf("%d %s %s:%s", id, strings.ToLower(repo), what, how)
	s.mu.Lock()
	g := s.given[key]
	s.mu.Unlock()
	if s.now().Add(5 * time.Minute).Before(g.until) {
		return g.token, nil
	}
	jwt, err := s.jwt(ctx, a)
	if err != nil {
		return "", err
	}
	want := map[string]string{what: how}
	in := map[string]any{"permissions": want}
	if repo != "" {
		_, name, _ := strings.Cut(repo, "/")
		in["repositories"] = []string{name}
	}
	var out struct {
		Token        string            `json:"token"`
		Expires      time.Time         `json:"expires_at"`
		Permissions  map[string]string `json:"permissions"`
		Repositories []struct {
			FullName string `json:"full_name"`
		} `json:"repositories"`
	}
	if err := s.ask(ctx, http.MethodPost, fmt.Sprintf("/app/installations/%d/access_tokens", id), jwt, in, &out); err != nil {
		return "", err
	}
	delete(out.Permissions, "metadata") // comes with every other
	delete(want, "metadata")
	if out.Token == "" || !maps.Equal(out.Permissions, want) || repo != "" && (len(out.Repositories) != 1 || !strings.EqualFold(out.Repositories[0].FullName, repo)) {
		return "", errors.New("GitHub gave a token for something else than what was asked: it is not used")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, g := range s.given {
		if g.until.Before(s.now()) {
			delete(s.given, k)
		}
	}
	s.given[key] = granted{out.Token, out.Expires}
	return out.Token, nil
}

// ---- Repos

type ghRepo struct {
	FullName string `json:"full_name"`
	Branch   string `json:"default_branch"`
	Private  bool   `json:"private"`
	Fork     bool   `json:"fork"`
	Archived bool   `json:"archived"`
}

// repo gives a token for one thing in repo, after a look at the repo: a fork
// is refused, each time.
func (s *Service) repo(ctx context.Context, repo, what, how string) (string, ghRepo, error) {
	if err := code.CheckRepo(repo); err != nil {
		return "", ghRepo{}, err
	}
	a, err := s.app(ctx)
	if err != nil {
		return "", ghRepo{}, err
	}
	jwt, err := s.jwt(ctx, a)
	if err != nil {
		return "", ghRepo{}, err
	}
	var in installation
	if err := s.askAgain(ctx, "/repos/"+repo+"/installation", jwt, &in); err != nil {
		if notFound(err) {
			err = fmt.Errorf("the GitHub App may not read %s: give it the repo, under Code and images", repo)
		}
		return "", ghRepo{}, err
	}
	if in.ID <= 0 {
		return "", ghRepo{}, errors.New("GitHub's answer makes no sense")
	}
	token, err := s.token(ctx, a, in.ID, repo, what, how)
	if err != nil {
		return "", ghRepo{}, err
	}
	var x ghRepo
	if err := s.askAgain(ctx, "/repos/"+repo, token, &x); err != nil {
		return "", ghRepo{}, err
	}
	return token, x, code.CheckPicked(repo, x.FullName, x.Fork)
}

// Access gives a token that reads repo's code and nothing else.
func (s *Service) Access(ctx context.Context, repo string) (string, error) {
	token, _, err := s.repo(ctx, repo, "contents", "read")
	if err != nil {
		return "", err
	}
	return token, nil
}

// Latest is the commit branch is at; "" is the main branch, which it names.
func (s *Service) Latest(ctx context.Context, repo, branch string) (commit, name string, err error) {
	token, x, err := s.repo(ctx, repo, "contents", "read")
	if err != nil {
		return "", "", err
	}
	if branch == "" {
		branch = x.Branch
	}
	if branch == "" {
		return "", "", errors.New("it has no main branch: pick a branch")
	}
	if err := code.CheckBranch(branch); err != nil {
		return "", "", err
	}
	var ref struct {
		Ref    string `json:"ref"`
		Object struct {
			SHA  string `json:"sha"`
			Type string `json:"type"`
		} `json:"object"`
	}
	path := "/repos/" + repo + "/git/ref/heads/" + (&url.URL{Path: branch}).EscapedPath()
	if err := s.askAgain(ctx, path, token, &ref); err != nil {
		if notFound(err) {
			err = fmt.Errorf("there is no branch %s", branch)
		}
		return "", "", err
	}
	if ref.Ref != "refs/heads/"+branch || ref.Object.Type != "commit" || !code.IsCommit(ref.Object.SHA) {
		return "", "", errors.New("GitHub's answer makes no sense")
	}
	return ref.Object.SHA, branch, nil
}

// repos lists what the App was given; more says there are more than asked
// for.
func (s *Service) repos(ctx context.Context) (out []code.Repo, more bool, err error) {
	a, err := s.app(ctx)
	if err != nil {
		return nil, false, err
	}
	list, err := s.installations(ctx, a)
	if err != nil {
		return nil, false, err
	}
	out = []code.Repo{}
	const pages = 5
	for _, in := range list {
		token, err := s.token(ctx, a, in.ID, "", "metadata", "read")
		if err != nil {
			return nil, false, err
		}
		for page := 1; page <= pages; page++ {
			var x struct {
				Repos []ghRepo `json:"repositories"`
			}
			if err := s.ask(ctx, http.MethodGet, fmt.Sprintf("/installation/repositories?per_page=100&page=%d", page), token, nil, &x); err != nil {
				return nil, false, err
			}
			for _, r := range x.Repos {
				if !r.Archived && code.CheckRepo(r.FullName) == nil && code.CheckBranch(r.Branch) == nil {
					out = append(out, code.Repo{Repo: r.FullName, Branch: r.Branch, Private: r.Private, Fork: r.Fork})
				}
			}
			if len(x.Repos) < 100 {
				break
			}
			more = more || page == pages
		}
	}
	return out, more, nil
}
