// Package kube reads the kubeconfig's contexts through kubectl (T-43): each
// context's cluster, user and namespace, the AWS profile its credentials
// come from, and whether its API server answers /readyz. It switches the
// current context and backs the kubeconfig up before ferrybox has aws
// change it. ferrybox never parses YAML itself: `kubectl config view -o
// json` does (certificates and tokens come back redacted).
package kube

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/fsperm"
	"github.com/Phuzle/ferrybox/internal/ns"
)

// ConfigEnv is the variable that names the kubeconfig files.
const ConfigEnv = "KUBECONFIG"

// Install is the command that installs kubectl.
const Install = "brew install kubectl"

// Paths says where the kubeconfig is: Env is $KUBECONFIG (a list of files,
// kubectl merges them), Home the user's home folder.
type Paths struct {
	Home string
	Env  string
}

// DefaultPaths is the current user's.
func DefaultPaths() (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, fmt.Errorf("kubeconfig: %w", err)
	}
	return Paths{Home: home, Env: os.Getenv(ConfigEnv)}, nil
}

// ConfigFile is the kubeconfig file ferrybox (and aws eks update-kubeconfig)
// writes: the first file $KUBECONFIG names, else ~/.kube/config.
func (p Paths) ConfigFile() string {
	for _, f := range filepath.SplitList(p.Env) {
		if f = strings.TrimSpace(f); f == "" {
			continue
		}
		if f == "~" || strings.HasPrefix(f, "~/") {
			f = filepath.Join(p.Home, f[1:])
		}
		return f
	}
	return filepath.Join(p.Home, ".kube", "config")
}

// BackupDir is where the backups of file go: <its folder>/<namespace>/backups,
// e.g. ~/.kube/ferrybox/backups.
func BackupDir(file string) string {
	return filepath.Join(filepath.Dir(file), ns.Name(), "backups")
}

// Backup copies file into BackupDir(file) as <name>-<UTC time> (0600, in
// private folders) and returns the copy's path; "" when there is no file
// yet (nothing to back up).
func Backup(file string, now time.Time) (string, error) {
	data, err := os.ReadFile(file)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", fmt.Errorf("kubeconfig backup: %w", err)
	}
	dir := BackupDir(file)
	for _, d := range []string{filepath.Dir(dir), dir} {
		if err := os.Mkdir(d, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("kubeconfig backup: %w", err)
		}
		if _, err := fsperm.PrivateDir(d); err != nil {
			return "", fmt.Errorf("kubeconfig backup: %w", err)
		}
	}
	base := filepath.Join(dir, filepath.Base(file)+"-"+now.UTC().Format("20060102T150405Z"))
	for i := 1; ; i++ {
		name := base
		if i > 1 {
			name = fmt.Sprintf("%s-%d", base, i)
		}
		out, err := os.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) && i < 100 {
			continue
		}
		if err != nil {
			return "", fmt.Errorf("kubeconfig backup: %w", err)
		}
		_, err = out.Write(data)
		if err == nil {
			err = out.Sync()
		}
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(name)
			return "", fmt.Errorf("kubeconfig backup: %w", err)
		}
		return name, nil
	}
}

// Health is whether a context's API server answers.
type Health struct {
	State   string    `json:"state"`
	Error   string    `json:"error,omitempty"`
	Checked time.Time `json:"checked,omitzero"`
}

// Health states.
const (
	HealthOK        = "ok"             // /readyz answered ok
	HealthFailing   = "failing"        // it did not (Error says why)
	HealthSignedOut = "aws-signed-out" // the AWS sign-in its credentials need is gone
	HealthChecking  = "checking"       // a check is running
	HealthUnknown   = "unknown"        // not checked (kubectl is missing)
)

// Context is one kubeconfig context.
type Context struct {
	Name      string `json:"name"`
	Cluster   string `json:"cluster"`
	User      string `json:"user"`
	Namespace string `json:"namespace,omitempty"`
	Server    string `json:"server,omitempty"`
	Current   bool   `json:"current"`
	// Profile is the AWS profile its credentials come from (its user's exec
	// runs aws ... --profile p, or sets AWS_PROFILE); EKSCluster and
	// Region the EKS cluster aws gets a token for.
	Profile    string `json:"profile,omitempty"`
	EKSCluster string `json:"eks_cluster,omitempty"`
	Region     string `json:"region,omitempty"`
	Health     Health `json:"health"`
}

// View is the kubeconfig as kubectl merges it.
type View struct {
	Current  string    `json:"current,omitempty"`
	Contexts []Context `json:"contexts"`
}

// Find returns the context called name.
func (v View) Find(name string) (Context, bool) {
	for _, c := range v.Contexts {
		if c.Name == name {
			return c, true
		}
	}
	return Context{}, false
}

