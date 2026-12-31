package code

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/remotesh"
)

// Source gives versions of an app from its code: a repo's or folder's
// compose file, at the newest commit of one branch (apps.SourceCode). It
// runs nothing of the code and writes none of its files.
type Source struct {
	git *git
	// app is ferrybox's own GitHub App; nil while there is none.
	app App

	mu    sync.Mutex
	forks map[string]time.Time // gh repos looked at, and until when that counts
	now   func() time.Time
}

// App is ferrybox's GitHub App (internal/apps/github), as a source needs it.
// Each call refuses a repo the App may not read, and a fork.
type App interface {
	// Access gives a token that reads repo's code and nothing else.
	Access(ctx context.Context, repo string) (token string, err error)
	// Latest is the commit branch is at ("" is the main one, which it names).
	Latest(ctx context.Context, repo, branch string) (commit, name string, err error)
}

// Kind is apps.SourceCode.
func (s *Source) Kind() apps.SourceKind { return apps.SourceCode }

var (
	composeNames = []string{"compose.yaml", "compose.yml", "docker-compose.yaml", "docker-compose.yml"}

	errFork = errors.New("it is a fork. ferrybox deploys no forks: pick the repo it came from, or your own copy of it that is no fork")
)

// Fetch gives the compose file of the branch's newest commit.
func (s *Source) Fetch(ctx context.Context, ref apps.SourceRef) (apps.Inputs, error) {
	f, _, compose, err := s.read(ctx, ref)
	if err != nil {
		return apps.Inputs{}, err
	}
	defer f.done()
	return apps.Inputs{Compose: compose, Revision: f.commit}, nil
}

// Fill gives ref as it is kept with a new app: checked, with nothing in it
// that is not of its way, and with its branch (apps.Filler). Naming code
// makes this Mac connect somewhere with the user's keys, or read a folder:
// only an unlocked page may.
func (s *Source) Fill(ctx context.Context, ref apps.SourceRef, unlocked bool) (apps.SourceRef, []apps.VariableChange, error) {
	if !unlocked {
		return ref, nil, apps.ErrLocked
	}
	ref, err := Clean(ref)
	if err == nil && ref.Branch == "" {
		_, ref.Branch, err = s.latest(ctx, ref)
	}
	return ref, nil, err
}

// Latest asks for the commit the branch is at.
func (s *Source) Latest(ctx context.Context, ref apps.SourceRef) (string, error) {
	commit, _, err := s.latest(ctx, ref)
	return commit, err
}

func (s *Source) latest(ctx context.Context, ref apps.SourceRef) (commit, branch string, err error) {
	ref, err = Clean(ref)
	if err != nil {
		return "", "", err
	}
	if ref.Via == apps.ViaApp {
		if s.app == nil {
			return "", "", errNoApp
		}
		return s.app.Latest(ctx, ref.Repo, ref.Branch)
	}
	r, err := s.remote(ctx, ref, false)
	if err != nil {
		return "", "", err
	}
	return s.git.latest(ctx, r, ref.Branch)
}

var errNoApp = errors.New("ferrybox has no GitHub App: make it under Code and images")

// read fetches ref and finds its compose file. The caller calls f.done.
func (s *Source) read(ctx context.Context, ref apps.SourceRef) (f *fetched, file, compose string, err error) {
	ref, err = Clean(ref)
	if err != nil {
		return nil, "", "", err
	}
	r, err := s.remote(ctx, ref, true)
	if err != nil {
		return nil, "", "", err
	}
	if f, err = s.git.fetch(ctx, r, ref.Branch); err != nil {
		if errors.Is(err, errNoBranch) && ref.Branch != "" {
			err = fmt.Errorf("there is no branch %s", ref.Branch)
		}
		return nil, "", "", err
	}
	if file, compose, err = f.compose(ctx); err != nil {
		f.done()
		return nil, "", "", err
	}
	return f, file, compose, nil
}

