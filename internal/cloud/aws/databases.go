package aws

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/kube"
)

// Defaults of Databases.
const (
	DefaultListTTL      = time.Minute
	DefaultListMinAgain = 10 * time.Second
)

// Databases is the daemon service behind the dashboard's databases screen:
// it lists a profile's RDS databases and the instances to tunnel through
// (answers cached for ListTTL, one aws call per question at a time), and
// makes IAM tokens for the socket only. It keeps no token. It also lists
// a profile's EKS clusters, cached the same way, and adds one to the
// kubeconfig (eks.go).
type Databases struct {
	// Paths default to DefaultPaths().
	Paths Paths
	// AWSPath is the aws binary; empty means the one ToolPath finds.
	AWSPath string
	// Now defaults to time.Now.
	Now      func() time.Time
	ListTTL  time.Duration // DefaultListTTL
	MinAgain time.Duration // a refresh asks aws again at most this often; DefaultListMinAgain
	// Kube, when set, says which kubeconfig context points at each EKS
	// cluster, and which file "add to kubeconfig" writes (eks.go).
	Kube *kube.Service

	kubeConfirms confirms // POST /v1/aws/clusters/{name}/kubeconfig from the dashboard

	once    sync.Once
	mu      sync.Mutex
	answers map[string]*answer
	log     *slog.Logger
}

// answer is one cached list, or the call that is getting it.
type answer struct {
	done chan struct{} // closed when the call ends
	at   time.Time
	dbs  []Database
	ins  []Instance
	cls  []Cluster
	err  error
}

// Name implements daemon.Service.
func (s *Databases) Name() string { return "aws-databases" }

// Start implements daemon.Service. Nothing runs in the background: aws is
// asked only when a screen asks.
func (s *Databases) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	if s.Paths.Home == "" {
		p, err := DefaultPaths()
		if err != nil {
			return nil, err
		}
		s.Paths = p
	}
	s.defaults()
	s.mu.Lock()
	s.log = h.Logger().With("service", s.Name())
	s.mu.Unlock()
	return func(context.Context) error { return nil }, nil
}

func (s *Databases) defaults() {
	s.once.Do(func() {
		if s.Now == nil {
			s.Now = time.Now
		}
		if s.ListTTL <= 0 {
			s.ListTTL = DefaultListTTL
		}
		if s.MinAgain <= 0 {
			s.MinAgain = DefaultListMinAgain
		}
		s.answers = map[string]*answer{}
	})
}

func (s *Databases) cli() *CLI {
	path := s.AWSPath
	if path == "" {
		path = ToolPath("aws")
	}
	s.mu.Lock()
	log := s.log
	s.mu.Unlock()
	return &CLI{Paths: s.Paths, Path: path, Log: log}
}

// maxAnswers bounds the cache: any valid profile and region add an entry.
const maxAnswers = 128

// fresh says whether a finished answer may still be given: a list for
// ListTTL (MinAgain when asked to refresh), an error for MinAgain.
func (s *Databases) fresh(a *answer, refresh bool) bool {
	ttl := s.ListTTL
	if refresh || a.err != nil {
		ttl = s.MinAgain
	}
	return s.Now().Sub(a.at) < ttl
}

// prune drops finished answers that are no longer fresh and, past
// maxAnswers, the oldest finished ones. Calls still running stay. s.mu is
// held.
func (s *Databases) prune() {
	var done []string
	for k, a := range s.answers {
		select {
		case <-a.done:
			if !s.fresh(a, false) {
				delete(s.answers, k)
			} else {
				done = append(done, k)
			}
		default:
		}
	}
	if len(s.answers) < maxAnswers {
		return
	}
	sort.Slice(done, func(i, j int) bool { return s.answers[done[i]].at.Before(s.answers[done[j]].at) })
	for _, k := range done {
		if len(s.answers) < maxAnswers {
			break
		}
		delete(s.answers, k)
	}
}

// running says whether a call for key is under way (for tests).
func (s *Databases) running(key string) bool {
	s.defaults()
	s.mu.Lock()
	defer s.mu.Unlock()
	a := s.answers[key]
	if a == nil {
		return false
	}
	select {
	case <-a.done:
		return false
	default:
		return true
	}
}