// configView is the part of `kubectl config view -o json` ferrybox reads.
type configView struct {
	Current  string `json:"current-context"`
	Clusters []struct {
		Name    string `json:"name"`
		Cluster struct {
			Server string `json:"server"`
		} `json:"cluster"`
	} `json:"clusters"`
	Users []struct {
		Name string `json:"name"`
		User struct {
			Exec *struct {
				Command string   `json:"command"`
				Args    []string `json:"args"`
				Env     []struct {
					Name  string `json:"name"`
					Value string `json:"value"`
				} `json:"env"`
			} `json:"exec"`
		} `json:"user"`
	} `json:"users"`
	Contexts []struct {
		Name    string `json:"name"`
		Context struct {
			Cluster   string `json:"cluster"`
			User      string `json:"user"`
			Namespace string `json:"namespace"`
		} `json:"context"`
	} `json:"contexts"`
}

// ParseView reads `kubectl config view -o json`. Contexts come sorted by
// name.
func ParseView(data []byte) (View, error) {
	var cv configView
	if err := json.Unmarshal(data, &cv); err != nil {
		return View{}, fmt.Errorf("kubectl config view: unexpected output: %v", err)
	}
	servers := map[string]string{}
	for _, c := range cv.Clusters {
		servers[c.Name] = c.Cluster.Server
	}
	type awsUser struct{ profile, cluster, region string }
	users := map[string]awsUser{}
	for _, u := range cv.Users {
		if u.User.Exec == nil {
			continue
		}
		e := u.User.Exec
		var a awsUser
		a.profile = flagValue(e.Args, "--profile")
		a.cluster = flagValue(e.Args, "--cluster-name")
		if a.cluster == "" && strings.Contains(filepath.Base(e.Command), "aws-iam-authenticator") {
			a.cluster = flagValue(e.Args, "-i", "--cluster-id")
		}
		a.region = flagValue(e.Args, "--region")
		for _, env := range e.Env {
			switch env.Name {
			case "AWS_PROFILE":
				if a.profile == "" {
					a.profile = env.Value
				}
			case "AWS_REGION", "AWS_DEFAULT_REGION":
				if a.region == "" {
					a.region = env.Value
				}
			}
		}
		users[u.Name] = a
	}
	v := View{Current: cv.Current, Contexts: []Context{}}
	for _, c := range cv.Contexts {
		a := users[c.Context.User]
		v.Contexts = append(v.Contexts, Context{
			Name: c.Name, Cluster: c.Context.Cluster, User: c.Context.User, Namespace: c.Context.Namespace,
			Server: servers[c.Context.Cluster], Current: c.Name == cv.Current,
			Profile: a.profile, EKSCluster: a.cluster, Region: a.region,
			Health: Health{State: HealthUnknown},
		})
	}
	sort.Slice(v.Contexts, func(i, j int) bool { return v.Contexts[i].Name < v.Contexts[j].Name })
	return v, nil
}

// flagValue is the value of the first of names in args ("--x v" or "--x=v").
func flagValue(args []string, names ...string) string {
	for i, a := range args {
		for _, n := range names {
			if a == n && i+1 < len(args) {
				return args[i+1]
			}
			if v, ok := strings.CutPrefix(a, n+"="); ok {
				return v
			}
		}
	}
	return ""
}

// ValidContext checks a context name as ferrybox passes it to kubectl: kube
// names may hold ':', '/', '@' (EKS contexts are ARNs), but not spaces,
// quotes, control characters or a leading '-'.
func ValidContext(name string) error {
	switch {
	case name == "":
		return errors.New("a context needs a name")
	case len(name) > 253:
		return fmt.Errorf("context %q: too long", name)
	case strings.HasPrefix(name, "-"):
		return fmt.Errorf("context %q starts with -", name)
	case strings.ContainsAny(name, " \t\r\n\"'`\\$;|&<>(){}*?!#"):
		return fmt.Errorf("context %q has a space, quote or shell character in it", name)
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("context %q has a control character in it", name)
		}
	}
	return nil
}

// Kubectl runs kubectl.
type Kubectl struct {
	// Path is the kubectl binary.
	Path string
	// Env is its environment; nil means this process's. aws must be on its
	// PATH for EKS contexts (their exec runs it).
	Env []string
	// Config, when set, is passed as $KUBECONFIG.
	Config string
}

// Command is kubectl with args, its environment set.
func (k Kubectl) Command(ctx context.Context, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, k.Path, args...)
	env := k.Env
	if env == nil {
		env = os.Environ()
	}
	if k.Config != "" {
		env = append(env, ConfigEnv+"="+k.Config)
	}
	cmd.Env = env
	cmd.WaitDelay = 2 * time.Second
	return cmd
}

// ErrNoKubectl: kubectl is not installed.
var ErrNoKubectl = errors.New("kubectl is not installed (" + Install + ")")