// compose finds the compose file at the top, and reads it.
func (f *fetched) compose(ctx context.Context) (file, text string, err error) {
	for _, name := range composeNames {
		if _, ok := f.tree.files[name]; !ok {
			continue
		}
		at, err := f.tree.resolve(name) // it may be a link to one in a folder
		if err != nil {
			return "", "", err
		}
		x, ok := f.tree.files[at]
		if !ok {
			return "", "", fmt.Errorf("%s is a link to nothing", name)
		}
		if x.size > maxCompose {
			return "", "", fmt.Errorf("%s is longer than %d KB", name, maxCompose>>10)
		}
		b, err := f.blob(ctx, x.sum, maxCompose)
		if err != nil {
			return "", "", err
		}
		if strings.TrimSpace(string(b)) == "" {
			return "", "", fmt.Errorf("%s is empty", name)
		}
		return name, string(b), nil
	}
	return "", "", errors.New("it has no compose.yaml at its top. ferrybox runs ready images for now; building an app from its code comes later")
}

// remote says how git reaches ref (from Clean). fresh: a fork is looked for
// anew, not remembered.
func (s *Source) remote(ctx context.Context, ref apps.SourceRef, fresh bool) (remote, error) {
	switch ref.Via {
	case apps.ViaFolder:
		dir, err := checkFolder(ref.Folder)
		return remote{url: dir, transport: "file"}, err
	case apps.ViaGit:
		transport, err := checkURL(ref.URL)
		return remote{url: ref.URL, transport: transport}, err
	case apps.ViaGH:
		return s.ghRemote(ctx, ref.Repo, fresh)
	case apps.ViaApp:
		if s.app == nil {
			return remote{}, errNoApp
		}
		token, err := s.app.Access(ctx, ref.Repo)
		if err != nil {
			return remote{}, err
		}
		r := remote{url: "https://github.com/" + ref.Repo + ".git", transport: "https", login: true}
		r.config = [][2]string{{"http.https://github.com/.extraHeader", "Authorization: " + basic("x-access-token", token)}}
		return r, nil
	}
	return remote{}, fmt.Errorf("ferrybox does not know the way %q to code", visible(string(ref.Via)))
}

func basic(user, password string) string {
	return apps.Login{Username: user, Password: password}.Basic()
}

// ---- gh, the GitHub CLI's sign-in on this Mac

// ghRemote has git ask gh for the login by itself, for github.com only:
// ferrybox never sees it.
func (s *Source) ghRemote(ctx context.Context, repo string, fresh bool) (remote, error) {
	gh, err := s.git.tool("gh")
	if err != nil {
		return remote{}, errNoGH
	}
	if err := s.notFork(ctx, repo, fresh); err != nil {
		return remote{}, err
	}
	return remote{url: "https://github.com/" + repo + ".git", transport: "https", login: true,
		config: [][2]string{{"credential.https://github.com.helper", "!" + remotesh.Quote(gh) + " auth git-credential"}},
		env:    ghEnv()}, nil
}

var (
	errNoGH    = errors.New("the GitHub CLI (gh) is not on this Mac: install it, then sign in with gh auth login")
	errGHLogin = errors.New("gh is not signed in to GitHub: run gh auth login in a terminal")
)

// Repo is one of the repos to pick from.
type Repo struct {
	Repo    string `json:"repo"`
	Branch  string `json:"branch"` // its main one
	Private bool   `json:"private,omitempty"`
	Fork    bool   `json:"fork,omitempty"` // can't be picked
}

type ghRepo struct {
	FullName      string `json:"full_name"`
	DefaultBranch string `json:"default_branch"`
	Private       bool   `json:"private"`
	Fork          bool   `json:"fork"`
	Archived      bool   `json:"archived"`
}

