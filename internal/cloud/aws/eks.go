package aws

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/kube"
)

// Cluster is an EKS cluster (T-43).
type Cluster struct {
	Name            string `json:"name"`
	ARN             string `json:"arn"`
	Version         string `json:"version,omitempty"`
	PlatformVersion string `json:"platform_version,omitempty"`
	Status          string `json:"status"`
	Endpoint        string `json:"endpoint,omitempty"`
	Region          string `json:"region,omitempty"`
	Created         string `json:"created,omitempty"`
	// Context is the kubeconfig context that points at it ("" = not in
	// the kubeconfig). Filled by the daemon, not by aws.
	Context string `json:"context,omitempty"`
}

var (
	// clusterNameRE is EKS's rule for a cluster name.
	clusterNameRE = regexp.MustCompile(`^[0-9A-Za-z][A-Za-z0-9_-]{0,99}$`)
	// clusterARNRE reads the region out of a cluster's ARN.
	clusterARNRE = regexp.MustCompile(`^arn:aws[a-z-]*:eks:([a-z]{2}(?:-[a-z]+)+-[0-9]+):[0-9]{12}:cluster/`)
	// kubeconfigSaidRE reads the context update-kubeconfig added or updated.
	kubeconfigSaidRE = regexp.MustCompile(`(?:Added new context|Updated context) (\S+) (?:to|in) `)
)

// ValidClusterName checks an EKS cluster name.
func ValidClusterName(name string) error {
	if !clusterNameRE.MatchString(name) {
		return fmt.Errorf("cluster %q: want letters, digits, - and _ (starting with a letter or digit)", name)
	}
	return nil
}

// clusterWorkers bounds the describe-cluster calls running at once.
const clusterWorkers = 4

