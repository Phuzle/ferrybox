package serversetup

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"
)

// speed is how much faster than ours the tests' clock runs.
const speed = 100

// world is a server for the engine: units, a guard with its timer, and logins
// that can end at any point. Its clock is the engine's.
type world struct {
	mu    sync.Mutex
	epoch time.Time
	look  Look

	units   map[string]*fakeUnit  // by name
	guards  map[string]*fakeGuard // by id
	did     map[string]int        // step: how often its install ran
	state   serverState
	login   bool // a proof works
	noRoot  bool
	down    func() bool // nobody gets in
	install func(step string, attempt int) (took time.Duration, log string, status int)
	already map[string]bool // check.sh says done

	cutAt  spot     // the call at which the connection goes
	before bool     // it goes before the call does anything
	seen   []string // what each call was
	lie    func(op string) error
	opens  int
	wait   int // the guards' own wait, in seconds
}

// spot is the nth time that something happens.
type spot struct {
	what string
	nth  int
}

func (s spot) is(seen []string) bool {
	n := 0
	for _, o := range seen {
		if o == s.what {
			n++
		}
	}
	return n == s.nth && len(seen) > 0 && seen[len(seen)-1] == s.what
}

// spots are the first and second time of everything in seen.
func spots(seen []string) []spot {
	var out []spot
	n := map[string]int{}
	for _, o := range seen {
		if n[o]++; n[o] <= 2 {
			out = append(out, spot{o, n[o]})
		}
	}
	return out
}

type fakeUnit struct {
	u       unitOf
	guarded bool
	ends    time.Time
	log     string
	end     string
}

type fakeGuard struct {
	made   time.Time // the change is there
	until  time.Time
	fails  bool
	state  string // "" while it is open
	why    string
	reason string
}

func newWorld() *world {
	w := &world{epoch: time.Now(), units: map[string]*fakeUnit{}, guards: map[string]*fakeGuard{}, did: map[string]int{}, login: true, already: map[string]bool{}, wait: guardSeconds,
		state: serverState{Format: 1, Applied: []Applied{}}, down: func() bool { return false }}
	w.install = func(step string, _ int) (time.Duration, string, int) {
		return 3 * time.Second, "doing " + step + "\n", 0
	}
	w.look = Look{OS: OS{ID: "ubuntu", Version: "24.04", Name: "Ubuntu 24.04 LTS", Supported: true}, User: "root", Root: true, Sudo: "free", Firewall: "none",
		SSH: SSHFacts{Ports: []int{22}, RootLogin: "yes"}, Reasons: []string{}, Applied: []Applied{}, Steps: map[string]string{},
		Listening: []Listener{{22, "tcp", "sshd"}},
		kept:      lookKept{Machine: "0123456789abcdef", Systemd: true, SSHD: true, Listened: true, UFW: true}}
	return w
}

func (w *world) now() time.Time { return w.epoch.Add(time.Since(w.epoch) * speed) }

func (w *world) set(s *Service) {
	s.Plugins, s.Now, s.hurry = fakeCatalog(), w.now, speed
	s.dial = func(ctx context.Context, wk *work, proved bool) (server, error) {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.down() {
			return nil, &lostError{errors.New("ssh: connect to host vps port 22: Connection refused")}
		}
		w.opens++
		return &fakeServer{w: w}, nil
	}
	s.prove = func(ctx context.Context, wk *work) error {
		w.mu.Lock()
		defer w.mu.Unlock()
		if w.down() || !w.login {
			return errors.New("deploy@vps: Permission denied (publickey)")
		}
		return ctx.Err()
	}
}

type fakeServer struct {
	w    *world
	gone bool
}

func (f *fakeServer) root() bool { return !f.w.noRoot }
func (f *fakeServer) Close()     { f.w.mu.Lock(); f.gone = true; f.w.mu.Unlock() }

// op does one call, or loses the connection before or after it.
func (f *fakeServer) op(ctx context.Context, name string, do func()) error {
	w := f.w
	w.mu.Lock()
	defer w.mu.Unlock()
	lost := &lostError{errors.New("client_loop: send disconnect: Broken pipe")}
	if f.gone || w.down() {
		f.gone = true
		return lost
	}
	if err := ctx.Err(); err != nil {
		f.gone = true
		return &lostError{err}
	}
	w.seen = append(w.seen, name)
	w.settle()
	cut := w.cutAt.is(w.seen)
	if cut && w.before {
		f.gone = true
		return lost
	}
	if w.lie != nil {
		if err := w.lie(name); err != nil {
			f.gone = isLost(err)
			return err
		}
	}
	do()
	if cut {
		f.gone = true
		return lost
	}
	return nil
}

