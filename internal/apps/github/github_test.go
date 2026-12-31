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
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

const (
	commit1 = "1111111111111111111111111111111111111111"
	commit2 = "2222222222222222222222222222222222222222"
	origin  = "http://127.0.0.1:7319"
)

// fake is GitHub's API for one App with the repos of the account ana.
type fake struct {
	*httptest.Server
	t   *testing.T
	key *rsa.PrivateKey

	mu       sync.Mutex
	made     map[string]any    // what the conversion gives
	repos    map[string]ghRepo // by the name that is asked for
	refs     map[string]string // repo/branch to commit
	tokens   map[string]token
	log      []string // METHOD path status
	statuses []map[string]string
	broken   int  // so many next statuses fail
	wide     bool // tokens may do more than asked
	moved    bool // repos answer with a redirect
}

type token struct {
	repo string // "" is all
	may  map[string]string
}

var testKey = sync.OnceValue(func() *rsa.PrivateKey {
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		panic(err)
	}
	return k
})

func newFake(t *testing.T) *fake {
	k := testKey()
	f := &fake{t: t, key: k, tokens: map[string]token{}, refs: map[string]string{"ana/shop/main": commit1, "ana/copy/main": commit1},
		repos: map[string]ghRepo{"ana/shop": {FullName: "ana/shop", Branch: "main", Private: true}, "ana/copy": {FullName: "ana/copy", Branch: "main", Fork: true}},
		made: map[string]any{"id": 77, "slug": "ferrybox-abc", "name": "ferrybox-abc", "owner": map[string]string{"login": "ana", "type": "User"},
			"pem":           string(pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)})),
			"client_secret": "made-up-client-secret", "webhook_secret": "made-up-webhook-secret", "client_id": "Iv1.madeup",
			"permissions": map[string]string{"contents": "read", "statuses": "write", "metadata": "read"}, "events": []string{}}}
	f.Server = httptest.NewServer(http.HandlerFunc(f.serve))
	t.Cleanup(f.Close)
	return f
}

// asApp checks the signature and times of a JWT, as GitHub does.
func (f *fake) asApp(r *http.Request) bool {
	parts := strings.Split(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), ".")
	if len(parts) != 3 {
		return false
	}
	sum := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	sig, _ := base64.RawURLEncoding.DecodeString(parts[2])
	if rsa.VerifyPKCS1v15(&f.key.PublicKey, crypto.SHA256, sum[:], sig) != nil {
		return false
	}
	b, _ := base64.RawURLEncoding.DecodeString(parts[1])
	var c struct {
		Iss      string
		Iat, Exp int64
	}
	return json.Unmarshal(b, &c) == nil && c.Iss == "77" && c.Exp-c.Iat <= 600
}

