package aws

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/fsperm"
)

// Account is an AWS account an SSO session can reach, with its roles.
type Account struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Email string   `json:"email,omitempty"`
	Roles []string `json:"roles"`
	// Error says why the roles could not be listed (after retries); the
	// other accounts are still listed.
	Error string `json:"error,omitempty"`
}

// rolesRetries are the waits before each retry of a throttled
// list-account-roles.
var rolesRetries = []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second}

// throttled reports whether aws's error says the call was rate limited.
func throttled(err error) bool {
	s := err.Error()
	return strings.Contains(s, "TooManyRequestsException") || strings.Contains(s, "Throttling") || strings.Contains(s, "Rate exceeded")
}

// CLI runs the aws command for one set of Paths. HOME, AWS_CONFIG_FILE and
// AWS_SHARED_CREDENTIALS_FILE are set from Paths so aws reads and writes
// the same files (and token cache) ferrybox does.
type CLI struct {
	Paths Paths
	// Path is the aws binary; empty means "aws" on $PATH.
	Path string
	// Log gets aws's failures (stderr's end, secrets hidden); nil
	// discards them.
	Log *slog.Logger
	// TempDir holds the short-lived private folders that hand aws its
	// --cli-input-json (an SSO token): the daemon's is in its workspace.
	// Empty means the system's temp folder.
	TempDir string
}

func (a *CLI) command(ctx context.Context, args ...string) (*exec.Cmd, error) {
	path := a.Path
	if path == "" {
		p, err := exec.LookPath("aws")
		if err != nil {
			return nil, errors.New("the aws CLI is not installed (brew install awscli)")
		}
		path = p
	}
	cmd := exec.CommandContext(ctx, path, args...)
	env := os.Environ()
	env = append(env, "AWS_PAGER=", "HOME="+a.Paths.Home,
		ConfigFileEnv+"="+a.Paths.ConfigPath(), CredentialsFileEnv+"="+a.Paths.CredentialsPath())
	cmd.Env = env
	cmd.WaitDelay = 2 * time.Second
	return cmd, nil
}

// Login runs `aws sso login --sso-session session`, which opens the
// browser; its output (the verification URL and code) goes to out. It
// returns once aws exits, and checks that a token newer than the one before
// is in the cache.
func (a *CLI) Login(ctx context.Context, session string, out io.Writer) (TokenStatus, error) {
	return a.login(ctx, session, out, false)
}

// login is Login; with group, aws runs in a process group of its own that
// ctx's end kills whole (the daemon's cancel). The CLI leaves aws in the
// terminal's group, so Ctrl-C reaches it.
func (a *CLI) login(ctx context.Context, session string, out io.Writer, group bool) (TokenStatus, error) {
	if !sessionNameRE.MatchString(session) {
		return TokenStatus{}, fmt.Errorf("session name %q", session)
	}
	before := stampOf(a.Paths.TokenPath(session))
	cmd, err := a.command(ctx, "sso", "login", "--sso-session", session)
	if err != nil {
		return TokenStatus{}, err
	}
	if group {
		ownGroup(cmd)
	}
	cmd.Stdout, cmd.Stderr = out, out
	if err := cmd.Run(); err != nil {
		return TokenStatus{}, fmt.Errorf("aws sso login: %w", err)
	}
	st, err := a.Paths.Token(session, time.Now())
	switch {
	case err != nil:
		return st, err
	case !st.SignedIn || stampOf(a.Paths.TokenPath(session)) == before:
		return st, errors.New("aws sso login finished, but no new token is in ~/.aws/sso/cache")
	}
	return st, nil
}

// accountsWorkers bounds the aws processes listing roles at once.
const accountsWorkers = 4

// Accounts lists the accounts and roles session can reach
// (sso list-accounts, sso list-account-roles). The token is read from the
// CLI's cache and handed to aws in a private input file (see inputFile),
// never in arguments, the environment, logs or errors.
func (a *CLI) Accounts(ctx context.Context, session string) ([]Account, error) {
	c, err := Load(a.Paths)
	if err != nil {
		return nil, err
	}
	s, ok := c.SSOSession(session)
	if !ok {
		return nil, fmt.Errorf("no sso-session %q in %s", session, a.Paths.ConfigPath())
	}
	// Read while no aws ferrybox runs is renewing it.
	unlock, err := lockSession(ctx, a.Paths.Home+"\x00"+session)
	if err != nil {
		return nil, err
	}
	tok, err := a.Paths.readToken(session)
	unlock()
	if err != nil {
		return nil, err
	}
	if tok.AccessToken == "" || !time.Now().Before(tok.expiry()) {
		return nil, fmt.Errorf("sso-session %s: %w", session, ErrSignedOut)
	}
	var list struct {
		AccountList []struct {
			AccountID    string `json:"accountId"`
			AccountName  string `json:"accountName"`
			EmailAddress string `json:"emailAddress"`
		} `json:"accountList"`
	}
	if err := a.sso(ctx, tok.AccessToken, s.Region, "list-accounts", nil, &list); err != nil {
		return nil, err
	}
	accounts := make([]Account, len(list.AccountList))
	errs := make([]error, len(list.AccountList))
	var wg sync.WaitGroup
	sem := make(chan struct{}, accountsWorkers)
	for i, al := range list.AccountList {
		accounts[i] = Account{ID: al.AccountID, Name: al.AccountName, Email: al.EmailAddress, Roles: []string{}}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			var roles struct {
				RoleList []struct {
					RoleName string `json:"roleName"`
				} `json:"roleList"`
			}
			var err error
			for try := 0; ; try++ {
				err = a.sso(ctx, tok.AccessToken, s.Region, "list-account-roles", map[string]string{"accountId": al.AccountID}, &roles)
				if err == nil || !throttled(err) || try >= len(rolesRetries) {
					break
				}
				select {
				case <-time.After(rolesRetries[try]):
				case <-ctx.Done():
				}
			}
			if errors.Is(err, ErrSignedOut) {
				errs[i] = err
				return
			}
			if err != nil {
				accounts[i].Error = err.Error()
				return
			}
			for _, r := range roles.RoleList {
				accounts[i].Roles = append(accounts[i].Roles, r.RoleName)
			}
			sort.Strings(accounts[i].Roles)
		}()
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	sort.SliceStable(accounts, func(i, j int) bool { return accounts[i].Name < accounts[j].Name })
	return accounts, nil
}