func ghEnv() []string {
	env := []string{"GH_PROMPT_DISABLED=1", "GH_NO_UPDATE_NOTIFIER=1", "NO_COLOR=1"}
	for _, k := range []string{"GH_CONFIG_DIR", "XDG_CONFIG_HOME"} {
		if v := os.Getenv(k); v != "" {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// gh asks GitHub's API, only to read.
func (s *Source) gh(ctx context.Context, path string, v any) error {
	bin, err := s.git.tool("gh")
	if err != nil {
		return errNoGH
	}
	ctx, cancel := context.WithTimeout(ctx, askTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, "api", "--hostname", "github.com", "--method", "GET", path)
	ownGroup(cmd)
	cmd.WaitDelay = 5 * time.Second
	cmd.Dir = "/"
	env := []string{"PATH=/usr/bin:/bin:/usr/sbin:/sbin", "HOME=" + os.Getenv("HOME"), "USER=" + os.Getenv("USER"), "LOGNAME=" + os.Getenv("LOGNAME")}
	cmd.Env = append(append(env, ghEnv()...), s.git.env...)
	out, errOut := &capped{most: 16 << 20}, &capped{most: 64 << 10, quiet: true}
	cmd.Stdout, cmd.Stderr = out, errOut
	if err := cmd.Run(); err != nil {
		text := errOut.String()
		var ex *exec.ExitError
		switch {
		case ctx.Err() != nil:
			return errors.New("GitHub does not answer")
		case errors.As(err, &ex) && ex.ExitCode() == 4, strings.Contains(text, "gh auth login"), strings.Contains(text, "HTTP 401"):
			return errGHLogin
		case strings.Contains(text, "HTTP 404"):
			return errors.New("there is no such repo on GitHub, or gh's account can't read it")
		}
		return fmt.Errorf("gh could not ask GitHub: %s", visible(firstLine(text)))
	}
	if err := json.NewDecoder(io.LimitReader(&out.Buffer, 16<<20)).Decode(v); err != nil {
		return errors.New("GitHub's answer makes no sense")
	}
	return nil
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(strings.TrimSpace(s), "\n")
	return s
}

// notFork refuses a fork, and a repo that is called something else now: its
// old name can be anyone's. A good answer counts for ten minutes (but for a
// fetch), so that a look every minute costs GitHub little.
func (s *Source) notFork(ctx context.Context, repo string, fresh bool) error {
	key := strings.ToLower(repo)
	s.mu.Lock()
	until := s.forks[key]
	s.mu.Unlock()
	if !fresh && s.clock().Before(until) {
		return nil
	}
	var x ghRepo
	if err := s.gh(ctx, "repos/"+repo, &x); err != nil {
		return err
	}
	if err := CheckPicked(repo, x.FullName, x.Fork); err != nil {
		return err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.forks == nil {
		s.forks = map[string]time.Time{}
	}
	s.forks[key] = s.clock().Add(10 * time.Minute)
	return nil
}

// CheckPicked refuses a fork, and a repo that has another name than the one
// that was picked: its old name can be anyone's.
func CheckPicked(repo, is string, fork bool) error {
	if !strings.EqualFold(repo, is) {
		return fmt.Errorf("%s is called %s now: pick it again", repo, visible(is))
	}
	if fork {
		return errFork
	}
	return nil
}

func (s *Source) clock() time.Time {
	if s.now != nil {
		return s.now()
	}
	return time.Now()
}

// ghRepos lists the repos gh's account can read, those worked on last first;
// more says that there are more than ferrybox asked for.
func (s *Source) ghRepos(ctx context.Context) (repos []Repo, more bool, err error) {
	const pages = 5
	for page := 1; page <= pages; page++ {
		var list []ghRepo
		if err := s.gh(ctx, fmt.Sprintf("user/repos?per_page=100&page=%d&sort=pushed&affiliation=owner,collaborator,organization_member", page), &list); err != nil {
			return nil, false, err
		}
		for _, x := range list {
			// What would be refused later is not offered.
			if x.Archived || CheckRepo(x.FullName) != nil || CheckBranch(x.DefaultBranch) != nil {
				continue
			}
			repos = append(repos, Repo{Repo: x.FullName, Branch: x.DefaultBranch, Private: x.Private, Fork: x.Fork})
		}
		if len(list) < 100 {
			return repos, false, nil
		}
	}
	return slices.Clip(repos), true, nil
}
