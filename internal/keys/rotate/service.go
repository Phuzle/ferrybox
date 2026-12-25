// Package rotate replaces a key by another one on every server that uses it.
//
// Per server: add the new key's line, prove a login with only the new key,
// point ferrybox's hosts at it, and take the old line out from inside such a
// login, while the server itself stands ready to put it back (see
// keys.Remote.RotateRemove). Until that last step ends well the old key keeps
// working there. Each step is saved before it starts, and every step looks at
// the server first, so a rotation can stop anywhere and be resumed; nothing
// resumes by itself, and the old key is never deleted.
package rotate

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"os"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/cli"
	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// Service is the daemon service behind key rotations.
type Service struct {
	// OpenStore opens the secret store; nil means keys.OpenStore.
	OpenStore func(dir string) (store.Store, error)
	// Askpass holds ssh's questions for the user.
	Askpass *sshm.Askpass
	// Remote is how servers are reached (tests set SSH and Args).
	Remote keys.Remote
	// Paths is where the ssh configuration is (default: the user's home).
	Paths sshm.Paths
	// AgentSocket is the ferrybox agent the hosts are pointed at (default:
	// the workspace's).
	AgentSocket string
	Now         func() time.Time
	// History, when set, gets a timeline line when a rotation ends.
	History history.Recorder

	m      *keys.Manager
	repo   *repo
	log    *slog.Logger
	ctx    context.Context // ends when the daemon stops
	stop   context.CancelFunc
	wg     sync.WaitGroup
	gate   *gate
	config sync.Mutex // one change to ferrybox's ssh config at a time

	mu       sync.Mutex
	runs     map[string]*run // by rotation
	last     map[string]time.Time
	previews map[string]*Preview
	edits    map[string]*editCheck // by rotation
	tokens   confirm.Tokens

	// For tests: hook runs between steps, guardSeconds shortens the server's
	// wait.
	hook         func(point string) error
	guardSeconds int
}

var (
	_ daemon.Service  = (*Service)(nil)
	_ daemon.Router   = (*Service)(nil)
	_ activity.Source = (*Service)(nil)
)

// Errors that say who is wrong.
var (
	errBad      = errors.New("bad request")
	errConflict = errors.New("not now")
)

// Name implements daemon.Service.
func (s *Service) Name() string { return "key-rotation" }

// Start implements daemon.Service.
func (s *Service) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	open := s.OpenStore
	if open == nil {
		open = keys.OpenStore
	}
	st, err := open(h.Workspace().Dir)
	if err != nil {
		return nil, fmt.Errorf("key rotation: %w", err)
	}
	if s.m, err = keys.OpenManager(st, h.DB().DB); err != nil {
		return nil, fmt.Errorf("key rotation: %w", err)
	}
	if s.Paths.Home == "" {
		if s.Paths.Home, err = os.UserHomeDir(); err != nil {
			return nil, fmt.Errorf("key rotation: %w", err)
		}
	}
	if s.AgentSocket == "" {
		s.AgentSocket = h.Workspace().AgentSocketPath()
	}
	if s.Now == nil {
		s.Now = time.Now
	}
	s.repo = &repo{db: h.DB().DB, now: s.Now}
	if err := s.repo.recover(ctx); err != nil {
		return nil, fmt.Errorf("key rotation: %w", err)
	}
	s.log = h.Logger().With("service", s.Name())
	s.ctx, s.stop = context.WithCancel(context.WithoutCancel(ctx))
	s.gate = newGate()
	s.runs, s.last, s.previews = map[string]*run{}, map[string]time.Time{}, map[string]*Preview{}
	s.edits = map[string]*editCheck{}
	return func(stopCtx context.Context) error {
		// A removal under way loses its ssh here; its server puts the old
		// line back.
		s.stop()
		done := make(chan struct{})
		go func() { s.wg.Wait(); close(done) }()
		select {
		case <-done:
			return nil
		case <-stopCtx.Done():
			return stopCtx.Err()
		}
	}, nil
}