// settle lets the server's time pass.
func (w *world) settle() {
	now := w.now()
	for _, g := range w.guards {
		if g.state == "" && !now.Before(g.until) {
			g.state, g.why = "put_back", "time"
		}
		if g.state == "" && g.fails && !now.Before(g.made) {
			g.state, g.why = "put_back", "failed"
		}
	}
}

func (f *fakeServer) probe(ctx context.Context, c catalog, now time.Time) (Look, error) {
	var l Look
	err := f.op(ctx, "look", func() { l = f.w.look; l.At = now })
	return l, err
}

func (f *fakeServer) start(ctx context.Context, u unitOf, p Plugin, in map[string]string, login string) (started, error) {
	err := f.op(ctx, "start "+u.step, func() {
		w := f.w
		if w.units[u.name()] != nil {
			return
		}
		un := &fakeUnit{u: u, guarded: p.Guarded}
		w.units[u.name()] = un
		if w.already[p.ID] {
			un.ends, un.end = w.now(), "end done"
			return
		}
		took, log, status := w.install(u.step, u.attempt)
		w.did[u.step]++
		un.ends, un.log, un.end = w.now().Add(took), log, fmt.Sprintf("end install %d", status)
		if p.Guarded {
			w.guards[u.guard()] = &fakeGuard{made: un.ends, until: w.now().Add(time.Duration(w.wait) * time.Second), fails: status != 0}
		}
	})
	return started{word: "started"}, err
}

func (f *fakeServer) follow(ctx context.Context, u unitOf, off int64) (part, error) {
	var p part
	err := f.op(ctx, "follow "+u.step, func() {
		un := f.w.units[u.name()]
		if un == nil {
			return
		}
		p = part{there: true, begun: true, active: true, state: "running", size: int64(len(un.log))}
		if !f.w.now().Before(un.ends) {
			p.active, p.state = false, un.end
		}
		p.content = []byte(un.log[min(int(off), len(un.log)):])
		if len(p.content) > partSize {
			p.content = p.content[:partSize]
		}
	})
	return p, err
}

func (f *fakeServer) facts(ctx context.Context, u unitOf) (map[string]string, error) {
	facts := map[string]string{}
	err := f.op(ctx, "facts "+u.step, func() { facts = parseFacts(u.step, f.w.units[u.name()].log) })
	return facts, err
}

func (f *fakeServer) guard(ctx context.Context, u unitOf, cmd string) (guardSaid, error) {
	said := guardSaid{state: "none"}
	err := f.op(ctx, "guard "+cmd+" "+u.step, func() {
		g := f.w.guards[u.guard()]
		if g == nil {
			return
		}
		now := f.w.now()
		if g.state == "" && !now.Before(g.made) {
			switch cmd {
			case "keep":
				g.state = "kept"
			case "put-back":
				g.state, g.why = "put_back", "asked"
			}
		}
		switch {
		case g.state != "":
			said = guardSaid{state: g.state, why: g.why}
		case now.Before(g.made):
			said = guardSaid{state: "changing"}
		default:
			said = guardSaid{state: "waiting", left: int(g.until.Sub(now).Seconds())}
		}
	})
	return said, err
}

func (f *fakeServer) readState(ctx context.Context) (serverState, error) {
	var st serverState
	err := f.op(ctx, "read", func() { st = f.w.state; st.Applied = append([]Applied{}, st.Applied...) })
	return st, err
}

func (f *fakeServer) writeState(ctx context.Context, st serverState) error {
	return f.op(ctx, "write", func() { f.w.state = st })
}

// kept says whether a guarded step's change is on the server for good, and
// open whether that is still undecided.
func (w *world) kept(step string) (kept, open bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.settle()
	for id, g := range w.guards {
		if strings.Contains(id, "-"+step+"-") {
			kept = kept || g.state == "kept"
			open = open || g.state == ""
		}
	}
	return kept, open
}

func (w *world) calls() []string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]string{}, w.seen...)
}