// run runs kubectl for at most timeout.
func (k Kubectl) run(ctx context.Context, timeout time.Duration, args ...string) ([]byte, string, error) {
	if k.Path == "" {
		return nil, "", ErrNoKubectl
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := k.Command(ctx, args...)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err := cmd.Run()
	if err != nil && ctx.Err() != nil {
		err = fmt.Errorf("kubectl did not answer within %s", timeout)
	}
	return out.Bytes(), errb.String(), err
}

// View runs `kubectl config view -o json` (never --raw: certificates and
// tokens stay redacted).
func (k Kubectl) View(ctx context.Context) (View, error) {
	out, stderr, err := k.run(ctx, 15*time.Second, "config", "view", "-o", "json")
	if err != nil {
		return View{}, fmt.Errorf("kubectl config view: %v%s", err, said(stderr))
	}
	return ParseView(out)
}

// UseContext runs `kubectl config use-context name`.
func (k Kubectl) UseContext(ctx context.Context, name string) error {
	if err := ValidContext(name); err != nil {
		return err
	}
	_, stderr, err := k.run(ctx, 15*time.Second, "config", "use-context", name)
	if err != nil {
		return fmt.Errorf("kubectl config use-context: %v%s", err, said(stderr))
	}
	return nil
}

// Removal is what taking a context out of the kubeconfig removes: the
// context, and its cluster and user when no other context uses them ("" =
// kept).
type Removal struct {
	Context string `json:"context"`
	Cluster string `json:"cluster,omitempty"`
	User    string `json:"user,omitempty"`
	// Current: it is the current context, so none is current afterwards.
	Current bool `json:"current"`
}

// Removal works out what removing the context called name removes.
func (v View) Removal(name string) (Removal, bool) {
	c, ok := v.Find(name)
	if !ok {
		return Removal{}, false
	}
	r := Removal{Context: name, Cluster: c.Cluster, User: c.User, Current: v.Current == name}
	for _, o := range v.Contexts {
		if o.Name == name {
			continue
		}
		if o.Cluster == r.Cluster {
			r.Cluster = ""
		}
		if o.User == r.User {
			r.User = ""
		}
	}
	return r, true
}

// Args are the kubectl commands that carry r out, in order.
func (r Removal) Args() [][]string {
	// "--" ends the flags: a cluster's or user's name is whatever the file
	// says.
	out := [][]string{{"config", "delete-context", "--", r.Context}}
	if r.Cluster != "" {
		out = append(out, []string{"config", "delete-cluster", "--", r.Cluster})
	}
	if r.User != "" {
		out = append(out, []string{"config", "delete-user", "--", r.User})
	}
	if r.Current {
		out = append(out, []string{"config", "unset", "current-context"})
	}
	return out
}

// Remove runs r's commands.
func (k Kubectl) Remove(ctx context.Context, r Removal) error {
	if err := ValidContext(r.Context); err != nil {
		return err
	}
	for _, args := range r.Args() {
		if _, stderr, err := k.run(ctx, 15*time.Second, args...); err != nil {
			return fmt.Errorf("kubectl %s %s: %v%s", args[0], args[1], err, said(stderr))
		}
	}
	return nil
}

// signedOutRE matches what aws (run by a context's exec) prints when the
// profile's sign-in is missing or expired.
var signedOutRE = regexp.MustCompile(`(?i)token has expired|sso session .*(expired|invalid)|ExpiredToken|Error loading SSO Token|error when retrieving token from sso|aws sso login|InvalidGrantException|unable to locate credentials`)

// SignedOut reports whether kubectl's (or aws's) output says the AWS sign-in
// is gone.
func SignedOut(out string) bool { return signedOutRE.MatchString(out) }

// Ready asks the context's API server for /readyz.
func (k Kubectl) Ready(ctx context.Context, name string, timeout time.Duration) Health {
	h := Health{State: HealthFailing}
	if err := ValidContext(name); err != nil {
		h.Error = err.Error()
		return h
	}
	secs := max(1, int(timeout/time.Second))
	out, stderr, err := k.run(ctx, timeout+5*time.Second, "--context="+name, fmt.Sprintf("--request-timeout=%ds", secs), "get", "--raw=/readyz")
	switch {
	case err == nil && strings.TrimSpace(string(out)) == "ok":
		h.State = HealthOK
	case err == nil:
		h.Error = "the API server answered: " + clip(strings.TrimSpace(string(out)))
	case SignedOut(stderr):
		h.State, h.Error = HealthSignedOut, clip(lastLine(stderr))
	default:
		h.Error = err.Error() + said(stderr)
	}
	return h
}

func said(stderr string) string {
	if l := lastLine(stderr); l != "" {
		return ": " + clip(l)
	}
	return ""
}

// lastLine is the last line of s that is not blank.
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		if l := strings.TrimSpace(lines[i]); l != "" {
			return l
		}
	}
	return ""
}

func clip(s string) string {
	if len(s) > 300 {
		return s[:300] + "…"
	}
	return s
}