func newID() string {
	b := make([]byte, 9)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Groups of a preview.
const (
	GroupReady     = "ready"
	GroupNeedsEdit = "needs-edit" // the user's own ssh config names the old key
	GroupNeedsYou  = "needs-you"  // it will ask a password or a touch, or a host key is unknown
	GroupOffline   = "offline"    // could not be reached
	GroupByHand    = "by-hand"    // ferrybox will not do it
	GroupNotThere  = "not-there"  // the old key is not in its authorized_keys
	GroupElsewhere = "elsewhere"  // GitHub and the like
	previewKeep    = 10 * time.Minute
	maxPreviews    = 8
)

// Request says what to rotate.
type Request struct {
	// New is an existing key; "" makes one of Type (default ed25519).
	New  string    `json:"new,omitempty"`
	Type keys.Type `json:"type,omitempty"`
	// On are more servers to include; Scan looks for the old key on every
	// other host in the ssh configuration.
	On   []string `json:"on,omitempty"`
	Scan bool     `json:"scan,omitempty"`
}

// PreviewServer is a server in a preview.
type PreviewServer struct {
	Server
	Group string `json:"group"`
}

// Preview is what a rotation would do. State is running until every server
// was looked at.
type Preview struct {
	ID       string          `json:"id"`
	State    string          `json:"state"` // running, done, failed or stale (used)
	Error    string          `json:"error,omitempty"`
	Old      keys.Key        `json:"old"`
	New      *keys.Key       `json:"new,omitempty"` // nil: a key will be made
	NewType  keys.Type       `json:"new_type,omitempty"`
	Servers  []PreviewServer `json:"servers"`
	Warnings []string        `json:"warnings"`
	// Confirm starts exactly this rotation, once.
	Confirm string     `json:"confirm,omitempty"`
	Expires *time.Time `json:"expires,omitempty"`

	req     Request
	created time.Time
	plan    string // hash of what was found
}

// checkNew says whether k can take over from old.
func (s *Service) checkNew(old, k keys.Key) error {
	if k.ID == old.ID {
		return fmt.Errorf("%w: that is the same key", errBad)
	}
	switch k.Location {
	case keys.PublicOnly:
		return fmt.Errorf("%w: ferrybox has only the public half of %q, so it cannot prove a login with it", errBad, k.Name)
	case keys.OnSecurityKey:
		return fmt.Errorf("%w: %q is on a security key; rotating to one is not supported yet", errBad, k.Name)
	}
	// A test signature: a missing passphrase shows here, not on a server.
	sg, err := s.m.Signer(k)
	if err == nil {
		_, err = sg.Sign(rand.Reader, []byte("ferrybox"))
	}
	if err != nil {
		return fmt.Errorf("%w: ferrybox cannot sign with %q: %w", errBad, k.Name, err)
	}
	return nil
}

func (s *Service) free(k keys.Key) error {
	other, err := s.m.Repo.Rotating(k.ID)
	if err == nil && other != "" {
		err = fmt.Errorf("%w: %q and %q are in a rotation that is not finished", errConflict, k.Name, other)
	}
	return err
}

// StartPreview begins to look at every server that uses the key.
func (s *Service) StartPreview(ref string, req Request) (Preview, error) {
	old, err := s.m.Resolve(ref)
	if err != nil {
		return Preview{}, err
	}
	if err := s.free(old); err != nil {
		return Preview{}, err
	}
	p := &Preview{ID: newID(), State: "running", Old: old, Servers: []PreviewServer{}, Warnings: []string{}, req: req, created: s.Now()}
	if req.New != "" {
		k, err := s.m.Resolve(req.New)
		if err != nil {
			return Preview{}, err
		}
		if err := errors.Join(s.checkNew(old, k), s.free(k)); err != nil {
			return Preview{}, err
		}
		p.New = &k
	} else {
		p.NewType = req.Type
		if p.NewType == "" {
			p.NewType = keys.Ed25519
		}
		if p.NewType.SecurityKey() {
			return Preview{}, fmt.Errorf("%w: rotating to a security key is not supported yet", errBad)
		}
		if _, err := keys.CheckBits(p.NewType, 0); err != nil {
			return Preview{}, fmt.Errorf("%w: %w", errBad, err)
		}
	}
	for _, d := range req.On {
		if d == "" || strings.HasPrefix(d, "-") || strings.ContainsAny(d, " \t\r\n") {
			return Preview{}, fmt.Errorf("%w: %q", keys.ErrBadDestination, d)
		}
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ctx.Err() != nil {
		return Preview{}, fmt.Errorf("%w: ferrybox is stopping", errConflict)
	}
	running := 0
	for id, o := range s.previews {
		if s.Now().Sub(o.created) > previewKeep && o.State != "running" {
			delete(s.previews, id)
		} else if o.State == "running" {
			running++
		}
	}
	if running >= 2 || len(s.previews) >= maxPreviews && !s.dropPreview() {
		return Preview{}, fmt.Errorf("%w: other previews are still running", errConflict)
	}
	s.previews[p.ID] = p
	view := *p
	s.wg.Go(func() { s.preview(p.ID, old, p.New, req) })
	return view, nil
}

// dropPreview forgets the oldest finished preview. s.mu is held.
func (s *Service) dropPreview() bool {
	oldest := ""
	for id, p := range s.previews {
		if p.State != "running" && (oldest == "" || p.created.Before(s.previews[oldest].created)) {
			oldest = id
		}
	}
	delete(s.previews, oldest)
	return oldest != ""
}

// GetPreview is a preview as it stands.
func (s *Service) GetPreview(id string) (Preview, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.previews[id]
	if p == nil {
		return Preview{}, fmt.Errorf("%w: that preview is gone; make a new one", ErrNotFound)
	}
	if p.State == "done" && len(p.Servers) > 0 && !s.Now().Before(*p.Expires) {
		// Still the plan the user reads; starting it checks that nothing
		// changed.
		token, expires := s.tokens.Issue(s.Now(), startTarget(p))
		p.Confirm, p.Expires = token, &expires
	}
	return *p, nil
}

func (s *Service) preview(id string, old keys.Key, newKey *keys.Key, req Request) {
	ctx, cancel := context.WithTimeout(s.ctx, 5*time.Minute)
	defer cancel()
	servers, warnings, plan, err := s.look(ctx, old, newKey, req)
	s.mu.Lock()
	defer s.mu.Unlock()
	p := s.previews[id]
	if p == nil {
		return
	}
	if err != nil {
		p.State, p.Error = "failed", err.Error()
		return
	}
	p.State, p.Servers, p.Warnings, p.plan = "done", servers, warnings, plan
	if len(servers) > 0 {
		token, expires := s.tokens.Issue(s.Now(), startTarget(p))
		p.Confirm, p.Expires = token, &expires
	}
}

// startTarget names what a start token allows: this preview's keys and
// servers.
func startTarget(p *Preview) string {
	to := string(p.NewType)
	if p.New != nil {
		to = p.New.ID
	}
	return fmt.Sprintf("rotate %q %q %q %s", p.ID, p.Old.ID, to, p.plan)
}

// planHash is the same for the same servers, reached the same way, with the
// same hosts to change.
func planHash(servers []Server) string {
	type one struct {
		Dest, Kind, Address string
		Hosts               []HostRef
		Jumps               []string
	}
	var all []one
	for _, s := range servers {
		all = append(all, one{s.Dest, s.Kind, s.Address, s.Hosts, s.Jumps})
	}
	b, _ := json.Marshal(all)
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

// look finds the servers and logs in to each, read-only and without asking
// the user anything.
func (s *Service) look(ctx context.Context, old keys.Key, newKey *keys.Key, req Request) ([]PreviewServer, []string, string, error) {
	servers, scanned, warnings, err := s.discover(ctx, old, req.On, req.Scan)
	if err != nil {
		return nil, nil, "", err
	}
	if newKey == nil { // any other key will do to look with
		g, err := keys.Generate(nil, keys.Ed25519, 0, "", nil)
		if err != nil {
			return nil, nil, "", err
		}
		store.Wipe(g.PEM)
		newKey = &keys.Key{PublicKey: keys.AuthorizedLine(g.Pub, "")}
	}
	n := len(servers)
	all := append(servers, scanned...)
	facts := make([]keys.RotateFacts, len(all))
	errs := make([]error, len(all))
	var wg sync.WaitGroup
	for i, sv := range all {
		if sv.Kind == KindElsewhere {
			continue
		}
		wg.Go(func() {
			leave, err := s.gate.enter(ctx, machine(sv.Address))
			if err != nil {
				errs[i] = err
				return
			}
			defer leave()
			remote := s.Remote
			remote.Args = append(append(slices.Clone(remote.Args), plainOptions...), "-o", "BatchMode=yes")
			lctx, cancel := context.WithTimeout(ctx, 45*time.Second)
			defer cancel()
			facts[i], errs[i] = remote.RotateLook(lctx, old, *newKey, sv.Dest)
		})
	}
	wg.Wait()
	if err := ctx.Err(); err != nil {
		return nil, nil, "", err
	}
	out := []PreviewServer{}
	var kept []Server
	unseen := []string{}
	for i, sv := range all {
		if i >= n {
			if errs[i] != nil {
				unseen = append(unseen, sv.Dest)
				continue
			}
			if facts[i].Old == 0 {
				continue
			}
		}
		sv.ID = len(out) + 1
		sv.fileID = facts[i].FileID
		ps := PreviewServer{Server: sv}
		ps.Group, ps.Detail = judge(sv, facts[i], errs[i])
		out = append(out, ps)
		kept = append(kept, sv)
	}
	if len(unseen) > 0 {
		warnings = append(warnings, "could not look on "+strings.Join(unseen, ", "))
	}
	return out, append([]string{}, warnings...), planHash(kept), nil
}

// judge says what a rotation can do on a server.
func judge(sv Server, f keys.RotateFacts, err error) (group, detail string) {
	var hk *keys.HostKeyChangedError
	switch {
	case sv.Kind == KindElsewhere:
		return GroupElsewhere, sv.Detail
	case errors.As(err, &hk):
		return GroupByHand, "its host key has changed: check that first"
	case err != nil:
		switch sshm.Classify(err.Error()) {
		case "unreachable":
			return GroupOffline, "cannot be reached now; it stays on the list for later"
		case "host_key":
			return GroupNeedsYou, "ssh does not know its host key yet: connect once by hand first"
		case "auth_failed":
			return GroupNeedsYou, "ferrybox cannot log in without you (a password, a passphrase or a touch); it will ask"
		}
		return GroupNeedsYou, strings.TrimPrefix(err.Error(), "keys: ")
	case f.Linked:
		return GroupByHand, "its authorized_keys is a symlink, which ferrybox does not replace"
	case f.Options == "forced":
		return GroupByHand, "the old key may only run one command there (command=); add a line for the new key yourself"
	case f.Options == "mixed":
		return GroupByHand, "the old key has several lines with different options there"
	case f.Old == 0:
		return GroupNotThere, "the old key is not in ~/.ssh/authorized_keys there"
	}
	var mine []string
	for _, h := range sv.Hosts {
		if h.Source != string(sshm.FromFerrybox) {
			mine = append(mine, h.Name)
			if h.File != "" {
				mine[len(mine)-1] += fmt.Sprintf(" (%s:%d)", h.File, h.Line)
			}
		}
	}
	if len(mine) > 0 {
		return GroupNeedsEdit, "your own ssh config names the old key for " + strings.Join(mine, ", ") + "; the old key stays there until you change it"
	}
	return GroupReady, ""
}

// Begin starts the rotation of a preview. token must be the preview's.
func (s *Service) Begin(ctx context.Context, ref, previewID, token string) (Rotation, error) {
	s.mu.Lock()
	p := s.previews[previewID]
	if p == nil || p.State != "done" || token == "" {
		s.mu.Unlock()
		return Rotation{}, confirm.ErrStale
	}
	ok, err := s.tokens.Take(s.Now(), token, startTarget(p))
	view := *p
	if ok {
		p.State, p.Confirm = "stale", ""
	}
	s.mu.Unlock()
	if err != nil || !ok {
		return Rotation{}, confirm.ErrStale
	}
	old, err := s.m.Resolve(ref)
	if err != nil {
		return Rotation{}, err
	}
	if old.ID != view.Old.ID {
		return Rotation{}, confirm.ErrStale
	}
	// The same servers and hosts as the user saw?
	servers, scanned, _, err := s.discover(ctx, old, view.req.On, view.req.Scan)
	if err != nil {
		return Rotation{}, err
	}
	files := map[string]string{} // what the preview saw, by address
	for _, sv := range view.Servers {
		files[sv.Address] = sv.fileID
	}
	for _, sv := range scanned {
		if _, ok := files[sv.Address]; ok {
			servers = append(servers, sv)
		}
	}
	number(servers)
	for i := range servers {
		servers[i].fileID = files[servers[i].Address]
	}
	if planHash(servers) != view.plan {
		return Rotation{}, fmt.Errorf("%w: the servers or your ssh config changed since the preview; look again", errConflict)
	}
	if err := s.free(old); err != nil {
		return Rotation{}, err
	}
	rot := Rotation{ID: newID(), Old: old.ID, OldName: old.Name, State: Active, Created: s.Now().UTC(), Servers: servers}
	var k keys.Key
	if view.New != nil {
		if k, err = s.m.Resolve(view.New.ID); err != nil {
			return Rotation{}, err
		}
		if err := errors.Join(s.checkNew(old, k), s.free(k)); err != nil {
			return Rotation{}, err
		}
	} else {
		k, err = s.m.New(ctx, keys.NewRequest{Name: s.nextName(old.Name), Type: view.NewType, Comment: old.Comment, File: old.Location == keys.InFile})
		if err != nil {
			return Rotation{}, err
		}
		rot.madeNew = true
	}
	rot.New, rot.NewName = k.ID, k.Name
	if err := s.repo.insert(ctx, rot); err != nil {
		if rot.madeNew {
			err = errors.Join(err, s.m.Remove(k)) // on no server yet
		}
		return Rotation{}, err
	}
	s.log.Info("rotation started", "rotation", rot.ID, "old", old.Name, "new", k.Name, "servers", len(servers))
	return s.launch(rot.ID, func(r *run) { r.work() })
}

// nextName is the old key's name with a number: laptop, laptop-2, laptop-3.
func (s *Service) nextName(old string) string {
	base, n := old, 2
	if i := strings.LastIndex(old, "-"); i > 0 {
		if v, err := strconv.Atoi(old[i+1:]); err == nil && v >= 2 && v < 1000 {
			base, n = old[:i], v+1
		}
	}
	if len(base) > 58 {
		base = base[:58]
	}
	list, err := s.m.List()
	if err != nil {
		return ""
	}
	for ; ; n++ {
		name := fmt.Sprintf("%s-%d", base, n)
		if !slices.ContainsFunc(list, func(k keys.Key) bool { return k.Name == name }) {
			return name
		}
	}
}

// launch runs work on a rotation in the background.
func (s *Service) launch(id string, work func(*run)) (Rotation, error) {
	rot, err := s.repo.get(s.ctx, id)
	if err != nil {
		return Rotation{}, err
	}
	if rot.State != Active {
		return Rotation{}, fmt.Errorf("%w: that rotation is %s", errConflict, rot.State)
	}
	old, err := s.m.Resolve(rot.Old)
	if err != nil {
		return Rotation{}, fmt.Errorf("the old key: %w", err)
	}
	k, err := s.m.Resolve(rot.New)
	if err != nil {
		return Rotation{}, fmt.Errorf("the new key: %w", err)
	}
	r := &run{s: s, id: id, old: old, new: k, hard: s.ctx, asks: map[*sshm.AskpassRun]bool{}}
	r.ctx, r.cancel = context.WithCancel(s.ctx)
	for i := range rot.Servers {
		r.servers = append(r.servers, &rot.Servers[i])
	}
	s.mu.Lock()
	if s.runs[id] != nil || s.ctx.Err() != nil {
		s.mu.Unlock()
		r.cancel()
		return Rotation{}, fmt.Errorf("%w: ferrybox is working on that rotation already", errConflict)
	}
	s.runs[id] = r
	s.mu.Unlock()
	s.wg.Go(func() {
		defer r.cancel()
		work(r)
		s.finish(id)
		s.mu.Lock()
		delete(s.runs, id)
		delete(s.edits, id)
		s.last[id] = s.Now()
		s.mu.Unlock()
	})
	return s.Get(id)
}

// finish ends an active rotation that has nothing left.
func (s *Service) finish(id string) {
	ctx := context.WithoutCancel(s.ctx)
	rot, err := s.repo.get(ctx, id)
	if err == nil && rot.State == Active && rot.Left() == 0 {
		if err = s.repo.end(ctx, id, Finished); err == nil {
			s.record(rot, history.OK, "Key rotated")
		}
		s.log.Info("rotation finished", "rotation", id, "old", rot.OldName, "new", rot.NewName)
	}
	if err != nil {
		s.log.Error("rotation: cannot save the end", "rotation", id, "err", err)
	}
}

func (s *Service) record(rot Rotation, result history.Result, text string) {
	if s.History != nil {
		s.History.Record(history.Event{Kind: history.Key, Object: rot.OldName, Result: result, Text: text,
			Detail: "The new key is " + rot.NewName, Link: "/keys/" + rot.New})
	}
}

func (s *Service) madeNew(id string) bool {
	rot, err := s.repo.get(context.WithoutCancel(s.ctx), id)
	return err == nil && rot.madeNew
}

// Get is a rotation as it stands.
func (s *Service) Get(id string) (Rotation, error) {
	runs := s.running()
	rot, err := s.repo.get(context.WithoutCancel(s.ctx), id)
	if err != nil {
		return Rotation{}, err
	}
	s.decorate(&rot, runs[id])
	return rot, nil
}

// running are the runs of this moment. Take them before reading the rows: a
// run saves everything before it leaves the list, so a row that is not
// running is final.
func (s *Service) running() map[string]*run {
	s.mu.Lock()
	defer s.mu.Unlock()
	return maps.Clone(s.runs)
}

func (s *Service) decorate(rot *Rotation, r *run) {
	if r == nil {
		if rot.State == Active {
			for i := range rot.Servers {
				rot.Servers[i].CanUndo = rot.Servers[i].canUndo()
			}
			s.markEdited(rot)
		}
		return
	}
	rot.Running = true
	r.mu.Lock()
	asks := make([]*sshm.AskpassRun, 0, len(r.asks))
	for a := range r.asks {
		asks = append(asks, a)
	}
	r.mu.Unlock()
	rot.Waiting = slices.ContainsFunc(asks, (*sshm.AskpassRun).Waiting)
}

// List is every rotation, newest first.
func (s *Service) List() ([]Rotation, error) {
	runs := s.running()
	list, err := s.repo.list(context.WithoutCancel(s.ctx))
	for i := range list {
		s.decorate(&list[i], runs[list[i].ID])
	}
	return list, err
}

// Resume goes on with every server that is not finished.
func (s *Service) Resume(id string) (Rotation, error) {
	return s.launch(id, func(r *run) { r.work() })
}

// Cancel ends a rotation. A removal under way comes to its end first (at most
// a minute); servers that are done stay done, the others keep both keys.
func (s *Service) Cancel(id string) (Rotation, error) {
	rot, err := s.repo.get(s.ctx, id)
	if err != nil {
		return Rotation{}, err
	}
	if rot.State != Active {
		return Rotation{}, fmt.Errorf("%w: that rotation is %s", errConflict, rot.State)
	}
	if err := s.repo.end(s.ctx, id, Cancelled); err != nil {
		return Rotation{}, err
	}
	s.mu.Lock()
	if r := s.runs[id]; r != nil {
		r.cancel()
	}
	s.mu.Unlock()
	s.log.Info("rotation cancelled", "rotation", id)
	s.record(rot, history.Info, "Key rotation cancelled")
	return s.Get(id)
}

// server finds one server of an active, idle rotation by id or name.
func (s *Service) server(id, ref string) (Rotation, *Server, error) {
	rot, err := s.Get(id)
	if err != nil {
		return rot, nil, err
	}
	if rot.State != Active || rot.Running {
		what := rot.State
		if rot.Running {
			what = "being worked on"
		}
		return rot, nil, fmt.Errorf("%w: that rotation is %s", errConflict, what)
	}
	for i := range rot.Servers {
		sv := &rot.Servers[i]
		if strconv.Itoa(sv.ID) == ref || sv.Dest == ref || slices.ContainsFunc(sv.Hosts, func(h HostRef) bool { return h.Name == ref }) {
			return rot, sv, nil
		}
	}
	return rot, nil, fmt.Errorf("%w: it has no server %q", ErrNotFound, ref)
}

// Confirmation is what a change that needs a second request answers first.
type Confirmation struct {
	Error   string    `json:"error"`
	Confirm string    `json:"confirm"`
	Expires time.Time `json:"expires"`
	Server  Server    `json:"server"`
}

// change does what ("skip" or "undo") to a server, or with no token says what
// it would do and gives one.
func (s *Service) change(what, id, ref, token string) (Rotation, *Confirmation, error) {
	_, sv, err := s.server(id, ref)
	if err != nil {
		return Rotation{}, nil, err
	}
	msg := fmt.Sprintf("this stops counting %s as a server that needs the old key; nothing changes on it", sv.Dest)
	if sv.Kind == KindElsewhere {
		msg = fmt.Sprintf("this says that you changed the key at %s yourself", sv.Dest)
	}
	if closed(sv.State) {
		return Rotation{}, nil, fmt.Errorf("%w: %s is %s", errConflict, sv.Dest, sv.State)
	}
	if what == "undo" {
		if !sv.canUndo() {
			return Rotation{}, nil, fmt.Errorf("%w: nothing was changed on %s", errConflict, sv.Dest)
		}
		msg = fmt.Sprintf("this puts %s back on the old key and removes the new one there if ferrybox added it", sv.Dest)
	}
	target := fmt.Sprintf("%s %q %d %s", what, id, sv.ID, sv.State)
	ok, err := s.tokens.Take(s.Now(), token, target)
	if err != nil {
		return Rotation{}, nil, err
	}
	if !ok {
		t, exp := s.tokens.Issue(s.Now(), target)
		return Rotation{}, &Confirmation{Error: msg + ". Send the request again with ?confirm=<token>.", Confirm: t, Expires: exp, Server: *sv}, nil
	}
	n := sv.ID
	rot, err := s.launch(id, func(r *run) {
		for _, sv := range r.servers {
			if sv.ID != n {
				continue
			}
			if what == "skip" {
				r.settle(sv, Skipped, "")
				return
			}
			leave, err := s.gate.enter(r.ctx, machine(sv.Address))
			if err != nil {
				return
			}
			defer leave()
			if err := r.undo(sv); err != nil {
				r.fail(sv, err)
			}
		}
	})
	return rot, nil, err
}

// Activity implements activity.Source: rotations being worked on. One that
// waits for the user's edit or an offline server is not listed: it may wait
// for weeks, and what is listed holds up ferrybox's own update.
func (s *Service) Activity() []activity.Item {
	if s.repo == nil {
		return nil
	}
	list, err := s.List()
	if err != nil {
		return nil
	}
	var out []activity.Item
	for _, rot := range list {
		s.mu.Lock()
		ended, recent := s.last[rot.ID]
		s.mu.Unlock()
		if !rot.Running && (!recent || s.Now().Sub(ended) > time.Hour) {
			continue
		}
		it := activity.Item{ID: activity.KindKeyRotation + ":" + rot.ID, Kind: activity.KindKeyRotation, Ref: rot.ID,
			Title: fmt.Sprintf("Rotate %s to %s", rot.OldName, rot.NewName), Started: rot.Created, Updated: rot.Created, Link: "/keys/" + rot.Old}
		left := rot.Left()
		it.Detail = fmt.Sprintf("%d of %d servers done", len(rot.Servers)-left, len(rot.Servers))
		switch {
		case rot.Running && rot.Waiting:
			it.State, it.Detail = activity.Waiting, "ssh asked a question: answer it on Home or with "+cli.Command("prompts")
		case rot.Running:
			it.State = activity.Running
		case rot.State == Cancelled:
			it.State = activity.Stopped
		case left == 0:
			it.State = activity.Done
		default:
			it.State = activity.Stopped
			it.Detail += "; resume it when the others are ready"
		}
		if rot.Running {
			it.Actions = []string{activity.Cancel}
		} else {
			it.Updated = ended
		}
		out = append(out, it)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ID < out[j].ID })
	return out
}

// Act implements activity.Source.
func (s *Service) Act(_ context.Context, id, action string) error {
	rot, ok := strings.CutPrefix(id, activity.KindKeyRotation+":")
	if !ok {
		return activity.ErrUnknown
	}
	if action != activity.Cancel {
		return activity.ErrAction
	}
	_, err := s.Cancel(rot)
	if errors.Is(err, ErrNotFound) {
		return activity.ErrUnknown
	}
	return err
}
