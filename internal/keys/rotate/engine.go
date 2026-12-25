package rotate

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// maxAtOnce is how many servers ferrybox logs in to at once, over all
// rotations and previews. On one address it logs in one at a time, so a
// server's MaxAuthTries, MaxStartups or fail2ban does not turn on the user.
const maxAtOnce = 4

// errHalt is what a test's hook returns to stop dead between two steps, as
// if the daemon had been killed: nothing more is saved.
var errHalt = errors.New("halted by a test")

// gate limits the logins.
type gate struct {
	sem   chan struct{}
	mu    sync.Mutex
	locks map[string]chan struct{}
}

func newGate() *gate {
	return &gate{sem: make(chan struct{}, maxAtOnce), locks: map[string]chan struct{}{}}
}

// enter waits for its turn on address, then for a free slot (in that order:
// a server that is waited for must not hold a slot).
func (g *gate) enter(ctx context.Context, address string) (leave func(), err error) {
	g.mu.Lock()
	l := g.locks[address]
	if l == nil {
		l = make(chan struct{}, 1)
		g.locks[address] = l
	}
	g.mu.Unlock()
	select {
	case l <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	select {
	case g.sem <- struct{}{}:
	case <-ctx.Done():
		<-l
		return nil, ctx.Err()
	}
	return func() { <-g.sem; <-l }, nil
}

// machine is the host and port in a Server's Address.
func machine(address string) string {
	a, _, _ := strings.Cut(address, " via ")
	return a[strings.LastIndex(a, "@")+1:]
}

// run is one stretch of work on a rotation.
type run struct {
	s        *Service
	id       string
	old, new keys.Key
	// ctx ends when the user cancels or the daemon stops; hard only when
	// the daemon stops. The guarded removal uses hard: cancelling lets it
	// come to its end, which is at most a minute away.
	ctx, hard context.Context
	cancel    context.CancelFunc

	mu      sync.Mutex
	servers []*Server
	asks    map[*sshm.AskpassRun]bool
	halted  bool
	removed []*Server // the old line went in this run
}

// step saves that sv is about to do state, so a stop is understood later.
func (r *run) step(sv *Server, state string) error {
	if err := r.ctx.Err(); err != nil {
		return err
	}
	r.mu.Lock()
	sv.State, sv.Step, sv.Detail = state, state, ""
	err := r.s.repo.save(context.WithoutCancel(r.hard), r.id, sv)
	r.mu.Unlock()
	if err != nil {
		return fmt.Errorf("ferrybox could not save its place, so it stopped here: %w", err)
	}
	return r.at("before " + state)
}

// at is where tests stop the engine.
func (r *run) at(point string) error {
	if r.s.hook == nil {
		return nil
	}
	err := r.s.hook(point)
	if errors.Is(err, errHalt) {
		r.mu.Lock()
		r.halted = true
		r.mu.Unlock()
	}
	return err
}

// settle saves how sv ended up.
func (r *run) settle(sv *Server, state, detail string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.halted {
		return
	}
	sv.State, sv.Detail = state, detail
	if err := r.s.repo.save(context.WithoutCancel(r.hard), r.id, sv); err != nil {
		r.s.log.Error("rotation: cannot save a server's state", "rotation", r.id, "server", sv.Dest, "state", state, "err", err)
	}
	r.s.log.Info("rotation", "rotation", r.id, "server", sv.Dest, "state", state, "detail", detail)
}

// fail settles sv with what err means.
func (r *run) fail(sv *Server, err error) {
	var hk *keys.HostKeyChangedError
	msg := strings.TrimPrefix(err.Error(), "keys: ")
	switch {
	case errors.Is(err, errHalt):
	case errors.Is(err, keys.ErrLinked), errors.Is(err, keys.ErrForced), errors.Is(err, keys.ErrMixed), errors.Is(err, keys.ErrOwner):
		r.settle(sv, ByHand, msg)
	case errors.As(err, &hk):
		r.settle(sv, Failed, msg)
	case r.ctx.Err() != nil:
		r.settle(sv, Stopped, "stopped before it was finished; resume to look at the server and go on")
	case sshm.Classify(err.Error()) == "unreachable":
		r.settle(sv, Offline, msg)
	default:
		r.settle(sv, Failed, msg)
	}
}

// remote is the user's own way in, with questions held for the user.
func (r *run) remote(dest string, extra ...string) (keys.Remote, func()) {
	remote := r.s.Remote
	remote.Args = append(slices.Clone(remote.Args), extra...)
	return r.asking(remote, dest)
}

// asking sends the questions of one ssh of remote (a password, a jump host's
// passphrase) to the user.
func (r *run) asking(remote keys.Remote, dest string) (keys.Remote, func()) {
	ask := r.s.Askpass.Prepare(dest, "key rotate "+r.old.Name)
	remote.Env = append(slices.Clone(remote.Env), ask.Env()...)
	remote.Started = ask.Started
	remote.Exited = func() { ask.Done(false) }
	r.mu.Lock()
	r.asks[ask] = true
	r.mu.Unlock()
	return remote, func() {
		r.mu.Lock()
		delete(r.asks, ask)
		r.mu.Unlock()
	}
}

// proofRun is a proof whose jump hosts may ask the user questions.
type proofRun struct {
	r *run
	p *proof
}

func (r *run) proof(ctx context.Context, k keys.Key, dest string) (*proofRun, error) {
	p, err := newProof(ctx, r.s.m, k, dest, r.s.Remote)
	if err != nil {
		return nil, err
	}
	return &proofRun{r, p}, nil
}

func (pr *proofRun) remote() (keys.Remote, func()) { return pr.r.asking(pr.p.remote, pr.p.dest) }

func (pr *proofRun) login(ctx context.Context) error {
	remote, done := pr.remote()
	defer done()
	return pr.p.login(ctx, remote)
}

func (pr *proofRun) close() { pr.p.Close() }

// plainOptions keep the user's own way in to one login that runs one command.
var plainOptions = []string{"-o", "ClearAllForwardings=yes", "-o", "RemoteCommand=none", "-o", "PermitLocalCommand=no", "-o", "ConnectTimeout=10"}

// work goes through the servers: first every server gets the new key, proved
// and in use; then the old lines go, where nothing needs them any more.
func (r *run) work() {
	defer r.tryOld()
	var wg sync.WaitGroup
	for _, group := range r.accounts() {
		wg.Go(func() {
			for _, sv := range group {
				leave, err := r.s.gate.enter(r.ctx, machine(sv.Address))
				if err != nil {
					return // cancelled before its turn: the row stays as it was
				}
				if err := r.prepare(sv); err != nil {
					r.fail(sv, err)
				}
				leave()
			}
		})
	}
	wg.Wait()
	for r.ctx.Err() == nil {
		var next []*Server
		for _, sv := range r.servers {
			if sv.State != Ready {
				continue
			}
			if why := r.blocked(sv); why != "" {
				if sv.Detail != why {
					r.settle(sv, Ready, why)
				}
				continue
			}
			if sv.fileID != "" && slices.ContainsFunc(next, func(o *Server) bool { return o.fileID == sv.fileID }) {
				continue // the same authorized_keys: after the other one
			}
			next = append(next, sv)
		}
		if len(next) == 0 {
			return
		}
		for _, sv := range next {
			wg.Go(func() {
				leave, err := r.s.gate.enter(r.ctx, machine(sv.Address))
				if err != nil {
					return
				}
				defer leave()
				if err := r.remove(sv); err != nil {
					r.fail(sv, err)
				}
			})
		}
		wg.Wait()
		r.mu.Lock()
		halted := r.halted
		r.mu.Unlock()
		if halted {
			return
		}
	}
}

// accounts groups the open servers that share one authorized_keys, as far as
// the last look showed: two addresses may lead to one account, which gets one
// login at a time.
func (r *run) accounts() [][]*Server {
	var out [][]*Server
	at := map[string]int{}
	for _, sv := range r.servers {
		if closed(sv.State) || sv.State == Elsewhere {
			continue
		}
		if i, ok := at[sv.fileID]; ok && sv.fileID != "" {
			out[i] = append(out[i], sv)
			continue
		}
		at[sv.fileID] = len(out)
		out = append(out, []*Server{sv})
	}
	return out
}

// blocked says why the old line must stay on sv for now, "" if it may go.
func (r *run) blocked(sv *Server) string {
	for _, o := range r.servers {
		if o == sv || closed(o.State) || o.State == Elsewhere {
			continue
		}
		if sv.fileID != "" && o.fileID == sv.fileID && o.State != Ready {
			return fmt.Sprintf("waits for %s, which seems to have the same authorized_keys; if it is another server, or gone, skip it: keys rotate -skip %s %s", o.Dest, o.Dest, r.old.Name)
		}
		if slices.Contains(o.Jumps, sv.Address) {
			return fmt.Sprintf("waits for %s, which is reached through it", o.Dest)
		}
	}
	return ""
}

// prepare gives sv the new key, proves it and points the hosts at it. Every
// part looks at what is there first, so it can run again after any stop.
func (r *run) prepare(sv *Server) error {
	r.mu.Lock()
	sv.Attempts++
	sv.Warning = ""
	r.mu.Unlock()
	if err := r.waitOutGuard(sv); err != nil {
		return err
	}
	if err := r.step(sv, Installing); err != nil {
		return err
	}
	pr, err := r.proof(r.ctx, r.new, sv.Dest)
	if err != nil {
		return err
	}
	defer pr.close()
	facts, err := r.add(sv, pr)
	if err != nil {
		return err
	}
	if facts.Old == 0 && facts.New == 0 && !sv.Added {
		using, _, err := r.usingOld(sv)
		if err != nil {
			return err
		}
		if len(using) == 0 {
			r.dropHosts(sv)
			r.settle(sv, Done, "the old key was not there")
			return nil
		}
		r.settle(sv, ByHand, "neither key is in ~/.ssh/authorized_keys there, although "+hostNames(using)+" names the old one; the server may read keys from somewhere else")
		return nil
	}
	if err := r.at("after " + Installing); err != nil {
		return err
	}
	if err := r.step(sv, Proving); err != nil {
		return err
	}
	if err := pr.login(r.ctx); err != nil {
		return fmt.Errorf("a login with only the new key did not work, so the old one stays: %w", err)
	}
	if err := r.s.m.Repo.AddHost(r.new.ID, sv.Dest); err != nil {
		return err
	}
	if err := r.at("after " + Proving); err != nil {
		return err
	}
	if err := r.step(sv, Switching); err != nil {
		return err
	}
	if err := r.switchHosts(sv); err != nil {
		return err
	}
	if err := r.at("after " + Switching); err != nil {
		return err
	}
	return r.readyOrEdit(sv)
}

// add puts the new key's line on sv.
func (r *run) add(sv *Server, pr *proofRun) (keys.RotateFacts, error) {
	type way func() (keys.InstallResult, keys.RotateFacts, error)
	add := func(remote keys.Remote, done func()) (keys.InstallResult, keys.RotateFacts, error) {
		defer done()
		return remote.RotateAdd(r.ctx, r.old, r.new, sv.Dest)
	}
	mine := func() (keys.InstallResult, keys.RotateFacts, error) { return add(r.remote(sv.Dest, plainOptions...)) }
	withNew := func() (keys.InstallResult, keys.RotateFacts, error) { return add(pr.remote()) }
	// The host may point at the new key already while the server has lost
	// that key's line.
	withOld := func() (keys.InstallResult, keys.RotateFacts, error) {
		old, err := r.proof(r.ctx, r.old, sv.Dest)
		if err != nil {
			return "", keys.RotateFacts{}, err
		}
		defer old.close()
		return add(old.remote())
	}
	// Where the new key may be already, it goes first: the old one may be
	// gone. Elsewhere it would only be a refused login.
	ways := []way{mine}
	if sv.touched {
		ways = []way{withNew, mine, withOld}
	}
	wasTouched := sv.touched
	r.mu.Lock()
	sv.touched = true
	err := r.s.repo.save(context.WithoutCancel(r.hard), r.id, sv)
	r.mu.Unlock()
	if err != nil {
		return keys.RotateFacts{}, err
	}
	var res keys.InstallResult
	var facts keys.RotateFacts
	for i, w := range ways {
		var e error
		if res, facts, e = w(); e == nil {
			err = nil
			break
		}
		if i < 2 { // the user's own way in says it best
			err = e
		}
		if sshm.Classify(e.Error()) != "auth_failed" || r.ctx.Err() != nil {
			break
		}
	}
	if err != nil {
		return facts, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	// A line of a key this rotation made can only be there through it,
	// also when ferrybox stopped before it could note that.
	if res == keys.Added || res == keys.Present && wasTouched && r.s.madeNew(r.id) {
		sv.Added = true
	}
	if res == keys.Absent {
		sv.Added = false
	}
	sv.fileID = facts.FileID
	return facts, r.s.repo.save(context.WithoutCancel(r.hard), r.id, sv)
}

// usingOld are the names in the ssh configuration, as it is now, that lead to
// sv and still name the old key: ferrybox's own hosts and the user's.
func (r *run) usingOld(sv *Server) (own, users []HostRef, err error) {
	hosts, err := r.s.names()
	if err != nil {
		return nil, nil, err
	}
	f, err := newFinder(r.s.Remote, r.s.Paths.Home, r.old)
	if err != nil {
		return nil, nil, err
	}
	return usingOld(r.ctx, f, hosts, sv)
}

func usingOld(ctx context.Context, f *finder, hosts []sshm.Host, sv *Server) (own, users []HostRef, err error) {
	var dests []string
	refs := map[string]HostRef{}
	for _, h := range hosts {
		refs[h.Name] = hostRef(h)
		dests = append(dests, h.Name)
	}
	known := map[string]bool{}
	for _, h := range sv.Hosts {
		known[h.Name] = true
		if _, ok := refs[h.Name]; !ok && h.Source == "" { // an address
			dests = append(dests, h.Name)
		}
	}
	all := f.resolveAll(ctx, dests)
	for _, d := range dests {
		x := all[d]
		if x == nil {
			if known[d] || sv.Dest == d {
				return nil, nil, fmt.Errorf("ssh cannot read the settings of %s", d)
			}
			continue
		}
		if !x.namesOld || x.address != sv.Address && !known[d] {
			continue
		}
		ref, ok := refs[d]
		if !ok {
			ref = HostRef{Name: d}
		}
		if ref.Source == string(sshm.FromFerrybox) {
			own = append(own, ref)
		} else {
			users = append(users, ref)
		}
	}
	return own, users, nil
}

// switchHosts points ferrybox's hosts for sv at the new key, and logs in
// through each as the user would. A host that does not work gets its lines
// back.
func (r *run) switchHosts(sv *Server) error {
	own, _, err := r.usingOld(sv)
	if err != nil {
		return err
	}
	for _, h := range own {
		if err := r.repoint(sv, h.Name); err != nil {
			return err
		}
		if err := r.at("switched a host"); err != nil {
			return err
		}
	}
	// Every host switched, now or before a stop.
	for name := range sv.saved {
		remote, done := r.remote(name, append(slices.Clone(plainOptions), "-o", "ControlPath=none", "-o", "PreferredAuthentications=publickey")...)
		_, err := remote.RotateLook(r.ctx, r.old, r.new, name)
		done()
		if err != nil {
			if r.ctx.Err() != nil {
				return err
			}
			back := r.unpoint(sv, name)
			return errors.Join(fmt.Errorf("ssh %s did not work with the new key, so its old settings are back: %w", name, err), back)
		}
	}
	return nil
}

// readyOrEdit settles sv: ready, or waiting for the user's own edit.
func (r *run) readyOrEdit(sv *Server) error {
	own, users, err := r.usingOld(sv)
	if err != nil {
		return err
	}
	if left := append(own, users...); len(left) > 0 {
		r.settle(sv, NeedsEdit, r.editText(sv, left))
		return nil
	}
	r.settle(sv, Ready, "")
	return nil
}

func hostNames(hosts []HostRef) string {
	var out []string
	for _, h := range hosts {
		out = append(out, h.Name)
	}
	return strings.Join(out, ", ")
}

// editText tells the user what to change in their own configuration.
func (r *run) editText(sv *Server, left []HostRef) string {
	file, err := keys.IdentityFile(r.s.Paths.Home, r.new)
	if err != nil {
		file = "(the new key's file: " + err.Error() + ")"
	}
	var b strings.Builder
	b.WriteString("the new key works here. The old one stays until your ssh config no longer names it for ")
	for i, h := range left {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(h.Name)
		if h.File != "" {
			fmt.Fprintf(&b, " (%s:%d)", h.File, h.Line)
		}
	}
	b.WriteString(". Its lines should be")
	if opts, err := sshm.IdentityOptions(file, r.s.AgentSocket); err == nil {
		for _, o := range opts {
			b.WriteString("\n  " + o.String())
		}
	}
	fmt.Fprintf(&b, "\nThen resume. If the old key has leaked, do not wait: \"keys uninstall %s %s\" removes it now, and %s stops working until you edit it",
		r.old.Name, sv.Dest, hostNames(left))
	return b.String()
}

// remove takes the old line out of sv, from inside a login that only the new
// key could open.
func (r *run) remove(sv *Server) error {
	// The configuration may have changed since; no host may be cut off.
	own, users, err := r.usingOld(sv)
	if err != nil {
		return err
	}
	if left := append(own, users...); len(left) > 0 {
		r.settle(sv, NeedsEdit, r.editText(sv, left))
		return nil
	}
	pr, err := r.proof(r.ctx, r.new, sv.Dest)
	if err != nil {
		return err
	}
	defer pr.close()
	if err := r.step(sv, Removing); err != nil {
		return err
	}
	if err := r.guarded(pr, r.old, r.new, sv.Dest); err != nil {
		if errors.Is(err, keys.ErrPutBack) && r.hard.Err() == nil {
			return errors.Join(err, r.backIfRefused(pr, sv))
		}
		return err
	}
	if err := r.at("after " + Removing); err != nil {
		return err
	}
	r.dropHosts(sv)
	r.settle(sv, Done, "")
	r.mu.Lock()
	r.removed = append(r.removed, sv)
	r.mu.Unlock()
	return nil
}

// backIfRefused gives sv's hosts their old settings back when the server does
// not take the new key any more, so ssh works for the user meanwhile.
func (r *run) backIfRefused(pr *proofRun, sv *Server) error {
	if err := pr.login(r.hard); err == nil || sshm.Classify(err.Error()) != "auth_failed" {
		return nil
	}
	var errs []error
	for name := range sv.saved {
		errs = append(errs, r.unpoint(sv, name))
	}
	return errors.Join(errs...)
}

// guarded removes gone's line from dest, in a login proved to use stays.
func (r *run) guarded(pr *proofRun, gone, stays keys.Key, dest string) error {
	before := pr.p.signed.Load()
	remote, done := pr.remote()
	defer done()
	_, err := remote.RotateRemove(r.hard, gone, stays, dest, keys.Guard{
		Seconds: r.s.guardSeconds,
		Proved:  func() bool { return pr.p.signed.Load() > before },
		Fresh: func(ctx context.Context) error {
			if err := r.at("while " + Removing); err != nil {
				return err
			}
			return pr.login(ctx)
		},
	})
	if errors.Is(err, keys.ErrUnknownEnd) && r.hard.Err() == nil {
		return fmt.Errorf("the server puts %s's line back within about a minute unless it got ferrybox's last word; resume, and ferrybox waits for that and looks again: %w", gone.Name, err)
	}
	return err
}

// waitOutGuard is for a server whose last removal may have ended unheard. Its
// guard may still put the line back, so one that is gone now may not stay so.
// It comes before the next step is saved: a stop during the wait must not
// forget the removal. sv.Updated is when that ended for ferrybox, or later.
func (r *run) waitOutGuard(sv *Server) error {
	if sv.Step != Removing && sv.Step != Undoing || sv.State == Undone {
		return nil
	}
	limit := keys.GuardTime(r.s.guardSeconds)
	until := sv.Updated.Add(limit)
	if !r.s.Now().Before(until) {
		return nil
	}
	remote, done := r.remote(sv.Dest, plainOptions...)
	facts, err := remote.RotateLook(r.ctx, r.old, r.new, sv.Dest)
	done()
	lines := facts.Old
	if sv.Step == Undoing {
		lines = facts.New
	}
	if err == nil && lines > 0 {
		return nil // back already, or never gone
	}
	// By the clock, which goes on while this computer sleeps, but no more
	// rounds than that: the clock may be set back.
	for i := time.Duration(0); i < limit/time.Second && r.s.Now().Before(until); i++ {
		if err := r.at("waiting for the guard"); err != nil {
			return err
		}
		select {
		case <-time.After(time.Second):
		case <-r.ctx.Done():
			return r.ctx.Err()
		}
	}
	return nil
}

// dropHosts notes that the old key is no longer on sv.
func (r *run) dropHosts(sv *Server) {
	names := []string{sv.Dest}
	for _, h := range sv.Hosts {
		names = append(names, h.Name)
	}
	// Other names of the same login it was installed by.
	if f, err := newFinder(r.s.Remote, r.s.Paths.Home, r.old); err == nil {
		if k, err := r.s.m.Repo.Get(r.old.ID); err == nil {
			for d, x := range f.resolveAll(r.hard, k.Hosts) {
				if x.address == sv.Address {
					names = append(names, d)
				}
			}
		}
	}
	for _, n := range names {
		if err := r.s.m.Repo.RemoveHost(r.old.ID, n); err != nil && !errors.Is(err, keys.ErrNotFound) {
			r.s.log.Warn("rotation: cannot update the old key's hosts", "host", n, "err", err)
		}
	}
}

// tryOld tries the old key alone on the servers it was removed from. A
// refused login counts against this computer there (fail2ban, and sshd's own
// PerSourcePenalties since OpenSSH 9.8), so this comes after everything else,
// once per server.
func (r *run) tryOld() {
	for _, sv := range r.removed {
		if r.ctx.Err() != nil {
			return
		}
		pr, err := r.proof(r.ctx, r.old, sv.Dest)
		if err != nil {
			continue // not a key ferrybox can use
		}
		leave, err := r.s.gate.enter(r.ctx, machine(sv.Address))
		if err != nil {
			pr.close()
			return
		}
		ctx, cancel := context.WithTimeout(r.ctx, 30*time.Second)
		err = pr.login(ctx)
		cancel()
		leave()
		pr.close()
		warning := ""
		switch {
		case err == nil:
			warning = "the old key still gets in here: the server also reads it from somewhere other than ~/.ssh/authorized_keys"
		case sshm.Classify(err.Error()) != "auth_failed":
			warning = "the old key's line is gone, but ferrybox could not check that the server refuses it now"
		}
		if warning != "" {
			r.mu.Lock()
			sv.Warning = warning
			r.mu.Unlock()
			r.settle(sv, Done, "")
		}
	}
}

// oldLineThere is for an old key ferrybox cannot log in with: the hosts must
// not go back to a key whose line is gone.
func (r *run) oldLineThere(sv *Server) error {
	pr, err := r.proof(r.ctx, r.new, sv.Dest)
	if err != nil {
		return err
	}
	defer pr.close()
	remote, done := pr.remote()
	defer done()
	facts, err := remote.RotateLook(r.ctx, r.old, r.new, sv.Dest)
	if err != nil {
		return err
	}
	if facts.Old == 0 {
		return errors.New("the old key's line is no longer there, so nothing was undone")
	}
	return nil
}

// undo puts sv back on the old key: the hosts' lines, then the new key's line
// goes the same guarded way, if ferrybox added it.
func (r *run) undo(sv *Server) error {
	if err := r.waitOutGuard(sv); err != nil {
		return err
	}
	if err := r.step(sv, Undoing); err != nil {
		return err
	}
	pr, err := r.proof(r.ctx, r.old, sv.Dest)
	proved := err == nil
	if proved {
		defer pr.close()
		if err := pr.login(r.ctx); err != nil {
			return fmt.Errorf("a login with only the old key did not work, so nothing was undone: %w", err)
		}
	} else if err := r.oldLineThere(sv); err != nil {
		return err
	}
	for name := range sv.saved {
		if err := r.unpoint(sv, name); err != nil {
			return err
		}
	}
	if err := r.at("after unpointing"); err != nil {
		return err
	}
	if !sv.Added {
		r.settle(sv, Undone, "back on the old key; the new key's line was not ferrybox's, so it stays")
		return nil
	}
	if !proved {
		r.settle(sv, Undone, "back on the old key; the new key stays on the server too, because ferrybox cannot log in with the old one to prove it works")
		return nil
	}
	if err := r.guarded(pr, r.new, r.old, sv.Dest); err != nil {
		return err
	}
	if err := r.s.m.Repo.RemoveHost(r.new.ID, sv.Dest); err != nil {
		return err
	}
	r.mu.Lock()
	sv.Added = false
	r.mu.Unlock()
	r.settle(sv, Undone, "back on the old key; resume rotates it again, skip leaves it so")
	return nil
}