// Clusters lists the profile's EKS clusters (eks list-clusters, then eks
// describe-cluster for each), by name.
func (a *CLI) Clusters(ctx context.Context, profile, region string) ([]Cluster, error) {
	var list struct {
		Clusters []string `json:"clusters"`
	}
	if err := a.run(ctx, profile, region, &list, "eks", "list-clusters"); err != nil {
		return nil, err
	}
	out := make([]Cluster, len(list.Clusters))
	errs := make([]error, len(list.Clusters))
	sem := make(chan struct{}, clusterWorkers)
	var wg sync.WaitGroup
	for i, name := range list.Clusters {
		if err := ValidClusterName(name); err != nil {
			errs[i] = err
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			sem <- struct{}{}
			defer func() { <-sem }()
			var d struct {
				Cluster struct {
					Name     string `json:"name"`
					ARN      string `json:"arn"`
					Version  string `json:"version"`
					Platform string `json:"platformVersion"`
					Status   string `json:"status"`
					Endpoint string `json:"endpoint"`
					Created  any    `json:"createdAt"`
				} `json:"cluster"`
			}
			if err := a.run(ctx, profile, region, &d, "eks", "describe-cluster", "--name", name); err != nil {
				errs[i] = err
				return
			}
			c := d.Cluster
			out[i] = Cluster{Name: name, ARN: c.ARN, Version: c.Version, PlatformVersion: c.Platform, Status: c.Status,
				Endpoint: c.Endpoint, Region: clusterRegion(c.ARN, region)}
			switch t := c.Created.(type) {
			case string:
				out[i].Created = t
			case float64: // older aws prints epoch seconds
				out[i].Created = time.Unix(int64(t), 0).UTC().Format(time.RFC3339)
			}
		}()
	}
	wg.Wait()
	// A signed-out profile fails every call: say that, once.
	for _, err := range errs {
		if errors.Is(err, ErrSignedOut) {
			return nil, err
		}
	}
	if err := errors.Join(errs...); err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// clusterRegion is the region in a cluster's ARN, else def.
func clusterRegion(arn, def string) string {
	if m := clusterARNRE.FindStringSubmatch(arn); m != nil {
		return m[1]
	}
	return def
}

// FindCluster picks name from cs.
func FindCluster(cs []Cluster, name string) (Cluster, bool) {
	for _, c := range cs {
		if c.Name == name {
			return c, true
		}
	}
	return Cluster{}, false
}

// MatchContexts sets each cluster's Context: the kubeconfig context whose
// server is its endpoint, whose cluster entry is its ARN, or whose exec
// gets a token for it by name and region; the current context first.
func MatchContexts(cs []Cluster, v kube.View) {
	ctxs := append([]kube.Context(nil), v.Contexts...)
	sort.SliceStable(ctxs, func(i, j int) bool { return ctxs[i].Current && !ctxs[j].Current })
	for i := range cs {
		c := &cs[i]
		c.Context = ""
		for _, k := range ctxs {
			byServer := c.Endpoint != "" && strings.EqualFold(strings.TrimSuffix(k.Server, "/"), strings.TrimSuffix(c.Endpoint, "/"))
			byARN := c.ARN != "" && k.Cluster == c.ARN
			byName := k.EKSCluster == c.Name && k.Region != "" && k.Region == c.Region
			if byServer || byARN || byName {
				c.Context = k.Name
				break
			}
		}
	}
}

// KubeconfigArgs are the arguments of the aws command that adds a cluster
// to file: aws eks update-kubeconfig --name n --region r --profile p
// [--alias a] --kubeconfig file.
func KubeconfigArgs(profile, region, name, alias, file string) []string {
	args := []string{"eks", "update-kubeconfig", "--name", name}
	if region != "" {
		args = append(args, "--region", region)
	}
	args = append(args, "--profile", profile)
	if alias != "" {
		args = append(args, "--alias", alias)
	}
	return append(args, "--kubeconfig", file)
}

// CommandLine shows argv as one would type it.
func CommandLine(argv []string) string {
	words := make([]string, len(argv))
	for i, a := range argv {
		words[i] = argWord(a)
	}
	return strings.Join(words, " ")
}

// argWord quotes a for a shell when it has anything but letters, digits
// and _ - . @ / : =.
func argWord(a string) string {
	if a != "" && strings.IndexFunc(a, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("_-.@/:=+", r))
	}) < 0 {
		return a
	}
	return "'" + strings.ReplaceAll(a, "'", `'\''`) + "'"
}

// KubeconfigResult is what adding a cluster to the kubeconfig did.
type KubeconfigResult struct {
	Cluster string `json:"cluster"`
	Context string `json:"context,omitempty"`
	File    string `json:"file"`
	// Backup is the copy of the file from before ("" when there was none).
	Backup string `json:"backup,omitempty"`
	Output string `json:"output,omitempty"`
}

// AddToKubeconfig backs file up (kube.Backup) and runs aws eks
// update-kubeconfig for the cluster, which writes it.
func AddToKubeconfig(ctx context.Context, a *CLI, file, profile string, c Cluster, alias string, now time.Time) (KubeconfigResult, error) {
	res := KubeconfigResult{Cluster: c.Name, File: file}
	if err := ValidProfileName(profile); err != nil {
		return res, err
	}
	if err := ValidClusterName(c.Name); err != nil {
		return res, err
	}
	if alias != "" {
		if err := kube.ValidContext(alias); err != nil {
			return res, err
		}
	}
	if err := ValidRegion(c.Region); err != nil {
		return res, err
	}
	backup, err := kube.Backup(file, now)
	if err != nil {
		return res, err
	}
	res.Backup = backup
	args := KubeconfigArgs(profile, c.Region, c.Name, alias, file)
	stdout, stderr, err := a.runAWS(ctx, call{profile: profile, timeout: time.Minute, args: args})
	if err != nil {
		if ctx.Err() != nil || errNoAnswer(err) {
			return res, fmt.Errorf("aws eks update-kubeconfig: %w", err)
		}
		msg := lastLine(stderr)
		if signedOutRE.MatchString(stderr) {
			return res, fmt.Errorf("aws eks update-kubeconfig: %w: %s", ErrSignedOut, msg)
		}
		return res, fmt.Errorf("aws eks update-kubeconfig: %v: %s", err, msg)
	}
	res.Output = strings.TrimSpace(string(stdout))
	if m := kubeconfigSaidRE.FindStringSubmatch(res.Output); m != nil {
		res.Context = m[1]
	} else if alias != "" {
		res.Context = alias
	} else {
		res.Context = c.ARN
	}
	return res, nil
}