func (f *fake) may(r *http.Request, repo, what, how string) bool {
	t, ok := f.tokens[strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")]
	return ok && (t.repo == "" || t.repo == repo) && (what == "metadata" || t.may[what] == how)
}

func (f *fake) serve(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	status, body := f.answer(r)
	b, _ := json.Marshal(body)
	if r.Method == "GET" && status == 200 {
		tag := fmt.Sprintf(`"%x"`, sha256.Sum256(b))
		w.Header().Set("ETag", tag)
		if r.Header.Get("If-None-Match") == tag {
			status, b = 304, nil
		}
	}
	if status == 301 {
		w.Header().Set("Location", f.URL+"/repositories/1")
	}
	f.log = append(f.log, fmt.Sprintf("%s %s %d", r.Method, r.URL.Path, status))
	w.WriteHeader(status)
	_, _ = w.Write(b)
}

func (f *fake) answer(r *http.Request) (int, any) {
	no := map[string]string{"message": "Not Found"}
	p := r.URL.Path
	switch {
	case r.Method == "POST" && p == "/app-manifests/good-code/conversions":
		return 201, f.made
	case p == "/app/installations":
		if !f.asApp(r) {
			return 401, no
		}
		return 200, []any{map[string]any{"id": 5, "account": map[string]string{"login": "ana"}, "repository_selection": "selected"},
			map[string]any{"id": 6, "account": map[string]string{"login": "gone"}, "suspended_at": "2026-01-01T00:00:00Z"}}
	case p == "/app/installations/5/access_tokens":
		if !f.asApp(r) {
			return 401, no
		}
		var in struct {
			Repositories []string
			Permissions  map[string]string
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		if len(in.Permissions) != 1 {
			f.t.Errorf("a token that may do more than one thing was asked for: %v", in.Permissions)
		}
		t := token{may: maps.Clone(in.Permissions)}
		out := map[string]any{"token": fmt.Sprintf("ghs_made_up_%d", len(f.tokens)), "expires_at": time.Now().Add(time.Hour)}
		if len(in.Repositories) == 1 {
			t.repo = "ana/" + in.Repositories[0]
			out["repositories"] = []any{map[string]string{"full_name": t.repo}}
		} else if in.Permissions["metadata"] == "" {
			f.t.Errorf("a token for every repo was asked for: %v", in.Permissions)
		}
		t.may["metadata"] = "read"
		if f.wide {
			t.may["administration"] = "write"
		}
		out["permissions"] = t.may
		f.tokens[out["token"].(string)] = t
		return 201, out
	case p == "/installation/repositories":
		if !f.may(r, "", "metadata", "read") {
			return 401, no
		}
		return 200, map[string]any{"repositories": []ghRepo{f.repos["ana/shop"], f.repos["ana/copy"], {FullName: "../x", Branch: "main"}}}
	}
	parts := strings.SplitN(strings.TrimPrefix(p, "/repos/"), "/", 3)
	if !strings.HasPrefix(p, "/repos/") || len(parts) < 2 {
		return 404, no
	}
	repo := parts[0] + "/" + parts[1]
	x, ok := f.repos[repo]
	rest := ""
	if len(parts) == 3 {
		rest = parts[2]
	}
	switch {
	case !ok:
		return 404, no
	case rest == "installation":
		if !f.asApp(r) {
			return 401, no
		}
		return 200, map[string]any{"id": 5, "account": map[string]string{"login": "ana"}}
	case f.moved:
		return 301, no
	case rest == "" && f.may(r, repo, "metadata", "read"):
		return 200, x
	case strings.HasPrefix(rest, "git/ref/heads/") && f.may(r, repo, "contents", "read"):
		b := strings.TrimPrefix(rest, "git/ref/heads/")
		c, ok := f.refs[repo+"/"+b]
		if !ok {
			return 404, no
		}
		return 200, map[string]any{"ref": "refs/heads/" + b, "object": map[string]string{"sha": c, "type": "commit"}}
	case strings.HasPrefix(rest, "statuses/") && r.Method == "POST":
		if !f.may(r, repo, "statuses", "write") || f.may(r, repo, "contents", "read") {
			f.t.Error("a status was set with a token that may do something else")
		}
		if f.broken > 0 {
			f.broken--
			return 502, no
		}
		var in map[string]string
		_ = json.NewDecoder(r.Body).Decode(&in)
		in["at"] = repo + "@" + strings.TrimPrefix(rest, "statuses/")
		f.statuses = append(f.statuses, in)
		return 201, in
	}
	return 403, no
}

func (f *fake) asked() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	l := f.log
	f.log = nil
	return l
}

// ---- the rig

type rig struct {
	t       *testing.T
	gh      *fake
	apps    *apps.Daemon
	svc     *Service
	secrets store.Store
	http    http.Handler
	open    bool
	at      time.Time
	log     *bytes.Buffer
}

type host struct {
	dir string
	db  *db.DB
	log *slog.Logger
}

func (h host) Workspace() daemon.Workspace { return daemon.Workspace{Dir: h.dir} }
func (h host) DB() *db.DB                  { return h.db }
func (h host) Logger() *slog.Logger        { return h.log }

type backend struct{}

func (backend) Status(context.Context) (api.Status, error) { return api.Status{}, nil }

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{t: t, gh: newFake(t), secrets: store.NewMemory(), open: true, at: time.Now(), log: &bytes.Buffer{}}
	dir := t.TempDir()
	d, err := db.Open(context.Background(), dir)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	r.apps = &apps.Daemon{OpenSecrets: func(string) (store.Store, error) { return r.secrets, nil }, Links: func(string) apps.HostLink { return nil }}
	r.svc = New(r.apps)
	r.svc.API, r.svc.retry = r.gh.URL, time.Millisecond
	r.svc.Now = func() time.Time { return r.at }
	r.svc.Unlocked = func(*http.Request) bool { return r.open }
	h := host{dir, d, slog.New(slog.NewTextHandler(r.log, &slog.HandlerOptions{Level: slog.LevelDebug}))}
	for _, s := range []daemon.Service{r.svc, r.apps} {
		stop, err := s.Start(context.Background(), h)
		if err != nil {
			t.Fatal(err)
		}
		if stop != nil {
			t.Cleanup(func() { _ = stop(context.Background()) })
		}
	}
	r.http = api.NewHTTPHandler(backend{}, append(r.apps.Routes(), r.svc.Routes()...)...)
	return r
}