// get answers key from the cache while fresh enough (errors too, for
// MinAgain), else asks once: a caller that finds a call running waits for
// it and gets its answer, or gives up when its context ends.
func (s *Databases) get(ctx context.Context, key string, refresh bool, ask func(context.Context, *answer)) (*answer, error) {
	s.defaults()
	s.mu.Lock()
	if a := s.answers[key]; a != nil {
		select {
		case <-a.done:
			if s.fresh(a, refresh) {
				s.mu.Unlock()
				return a, a.err
			}
		default:
			s.mu.Unlock()
			select {
			case <-a.done:
				return a, a.err
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}
	s.prune()
	a := &answer{done: make(chan struct{})}
	s.answers[key] = a
	s.mu.Unlock()
	// The call outlives a caller that gives up, so the others waiting
	// still get the answer.
	go func() {
		defer close(a.done)
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 2*time.Minute)
		defer cancel()
		ask(cctx, a)
		a.at = s.Now()
	}()
	select {
	case <-a.done:
		return a, a.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// List is the profile's databases.
func (s *Databases) List(ctx context.Context, profile, region string, refresh bool) ([]Database, error) {
	if err := ValidProfileName(profile); err != nil {
		return nil, err
	}
	if err := ValidRegion(region); err != nil {
		return nil, err
	}
	a, err := s.get(ctx, "db\x00"+profile+"\x00"+region, refresh, func(ctx context.Context, a *answer) {
		a.dbs, a.err = s.cli().Databases(ctx, profile, region)
	})
	if err != nil {
		return nil, err
	}
	return a.dbs, nil
}

// Database finds one of the profile's databases.
func (s *Databases) Database(ctx context.Context, profile, region, id string) (Database, error) {
	if err := ValidDBID(id); err != nil {
		return Database{}, err
	}
	dbs, err := s.List(ctx, profile, region, false)
	if err != nil {
		return Database{}, err
	}
	d, ok := FindDatabase(dbs, id)
	if !ok {
		return Database{}, errNoDB(id)
	}
	return d, nil
}

type errNoDB string

func (e errNoDB) Error() string { return "no database " + string(e) + " in this profile and region" }

// Tunnels is the instances to tunnel to database id through, those in its
// VPC first.
func (s *Databases) Tunnels(ctx context.Context, profile, region, id string, refresh bool) (Database, []Instance, error) {
	d, err := s.Database(ctx, profile, region, id)
	if err != nil {
		return Database{}, nil, err
	}
	a, err := s.get(ctx, "ec2\x00"+profile+"\x00"+region, refresh, func(ctx context.Context, a *answer) {
		a.ins, a.err = s.cli().SSMInstances(ctx, profile, region, "")
	})
	if err != nil {
		return d, nil, err
	}
	out := make([]Instance, len(a.ins))
	copy(out, a.ins)
	for i := range out {
		out[i].SameVPC = d.VPC != "" && out[i].VPC == d.VPC
	}
	sortInstances(out)
	return d, out, nil
}

// Routes implements daemon.Router. The lists are on HTTP for the
// dashboard (they run read-only aws describe calls, cached); the IAM token
// is socket-only and is the one answer that carries it.
func (s *Databases) Routes() []api.Route {
	return []api.Route{
		{Pattern: "GET /v1/aws/databases", Handler: http.HandlerFunc(s.handleList)},
		{Pattern: "GET /v1/aws/databases/{id}/tunnels", Handler: http.HandlerFunc(s.handleTunnels)},
		{Pattern: "POST /v1/aws/databases/{id}/token", Handler: http.HandlerFunc(s.handleToken), SocketOnly: true},
		{Pattern: "GET /v1/aws/clusters", Handler: http.HandlerFunc(s.handleClusters)},
		{Pattern: "POST /v1/aws/clusters/{name}/kubeconfig", Handler: http.HandlerFunc(s.handleKubeconfig)},
	}
}

// DatabasesResponse is the answer to GET /v1/aws/databases.
type DatabasesResponse struct {
	Profile   string     `json:"profile"`
	Region    string     `json:"region,omitempty"`
	Databases []Database `json:"databases"`
}

// TunnelsResponse is the answer to GET /v1/aws/databases/{id}/tunnels.
type TunnelsResponse struct {
	Database Database `json:"database"`
	// Region is the database's, from its endpoint: a saved forward to it
	// passes it to aws (the daemon's environment may name another).
	Region    string     `json:"region,omitempty"`
	Instances []Instance `json:"instances"`
}

// TokenRequest asks for an IAM token for user (default: the database's
// master user) on a database.
type TokenRequest struct {
	Profile string `json:"profile"`
	Region  string `json:"region,omitempty"`
	User    string `json:"user,omitempty"`
}

// TokenResponse carries the token: shown or copied by the caller, never
// kept by ferrybox.
type TokenResponse struct {
	Token     string `json:"token"`
	User      string `json:"user"`
	Host      string `json:"host"`
	Port      int    `json:"port"`
	ExpiresIn int    `json:"expires_in"` // seconds
	// Warning says why signing in may still fail (IAM auth off).
	Warning string `json:"warning,omitempty"`
}

func (s *Databases) status(err error) int {
	var no errNoDB
	var noCluster errNoCluster
	switch {
	case errors.As(err, &noCluster):
		return http.StatusNotFound
	case errors.Is(err, ErrSignedOut):
		return http.StatusConflict // apiErr adds code aws_signed_out
	case errors.As(err, &no):
		return http.StatusNotFound
	case errors.Is(err, ErrNoIAMToken):
		return http.StatusBadRequest
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return http.StatusGatewayTimeout
	}
	return http.StatusBadGateway
}

func (s *Databases) query(r *http.Request) (profile, region string, refresh bool, err error) {
	q := r.URL.Query()
	profile, region, refresh = q.Get("profile"), q.Get("region"), q.Get("refresh") == "1"
	if err = ValidProfileName(profile); err == nil {
		err = ValidRegion(region)
	}
	return
}

func (s *Databases) handleList(rw http.ResponseWriter, r *http.Request) {
	profile, region, refresh, err := s.query(r)
	if err != nil {
		apiErr(rw, http.StatusBadRequest, err)
		return
	}
	dbs, err := s.List(r.Context(), profile, region, refresh)
	if err != nil {
		apiErr(rw, s.status(err), err)
		return
	}
	if dbs == nil {
		dbs = []Database{}
	}
	api.WriteJSON(rw, http.StatusOK, DatabasesResponse{Profile: profile, Region: region, Databases: dbs})
}

func (s *Databases) handleTunnels(rw http.ResponseWriter, r *http.Request) {
	profile, region, refresh, err := s.query(r)
	if err == nil {
		err = ValidDBID(r.PathValue("id"))
	}
	if err != nil {
		apiErr(rw, http.StatusBadRequest, err)
		return
	}
	d, ins, err := s.Tunnels(r.Context(), profile, region, r.PathValue("id"), refresh)
	if err != nil {
		apiErr(rw, s.status(err), err)
		return
	}
	if ins == nil {
		ins = []Instance{}
	}
	reg := d.Region()
	if reg == "" {
		reg = region
	}
	api.WriteJSON(rw, http.StatusOK, TunnelsResponse{Database: d, Region: reg, Instances: ins})
}

func (s *Databases) handleToken(rw http.ResponseWriter, r *http.Request) {
	var req TokenRequest
	if !decode(rw, r, &req) {
		return
	}
	id := r.PathValue("id")
	err := ValidProfileName(req.Profile)
	if err == nil {
		err = ValidRegion(req.Region)
	}
	if err == nil {
		err = ValidDBID(id)
	}
	if err == nil && req.User != "" {
		err = ValidDBUser(req.User)
	}
	if err != nil {
		apiErr(rw, http.StatusBadRequest, err)
		return
	}
	d, err := s.Database(r.Context(), req.Profile, req.Region, id)
	if err != nil {
		apiErr(rw, s.status(err), err)
		return
	}
	resp, err := MakeToken(r.Context(), s.cli(), req.Profile, d, req.User)
	if err != nil {
		apiErr(rw, s.status(err), err)
		return
	}
	api.WriteJSON(rw, http.StatusOK, resp)
}

// MakeToken makes an IAM token for user (default: d's master user) on d.
func MakeToken(ctx context.Context, a *CLI, profile string, d Database, user string) (TokenResponse, error) {
	if ok, name := TokenEngine(d.Engine); !ok {
		return TokenResponse{}, fmt.Errorf("%s is %s (engine %s): %w; sign in with its password (a tunnel still works)", d.ID, name, d.Engine, ErrNoIAMToken)
	}
	if user == "" {
		user = d.MasterUser
	}
	if user == "" {
		return TokenResponse{}, errors.New("which database user? (-user)")
	}
	tok, err := a.DBAuthToken(ctx, profile, d, user)
	if err != nil {
		return TokenResponse{}, err
	}
	resp := TokenResponse{Token: tok.Reveal(), User: user, Host: d.Host, Port: d.Port, ExpiresIn: int(DBTokenLife / time.Second)}
	if !d.IAMAuth {
		resp.Warning = "IAM database authentication is off for " + d.ID + "; the database will refuse the token until it is turned on"
	}
	return resp, nil
}

// Forget drops what is cached for these profiles (finished answers; a call
// still running ends on its own). The AWS config watcher calls it when a
// delete removed them.
func (s *Databases) Forget(profiles []string) {
	s.defaults()
	s.mu.Lock()
	defer s.mu.Unlock()
	for k, a := range s.answers {
		parts := strings.SplitN(k, "\x00", 3)
		if len(parts) < 2 || !slices.Contains(profiles, parts[1]) {
			continue
		}
		select {
		case <-a.done:
			delete(s.answers, k)
		default:
		}
	}
}