// Clusters is the profile's EKS clusters, cached as the databases are,
// each with the kubeconfig context that points at it (when Kube is set).
func (s *Databases) Clusters(ctx context.Context, profile, region string, refresh bool) ([]Cluster, error) {
	if err := ValidProfileName(profile); err != nil {
		return nil, err
	}
	if err := ValidRegion(region); err != nil {
		return nil, err
	}
	a, err := s.get(ctx, "eks\x00"+profile+"\x00"+region, refresh, func(ctx context.Context, a *answer) {
		a.cls, a.err = s.cli().Clusters(ctx, profile, region)
	})
	if err != nil {
		return nil, err
	}
	out := append([]Cluster(nil), a.cls...)
	if s.Kube != nil {
		if v, err := s.Kube.View(ctx, false); err == nil {
			MatchContexts(out, v)
		}
	}
	return out, nil
}

type errNoCluster string

func (e errNoCluster) Error() string {
	return "no EKS cluster " + string(e) + " in this profile and region"
}

// kubeFile is the kubeconfig ferrybox writes.
func (s *Databases) kubeFile() string {
	if s.Kube != nil {
		return s.Kube.File()
	}
	p, _ := kube.DefaultPaths()
	return p.ConfigFile()
}

// ClustersResponse is the answer to GET /v1/aws/clusters.
type ClustersResponse struct {
	Profile    string    `json:"profile"`
	Region     string    `json:"region,omitempty"`
	Kubeconfig string    `json:"kubeconfig"`
	Clusters   []Cluster `json:"clusters"`
}

// KubeconfigConfirm is the 409 body of a first POST
// /v1/aws/clusters/{name}/kubeconfig from the dashboard: what it will do,
// and the token that confirms it.
type KubeconfigConfirm struct {
	Error     string    `json:"error"`
	Confirm   string    `json:"confirm"`
	Expires   time.Time `json:"expires"`
	Command   string    `json:"command"`
	File      string    `json:"file"`
	BackupDir string    `json:"backup_dir"`
}

func (s *Databases) handleClusters(rw http.ResponseWriter, r *http.Request) {
	profile, region, refresh, err := s.query(r)
	if err != nil {
		apiErr(rw, http.StatusBadRequest, err)
		return
	}
	cs, err := s.Clusters(r.Context(), profile, region, refresh)
	if err != nil {
		apiErr(rw, s.status(err), err)
		return
	}
	if cs == nil {
		cs = []Cluster{}
	}
	api.WriteJSON(rw, http.StatusOK, ClustersResponse{Profile: profile, Region: region, Kubeconfig: s.kubeFile(), Clusters: cs})
}