func (r *rig) want(status int, method, path string, body any, out any) string {
	r.t.Helper()
	b, _ := json.Marshal(body)
	q := httptest.NewRequest(method, "http://127.0.0.1:7319"+path, bytes.NewReader(b))
	q.Header.Set("Origin", origin)
	w := httptest.NewRecorder()
	r.http.ServeHTTP(w, q)
	if w.Code != status {
		r.t.Fatalf("%s %s: %d %s, want %d", method, path, w.Code, w.Body, status)
	}
	if out != nil {
		if err := json.Unmarshal(w.Body.Bytes(), out); err != nil {
			r.t.Fatal(err)
		}
	}
	return w.Body.String()
}

const base = "/v1/apps/github"

type beginning struct{ Action, Manifest, State, Key string }

func (r *rig) begin() beginning {
	r.t.Helper()
	var b beginning
	r.want(200, "POST", base+"/manifest", map[string]any{}, &b)
	return b
}

func (b beginning) back(code string) map[string]string {
	return map[string]string{"code": code, "state": b.State, "key": b.Key}
}

func (r *rig) make() {
	r.t.Helper()
	r.want(200, "POST", base+"/callback", r.begin().back("good-code"), nil)
	r.gh.asked()
}

func (r *rig) madeNone() {
	r.t.Helper()
	var s Status
	r.want(200, "GET", base, nil, &s)
	if ids, _ := r.secrets.List(); s.Made || slices.ContainsFunc(ids, func(id string) bool { return strings.HasPrefix(id, "app-github") }) {
		r.t.Fatalf("an App was kept: %+v %v", s, ids)
	}
}

// ---- Making it

func TestManifest(t *testing.T) {
	r := newRig(t)
	b := r.begin()
	if b.Action != "https://github.com/settings/apps/new?state="+b.State {
		t.Errorf("action %s", b.Action)
	}
	var m map[string]any
	if err := json.Unmarshal([]byte(b.Manifest), &m); err != nil {
		t.Fatal(err)
	}
	perm, _ := json.Marshal(m["default_permissions"])
	hook := m["hook_attributes"].(map[string]any)
	if m["public"] != false || hook["active"] != false || string(perm) != `{"contents":"read","metadata":"read","statuses":"write"}` || len(m["default_events"].([]any)) != 0 || m["redirect_url"] != origin+"/apps/code" {
		t.Errorf("manifest %s", b.Manifest)
	}
	if strings.Contains(b.Manifest+b.Action, b.Key) {
		t.Error("GitHub would see the page's key")
	}
	var o beginning
	r.want(200, "POST", base+"/manifest", map[string]any{"org": "example"}, &o)
	if !strings.HasPrefix(o.Action, "https://github.com/organizations/example/settings/apps/new?state=") {
		t.Errorf("action %s", o.Action)
	}
	for _, org := range []string{"../x", "a/b", "-x", "a?b", "a b"} {
		r.want(400, "POST", base+"/manifest", map[string]any{"org": org}, nil)
	}
	r.open = false
	r.want(423, "POST", base+"/manifest", map[string]any{}, nil)
	// The way back leads to the page that asks, not where a request says.
	r.open = true
	for _, o := range []string{"", "https://evil.example.test", "http://127.0.0.1:7319/x", "null", "file://127.0.0.1:7319"} {
		q := httptest.NewRequest("POST", "http://127.0.0.1:7319"+base+"/manifest", strings.NewReader("{}"))
		if o != "" {
			q.Header.Set("Origin", o)
		}
		w := httptest.NewRecorder()
		r.http.ServeHTTP(w, q)
		if w.Code != 400 {
			t.Errorf("origin %q: %d", o, w.Code)
		}
	}
}