// ssoTimeout is how long one aws sso call may take (a seam for tests).
var ssoTimeout = time.Minute

// inputPrefix starts the name of each folder inputFile makes.
const inputPrefix = "aws-input-"

// inputFile writes body to a new private file for aws's --cli-input-json
// and returns its path and the func that removes it. The file is created
// with O_EXCL and mode 0600 in a fresh folder of its own (0700) made in
// dir, or the system's temp folder when dir is "". aws cannot read
// file:///dev/stdin everywhere (aws-cli 2.43 on macOS answers
// "ParamValidation: Invalid JSON received" for any input), so the token
// goes in a file only this user can open, for the few seconds aws runs.
// remove overwrites the file before deleting the folder; call it as soon
// as aws exits, whatever happened.
func inputFile(dir string, body []byte) (path string, remove func(), err error) {
	if dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return "", nil, err
		}
		if _, err := fsperm.PrivateDir(dir); err != nil {
			return "", nil, err
		}
	}
	d, err := os.MkdirTemp(dir, inputPrefix)
	if err != nil {
		return "", nil, err
	}
	remove = func() {
		if f, err := os.OpenFile(path, os.O_WRONLY, 0); err == nil {
			f.Write(make([]byte, len(body)))
			f.Close()
		}
		os.RemoveAll(d)
	}
	path = filepath.Join(d, "input.json")
	fail := func(err error) (string, func(), error) {
		os.RemoveAll(d)
		return "", nil, err
	}
	if err := os.Chmod(d, 0o700); err != nil {
		return fail(err)
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return fail(err)
	}
	if _, err := f.Write(body); err != nil {
		f.Close()
		return fail(err)
	}
	if err := f.Close(); err != nil {
		return fail(err)
	}
	return path, remove, nil
}

// CleanInputs removes input folders (see inputFile) left in dir by a
// process that did not finish, e.g. a daemon that crashed while aws ran.
func CleanInputs(dir string) {
	if dir == "" {
		return
	}
	entries, _ := os.ReadDir(dir)
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), inputPrefix) {
			os.RemoveAll(filepath.Join(dir, e.Name()))
		}
	}
}

// sso runs `aws sso op --region r --cli-input-json file://<private file>`
// with the token (and input) as JSON in that file (see inputFile), and
// decodes aws's JSON output into v. The CLI pages through results itself.
func (a *CLI) sso(ctx context.Context, token secret, region, op string, input map[string]string, v any) error {
	in := map[string]string{"accessToken": string(token)}
	for k, val := range input {
		in[k] = val
	}
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	path, remove, err := inputFile(a.TempDir, body)
	clear(body)
	if err != nil {
		return fmt.Errorf("aws sso %s: the input file for aws: %w", op, err)
	}
	defer remove()
	// The token is handed over, so aws renews nothing: no session lock.
	stdout, stderr, runErr := a.runAWS(ctx, call{timeout: ssoTimeout, hide: []string{string(token)},
		args: []string{"sso", op, "--region", region, "--cli-input-json", "file://" + path, "--output", "json", "--no-cli-pager"}})
	remove()
	if runErr != nil {
		if ctx.Err() != nil || errNoAnswer(runErr) {
			return fmt.Errorf("aws sso %s: %w", op, runErr)
		}
		msg := strings.TrimSpace(stderr)
		if strings.Contains(msg, "UnauthorizedException") || strings.Contains(msg, "ExpiredToken") {
			return fmt.Errorf("aws sso %s: %w: %s", op, ErrSignedOut, msg)
		}
		return fmt.Errorf("aws sso %s: %v: %s", op, runErr, msg)
	}
	if err := json.Unmarshal(stdout, v); err != nil {
		return fmt.Errorf("aws sso %s: unexpected output: %v", op, err)
	}
	return nil
}