// handleKubeconfig adds a cluster to the kubeconfig. From the dashboard the
// first request changes nothing and answers 409 with what it will run and
// a token; sending it again with ?confirm=<token> (one use, two minutes,
// for this cluster, profile, region and alias) backs the file up and runs
// aws eks update-kubeconfig. The socket runs it at once.
func (s *Databases) handleKubeconfig(rw http.ResponseWriter, r *http.Request) {
	profile, region, _, err := s.query(r)
	name, alias := r.PathValue("name"), r.URL.Query().Get("alias")
	if err == nil {
		err = ValidClusterName(name)
	}
	if err == nil && alias != "" {
		err = kube.ValidContext(alias)
	}
	if err != nil {
		apiErr(rw, http.StatusBadRequest, err)
		return
	}
	cs, err := s.Clusters(r.Context(), profile, region, false)
	if err != nil {
		apiErr(rw, s.status(err), err)
		return
	}
	c, ok := FindCluster(cs, name)
	if !ok {
		apiErr(rw, http.StatusNotFound, errNoCluster(name))
		return
	}
	file := s.kubeFile()
	if api.ViaHTTP(r.Context()) {
		target := strings.Join([]string{"kubeconfig", profile, region, name, alias, file}, "\x00")
		ok, err := s.kubeConfirms.take(s.Now(), r.URL.Query().Get("confirm"), target)
		switch {
		case err != nil:
			apiErr(rw, http.StatusConflict, err)
			return
		case !ok:
			token, expires := s.kubeConfirms.issue(s.Now(), target)
			argv := append([]string{"aws"}, KubeconfigArgs(profile, c.Region, name, alias, file)...)
			api.WriteJSON(rw, http.StatusConflict, KubeconfigConfirm{
				Error: fmt.Sprintf("this backs up %s into %s and runs aws eks update-kubeconfig, which adds %s to it. Send the request again with ?confirm=<token>.",
					file, kube.BackupDir(file), name),
				Confirm: token, Expires: expires, Command: CommandLine(argv), File: file, BackupDir: kube.BackupDir(file),
			})
			return
		}
	}
	res, err := AddToKubeconfig(r.Context(), s.cli(), file, profile, c, alias, s.Now())
	if s.Kube != nil {
		s.Kube.Forget()
	}
	if err != nil {
		apiErr(rw, s.status(err), err)
		return
	}
	s.mu.Lock()
	log := s.log
	s.mu.Unlock()
	if log != nil {
		log.Info("added an EKS cluster to the kubeconfig", "cluster", name, "profile", profile, "file", file, "backup", res.Backup, "context", res.Context)
	}
	api.WriteJSON(rw, http.StatusOK, res)
}

// confirmFor is how long a kubeconfig confirm token stays good, and
// maxKubeConfirms how many are kept.
const (
	confirmFor      = 2 * time.Minute
	maxKubeConfirms = 16
)

// errStaleConfirm answers a ?confirm= token that is not good for the change.
var errStaleConfirm = errors.New("that confirmation is unknown, used, expired or for something else: ask again")

// confirms are one-use tokens, each for one target, confirmFor long.
type confirms struct {
	mu sync.Mutex
	m  map[string]struct {
		target  string
		expires time.Time
	}
}

// take spends token and reports whether it allowed target: (false, nil)
// for no token, errStaleConfirm for one that does not.
func (c *confirms) take(now time.Time, token, target string) (bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for t, v := range c.m {
		if !now.Before(v.expires) {
			delete(c.m, t)
		}
	}
	if token == "" {
		return false, nil
	}
	v, ok := c.m[token]
	delete(c.m, token)
	if !ok || v.target != target {
		return false, errStaleConfirm
	}
	return true, nil
}

// issue makes a token for target, dropping the oldest past maxKubeConfirms.
func (c *confirms) issue(now time.Time, target string) (string, time.Time) {
	b := make([]byte, 18)
	rand.Read(b)
	token := base64.RawURLEncoding.EncodeToString(b)
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.m == nil {
		c.m = map[string]struct {
			target  string
			expires time.Time
		}{}
	}
	for len(c.m) >= maxKubeConfirms {
		first := ""
		for t, v := range c.m {
			if first == "" || v.expires.Before(c.m[first].expires) {
				first = t
			}
		}
		delete(c.m, first)
	}
	expires := now.Add(confirmFor)
	c.m[token] = struct {
		target  string
		expires time.Time
	}{target, expires}
	return token, expires.UTC()
}