func TestCallback(t *testing.T) {
	r := newRig(t)
	b := r.begin()
	r.open = false
	r.want(423, "POST", base+"/callback", b.back("good-code"), nil)
	r.open = true // the locked try spent nothing
	var s Status
	out := r.want(200, "POST", base+"/callback", b.back("good-code"), &s)
	if !s.Made || s.Owner != "ana" || s.URL != "https://github.com/settings/apps/ferrybox-abc" || len(s.Installations) != 1 || s.Installations[0].Account != "ana" {
		t.Fatalf("%+v", s)
	}
	inst, _ := r.apps.Store().Installation(t.Context())
	if k, err := r.secrets.Get("app-github:" + inst); err != nil || !strings.Contains(string(k), "PRIVATE KEY") {
		t.Fatalf("the key: %v", err)
	}
	// The key is in the secret store and nowhere else, the two secrets
	// ferrybox has no use for nowhere at all.
	all := out + r.log.String() + dump(t, r.apps.Store())
	ids, _ := r.secrets.List()
	for _, id := range ids {
		if v, _ := r.secrets.Get(id); id != "app-github:"+inst {
			all += string(v)
		} else if strings.Contains(string(v), "made-up") {
			t.Error("a secret of no use was kept")
		}
	}
	for _, secret := range []string{"PRIVATE KEY", "made-up-client-secret", "made-up-webhook-secret"} {
		if strings.Contains(all, secret) {
			t.Errorf("%s shows", secret)
		}
	}
	// There is one App.
	r.want(409, "POST", base+"/manifest", map[string]any{}, nil)
	r.want(400, "POST", base+"/callback", b.back("good-code"), nil)
}

// The state is good once, for the page that began, within the hour.
func TestState(t *testing.T) {
	ok := func(r *rig, b map[string]string) { r.t.Helper(); r.want(200, "POST", base+"/callback", b, nil) }
	no := func(r *rig, b map[string]string) {
		r.t.Helper()
		if out := r.want(400, "POST", base+"/callback", b, nil); !strings.Contains(out, `"state"`) {
			r.t.Fatalf("refused for another reason: %s", out)
		}
		if l := r.gh.asked(); len(l) != 0 {
			r.t.Fatalf("GitHub was asked: %v", l)
		}
		r.madeNone()
	}
	t.Run("twice", func(t *testing.T) {
		r := newRig(t)
		b := r.begin()
		r.want(502, "POST", base+"/callback", b.back("bad-code"), nil)
		r.gh.asked()
		no(r, b.back("good-code"))
	})
	t.Run("another page", func(t *testing.T) {
		r := newRig(t)
		b, other := r.begin(), r.begin()
		wrong := b.back("good-code")
		wrong["key"] = other.Key
		no(r, wrong)
		no(r, b.back("good-code")) // the wrong try spent it
		ok(r, other.back("good-code"))
	})
	t.Run("no page", func(t *testing.T) {
		r := newRig(t)
		b := r.begin()
		no(r, map[string]string{"code": "good-code", "state": "", "key": ""})
		no(r, map[string]string{"code": "good-code", "state": b.Key, "key": b.State})
		no(r, map[string]string{"code": "good-code", "state": b.State})
	})
	t.Run("late", func(t *testing.T) {
		r := newRig(t)
		b := r.begin()
		r.at = r.at.Add(time.Hour)
		no(r, b.back("good-code"))
	})
	t.Run("in time", func(t *testing.T) {
		r := newRig(t)
		b := r.begin()
		r.at = r.at.Add(59 * time.Minute)
		ok(r, b.back("good-code"))
	})
	t.Run("many", func(t *testing.T) {
		r := newRig(t)
		first := r.begin()
		for range mostBegun {
			r.begin()
		}
		no(r, first.back("good-code"))
	})
	t.Run("a code that leads elsewhere", func(t *testing.T) {
		r := newRig(t)
		for _, c := range []string{"../app", "a/b", "a?b", "", "a%2Fb"} {
			r.want(400, "POST", base+"/callback", r.begin().back(c), nil)
		}
		if l := r.gh.asked(); len(l) != 0 {
			t.Fatalf("GitHub was asked: %v", l)
		}
		r.madeNone()
	})
}

// An App that may do more than was asked for is not kept.
func TestPermissions(t *testing.T) {
	for name, change := range map[string]func(m map[string]any){
		"more":     func(m map[string]any) { m["permissions"].(map[string]string)["administration"] = "write" },
		"write":    func(m map[string]any) { m["permissions"].(map[string]string)["contents"] = "write" },
		"less":     func(m map[string]any) { delete(m["permissions"].(map[string]string), "statuses") },
		"events":   func(m map[string]any) { m["events"] = []string{"push"} },
		"no key":   func(m map[string]any) { m["pem"] = "x" },
		"odd slug": func(m map[string]any) { m["slug"] = "../../x" },
		"odd name": func(m map[string]any) { m["owner"] = map[string]string{"login": "a/b"} },
		"no id":    func(m map[string]any) { m["id"] = 0 },
	} {
		t.Run(name, func(t *testing.T) {
			r := newRig(t)
			change(r.gh.made)
			r.want(502, "POST", base+"/callback", r.begin().back("good-code"), nil)
			r.madeNone()
		})
	}
}

func TestForget(t *testing.T) {
	r := newRig(t)
	r.want(404, "DELETE", base, nil, nil)
	r.make()
	ref := apps.SourceRef{Kind: apps.SourceCode, Via: apps.ViaApp, Repo: "ana/shop", Branch: "main"}
	if _, err := r.apps.Store().CreateApp(t.Context(), apps.App{Name: "shop", Source: ref}, "app-1"); err != nil {
		t.Fatal(err)
	}
	if out := r.want(409, "DELETE", base, nil, nil); !strings.Contains(out, "in_use") {
		t.Fatal(out)
	}
	if err := r.apps.Store().SetSource(t.Context(), "shop", apps.SourceRef{Kind: apps.SourceCompose}); err != nil {
		t.Fatal(err)
	}
	var ask apps.ErrorAnswer
	r.want(409, "DELETE", base, nil, &ask)
	r.want(409, "DELETE", base+"?confirm=wrong", nil, nil)
	r.want(409, "DELETE", base, nil, &ask)
	r.want(204, "DELETE", base+"?confirm="+ask.Confirm, nil, nil)
	r.madeNone()
	if _, err := r.svc.Access(t.Context(), "ana/shop"); !errors.Is(err, errNoApp) {
		t.Errorf("after it was removed: %v", err)
	}
	r.make() // another one can be made
}

// ---- Using it

func TestRepos(t *testing.T) {
	r := newRig(t)
	r.want(409, "GET", base+"/repos", nil, nil)
	r.make()
	var out struct {
		Repos []struct {
			Repo string
			Fork bool
		}
	}
	r.want(200, "GET", base+"/repos", nil, &out)
	if len(out.Repos) != 2 || out.Repos[0].Repo != "ana/shop" || !out.Repos[1].Fork {
		t.Errorf("%+v", out)
	}
}

func TestLatestAndAccess(t *testing.T) {
	r := newRig(t)
	r.make()
	ctx := t.Context()
	c, b, err := r.svc.Latest(ctx, "ana/shop", "")
	if err != nil || c != commit1 || b != "main" {
		t.Fatalf("%s %s %v", c, b, err)
	}
	r.gh.asked()
	// Asked again it costs nothing: every answer is "not modified".
	if c, _, err := r.svc.Latest(ctx, "ana/shop", "main"); err != nil || c != commit1 {
		t.Fatalf("%s %v", c, err)
	}
	for _, l := range r.gh.asked() {
		if !strings.HasSuffix(l, " 304") {
			t.Errorf("not from memory: %s", l)
		}
	}
	r.gh.mu.Lock()
	r.gh.refs["ana/shop/main"] = commit2
	r.gh.mu.Unlock()
	if c, _, err := r.svc.Latest(ctx, "ana/shop", "main"); err != nil || c != commit2 {
		t.Fatalf("a new commit: %s %v", c, err)
	}
	if _, _, err := r.svc.Latest(ctx, "ana/shop", "gone"); err == nil || err.Error() != "there is no branch gone" {
		t.Errorf("no branch: %v", err)
	}
	for _, b := range []string{"../pull/1/head", "pull/1/head/../../..", "a?b"} {
		if _, _, err := r.svc.Latest(ctx, "ana/shop", b); err == nil {
			t.Errorf("branch %q went through", b)
		}
	}
	tok, err := r.svc.Access(ctx, "ana/shop")
	if err != nil {
		t.Fatal(err)
	}
	if g := r.gh.tokens[tok]; g.repo != "ana/shop" || g.may["contents"] != "read" || g.may["statuses"] != "" {
		t.Errorf("the token may %+v", g)
	}
	// A token that ends soon is not used again.
	r.at = r.at.Add(56 * time.Minute)
	if again, err := r.svc.Access(ctx, "ana/shop"); err != nil || again == tok {
		t.Errorf("an old token: %v", err)
	}
	if strings.Contains(r.log.String()+dump(t, r.apps.Store()), "ghs_") {
		t.Error("a token shows")
	}

	// A fork, a repo it was not given, one with a new name.
	if _, err := r.svc.Access(ctx, "ana/copy"); err == nil || !strings.Contains(err.Error(), "is a fork") {
		t.Errorf("a fork: %v", err)
	}
	if _, _, err := r.svc.Latest(ctx, "ana/copy", "main"); err == nil || !strings.Contains(err.Error(), "is a fork") {
		t.Errorf("a fork: %v", err)
	}
	if _, err := r.svc.Access(ctx, "ana/other"); err == nil || !strings.Contains(err.Error(), "may not read ana/other") {
		t.Errorf("a repo it was not given: %v", err)
	}
	r.gh.mu.Lock()
	r.gh.repos["ana/shop"] = ghRepo{FullName: "ana/shop", Branch: "main", Fork: true}
	r.gh.mu.Unlock()
	if _, err := r.svc.Access(ctx, "ana/shop"); err == nil || !strings.Contains(err.Error(), "is a fork") {
		t.Errorf("a repo that is a fork now: %v", err)
	}
	r.gh.mu.Lock()
	r.gh.repos["ana/shop"] = ghRepo{FullName: "ana/store", Branch: "main"}
	r.gh.mu.Unlock()
	if _, err := r.svc.Access(ctx, "ana/shop"); err == nil || !strings.Contains(err.Error(), "is called ana/store now") {
		t.Errorf("a repo with a new name: %v", err)
	}
	r.gh.mu.Lock()
	r.gh.moved = true
	r.gh.mu.Unlock()
	r.gh.asked()
	if _, err := r.svc.Access(ctx, "ana/shop"); err == nil || !strings.Contains(err.Error(), "another name") {
		t.Errorf("a redirect: %v", err)
	}
	for _, l := range r.gh.asked() {
		if strings.Contains(l, "/repositories/1") {
			t.Error("a redirect was followed")
		}
	}
}

func TestTokenForMore(t *testing.T) {
	r := newRig(t)
	r.make()
	r.gh.wide = true
	if _, err := r.svc.Access(t.Context(), "ana/shop"); err == nil || !strings.Contains(err.Error(), "something else") {
		t.Errorf("a token that may do more: %v", err)
	}
}

// ---- Commit statuses

func TestStatuses(t *testing.T) {
	r := newRig(t)
	r.make()
	ctx := t.Context()
	st := r.apps.Store()
	version := func(app string, src apps.SourceRef, rev string) {
		t.Helper()
		if _, err := st.CreateApp(ctx, apps.App{Name: app, Source: src}, "app-1"); err != nil {
			t.Fatal(err)
		}
		id, err := st.EnvironmentID(ctx, app, "production")
		if err != nil {
			t.Fatal(err)
		}
		if _, err := st.AddVersion(ctx, id, apps.Version{Number: 1, Compose: "{}", From: apps.VersionFrom{Source: src, Revision: rev}}); err != nil {
			t.Fatal(err)
		}
	}
	src := func(via apps.CodeVia, repo string) apps.SourceRef {
		return apps.SourceRef{Kind: apps.SourceCode, Via: via, Repo: repo, Branch: "main"}
	}
	version("shop", src(apps.ViaApp, "ana/shop"), commit1)
	version("copy", src(apps.ViaApp, "ana/copy"), commit1)
	version("other", src(apps.ViaGH, "ana/shop"), commit1)
	version("odd", src(apps.ViaApp, "ana/shop"), "../../x")
	end := func(app string, s apps.State, code string) []map[string]string {
		r.svc.ended(apps.Deployment{App: app, Environment: "production", Host: "app-1", From: 0, To: 1, State: s, Code: code, Error: "app-1 said no"})
		r.svc.wg.Wait()
		r.gh.mu.Lock()
		defer r.gh.mu.Unlock()
		out := r.gh.statuses
		r.gh.statuses = nil
		return out
	}
	for s, want := range map[apps.State]string{apps.StateLive: "success", apps.StateWentBack: "failure", apps.StateStopped: "failure", apps.StateBroken: "failure", apps.StateUnknown: ""} {
		got := end("shop", s, "")
		if want == "" {
			if len(got) != 0 {
				t.Errorf("%s: %v", s, got)
			}
			continue
		}
		if len(got) != 1 || got[0]["state"] != want || got[0]["context"] != "ferrybox/shop/production" || got[0]["at"] != "ana/shop@"+commit1 {
			t.Errorf("%s: %v", s, got)
		} else if strings.Contains(fmt.Sprint(got), "app-1") {
			t.Errorf("%s names the host: %v", s, got)
		}
	}
	for _, c := range []string{apps.CodeByUser, apps.CodeReplaced} {
		if got := end("shop", apps.StateStopped, c); len(got) != 0 {
			t.Errorf("%s: %v", c, got)
		}
	}
	for _, app := range []string{"copy", "other", "odd"} {
		if got := end(app, apps.StateLive, ""); len(got) != 0 {
			t.Errorf("%s: %v", app, got)
		}
	}
	r.gh.broken = statusTries - 1
	if got := end("shop", apps.StateLive, ""); len(got) != 1 {
		t.Errorf("after two failures: %v", got)
	}
	r.gh.broken = statusTries
	if got := end("shop", apps.StateLive, ""); len(got) != 0 {
		t.Errorf("tried more than %d times: %v", statusTries, got)
	}
}

// dump gives every text of every table.
func dump(t *testing.T, st *apps.Store) string {
	t.Helper()
	rows, err := st.DB.Query(`SELECT app_id, slug, name, owner FROM apps_github`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var b strings.Builder
	for rows.Next() {
		var id int64
		var x [3]string
		_ = rows.Scan(&id, &x[0], &x[1], &x[2])
		fmt.Fprintln(&b, id, x)
	}
	return b.String()
}
