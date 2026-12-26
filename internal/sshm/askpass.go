package sshm

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/Phuzle/ferrybox/internal/cli"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/setup"
)

// Askpass makes ferrybox the SSH_ASKPASS helper of the ssh runs the daemon
// starts (forwards...). Each such ssh is registered (Prepare, Started); the
// helper ssh runs (ferrybox itself, with FERRYBOX_ASKPASS=1) asks the
// daemon over its unix socket, and the daemon answers only a helper whose
// parent is an ssh at or under a registered one, found from the kernel's
// peer pid of the socket. Host and job come from that registration, never
// from the request.
//
// When such an ssh asks something:
//
//   - its host's password question, asked by the registered ssh itself and
//     naming the user and host ssh -G gives for it, is answered with the
//     host's saved password (secret store, see SavePassword), once per ssh.
//     A saved password a server refused is not offered again until another
//     one is saved;
//   - anything else (a jump host's password, a passphrase, a new host key)
//     is held: a pending prompt (GET /v1/prompts), a desktop notification,
//     and the ssh waits until the user answers (ferrybox prompts answer),
//     dismisses it, or HoldFor passes (by the wall clock). A dismissed or
//     expired prompt fails the ssh, and the same question for that host
//     then fails at once until HoldFor passes.
//
// A password is never in argv or the environment.
type Askpass struct {
	// OpenStore opens the secret store; nil means keys.OpenStore.
	OpenStore func(dir string) (store.Store, error)
	// Notify gets a notify.PromptWaiting event for each held prompt; nil
	// means a desktop alert only (notify.AlertOnly).
	Notify notify.Poster
	// HoldFor is how long a prompt waits for the user; 0 means the
	// hold_for setting in config.json.
	HoldFor time.Duration
	// Executable is the helper program; "" means this program.
	Executable string
	// Now is the wall clock (tests); nil means time.Now.
	Now func() time.Time
	// Settings is `ssh -G host` (to know which user and host a password
	// question must name); nil runs ssh -G.
	Settings func(ctx context.Context, host string) (map[string]string, error)
	// SweepEvery is how often held prompts are checked against the wall
	// clock (timers stop while the Mac sleeps); 0 means 30 s.
	SweepEvery time.Duration

	// peer finds the registered ssh a socket client runs under, and
	// whether it is that ssh's own helper (direct) or a hop's (a
	// ProxyJump's ssh); nil means whoAsks. Tests replace it.
	peer func(c net.Conn) (sshPID int, direct bool, err error)

	mu        sync.Mutex
	ctx       context.Context
	st        store.Store
	log       *slog.Logger
	sock      string
	runs      map[int]*AskpassRun  // registered ssh processes, by pid
	prompts   map[string]*prompt   // by ID
	dismissed map[string]time.Time // dismissKey -> until (wall clock)
	refused   map[string][32]byte  // host -> hash of the saved password a server refused
}

var (
	_ daemon.Service = (*Askpass)(nil)
	_ daemon.Router  = (*Askpass)(nil)
)

// DefaultHoldFor is how long a prompt waits when nothing says otherwise.
const DefaultHoldFor = 12 * time.Hour

// PromptKind says what ssh asked for.
type PromptKind string

const (
	KindPassword   PromptKind = "password"   // a login password
	KindPassphrase PromptKind = "passphrase" // a key's passphrase
	KindHostKey    PromptKind = "host_key"   // trust an unknown host key? (yes/no/fingerprint)
	KindConfirm    PromptKind = "confirm"    // a yes/no question (SSH_ASKPASS_PROMPT=confirm)
	KindOther      PromptKind = "other"      // anything else, e.g. a one-time code
)

// ClassifyPrompt says what kind of question ssh's prompt text is.
// askpassPrompt is ssh's SSH_ASKPASS_PROMPT ("confirm", "none" or "").
func ClassifyPrompt(text, askpassPrompt string) PromptKind {
	t := strings.ToLower(text)
	switch {
	case strings.Contains(t, "continue connecting") || strings.Contains(t, "(yes/no"):
		return KindHostKey
	case askpassPrompt == "confirm":
		return KindConfirm
	case strings.Contains(t, "passphrase"):
		return KindPassphrase
	case strings.Contains(t, "password"):
		return KindPassword
	}
	return KindOther
}

// The prompts ssh writes for a login password: "user@host's password: "
// and, for keyboard-interactive, "(user@host) Password: ". The host is the
// HostName (or HostKeyAlias); a user may hold @, a host may not.
var (
	passwordPromptRE = regexp.MustCompile(`^(\S+)@([^@\s]+)'s password: ?$`)
	kbdPromptRE      = regexp.MustCompile(`^\((\S+)@([^@\s)]+)\) Password: ?$`)
)

// PromptTarget is the user and host a password prompt names ("", "" if it
// names none).
func PromptTarget(text string) (user, host string) {
	if m := passwordPromptRE.FindStringSubmatch(text); m != nil {
		return m[1], m[2]
	}
	if m := kbdPromptRE.FindStringSubmatch(text); m != nil {
		return m[1], m[2]
	}
	return "", ""
}

// cleanPrompt makes text sent by a server safe to show in a terminal:
// control characters (ESC sequences, bidi marks...) become ?, except
// newlines; tabs become spaces.
func cleanPrompt(text string) string {
	return strings.Map(func(r rune) rune {
		switch {
		case r == '\n':
			return r
		case r == '\t':
			return ' '
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r) || r == unicode.ReplacementChar:
			return '?'
		}
		return r
	}, text)
}

// Prompt states.
const (
	StatePending   = "pending"
	StateAnswered  = "answered"
	StateDismissed = "dismissed"
	StateExpired   = "expired"
	StateStopped   = "stopped" // the daemon is stopping
)

type prompt struct {
	PromptView
	tokens   [][]byte // one per waiting helper; needed to read the answer
	answer   []byte
	done     chan struct{}
	saveable bool // a password the host's own ssh asked for its own user and host
	saving   bool // an answer is being saved: not dismissed or expired meanwhile
	target   string
	askers   map[*AskpassRun]bool
}

// PromptView is a prompt as GET /v1/prompts shows it. It never holds the
// answer.
type PromptView struct {
	ID      string     `json:"id"`
	Host    string     `json:"host"`
	Job     string     `json:"job"`
	Kind    PromptKind `json:"kind"`
	Text    string     `json:"text"`
	State   string     `json:"state"`
	Created time.Time  `json:"created"`
	Expires time.Time  `json:"expires"`
	// Note says why the saved password was not used, or who asks.
	Note string `json:"note,omitempty"`
}

func (a *Askpass) Name() string { return "askpass" }

// now is the wall clock, without the monotonic reading (which stops
// while the machine sleeps).
func (a *Askpass) now() time.Time {
	if a.Now != nil {
		return a.Now().Round(0)
	}
	return time.Now().Round(0)
}

// Start implements daemon.Service.
func (a *Askpass) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	ws := h.Workspace()
	open := a.OpenStore
	if open == nil {
		open = keys.OpenStore
	}
	st, err := open(ws.Dir)
	if err != nil {
		return nil, fmt.Errorf("askpass: secret store: %w", err)
	}
	if a.HoldFor == 0 {
		a.HoldFor = DefaultHoldFor
		if cfg, err := daemon.LoadConfig(ws.ConfigPath()); err == nil {
			a.SettingsChanged(cfg)
		}
	}
	if a.Executable == "" {
		// The real binary, never an fbx link: ssh runs it as SSH_ASKPASS.
		exe, err := setup.Self()
		if err != nil {
			return nil, fmt.Errorf("askpass: %w", err)
		}
		a.Executable = exe
	}
	if a.Notify == nil {
		a.Notify = notify.AlertOnly{Alerter: notify.Desktop()}
	}
	if a.Settings == nil {
		a.Settings = func(ctx context.Context, host string) (map[string]string, error) {
			return SSHSettings(ctx, "", host)
		}
	}
	every := a.SweepEvery
	if every <= 0 {
		every = 30 * time.Second
	}
	sctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	a.mu.Lock()
	a.ctx, a.st, a.log, a.sock = sctx, st, h.Logger(), ws.SocketPath()
	a.runs, a.prompts, a.dismissed, a.refused = map[int]*AskpassRun{}, map[string]*prompt{}, map[string]time.Time{}, map[string][32]byte{}
	a.mu.Unlock()
	go func() {
		t := time.NewTicker(every)
		defer t.Stop()
		for {
			select {
			case <-sctx.Done():
				return
			case <-t.C:
				a.sweep()
			}
		}
	}()
	return func(context.Context) error {
		cancel()
		a.mu.Lock()
		defer a.mu.Unlock()
		for _, p := range a.prompts {
			a.finish(p, StateStopped, nil)
		}
		return nil
	}, nil
}

// SettingsChanged implements daemon.SettingsUser: questions asked from now on
// are held for c's hold_for. The ones that wait already keep their time.
func (a *Askpass) SettingsChanged(c daemon.Config) {
	d := DefaultHoldFor
	if c.HoldFor != "" {
		var err error
		if d, err = time.ParseDuration(c.HoldFor); err != nil || d <= 0 {
			return
		}
	}
	a.mu.Lock()
	a.HoldFor = d
	a.mu.Unlock()
}

// sweep expires the prompts whose time has passed on the wall clock.
func (a *Askpass) sweep() {
	a.mu.Lock()
	defer a.mu.Unlock()
	now := a.now()
	for _, p := range a.prompts {
		if p.State == StatePending && !p.saving && !now.Before(p.Expires) {
			a.dismissed[dismissKey(p.Host, p.Kind, p.target)] = now.Add(a.HoldFor)
			a.finish(p, StateExpired, nil)
		}
	}
}

// AskpassRun is one ssh the daemon runs with askpass: Prepare it, give the
// ssh its Env, then call Started with the ssh's pid and Done when it has
// exited. A nil *AskpassRun (from a nil *Askpass) does nothing.
type AskpassRun struct {
	a         *Askpass
	host, job string
	pid       int
	gave      *[32]byte // hash of the saved password this ssh got
	target    map[string]string
	startID   int64 // the ssh's kernel start stamp (see procStat)
}

// Prepare registers an ssh about to run for host (a Host alias) and job
// (shown to the user, e.g. "forward 3").
func (a *Askpass) Prepare(host, job string) *AskpassRun {
	if a == nil {
		return nil
	}
	oneLine := func(s string) string { return cleanPrompt(strings.ReplaceAll(s, "\n", " ")) }
	return &AskpassRun{a: a, host: oneLine(host), job: oneLine(job)}
}

// Env is what to add to the ssh's environment so its questions come to
// ferrybox: SSH_ASKPASS (this program), SSH_ASKPASS_REQUIRE=force and the
// daemon's socket. It holds no secret. ssh must not get BatchMode=yes,
// which turns askpass off.
func (r *AskpassRun) Env() []string {
	if r == nil {
		return nil
	}
	r.a.mu.Lock()
	sock := r.a.sock
	r.a.mu.Unlock()
	return []string{
		"SSH_ASKPASS=" + r.a.Executable,
		"SSH_ASKPASS_REQUIRE=force",
		AskpassEnv + "=1",
		AskpassSocketEnv + "=" + sock,
	}
}

// Started records the ssh's pid and start stamp: only helpers under that
// very process are answered (a later process given the same pid is not).
func (r *AskpassRun) Started(pid int) {
	if r == nil || pid <= 0 {
		return
	}
	info, err := procInfo(pid)
	r.a.mu.Lock()
	defer r.a.mu.Unlock()
	if r.a.runs == nil {
		return
	}
	if err != nil {
		if r.a.log != nil {
			r.a.log.Warn("askpass: cannot identify the ssh; its questions will not be answered", "pid", pid, "err", err)
		}
		return
	}
	r.pid, r.startID = pid, info.startID
	r.a.runs[pid] = r
}

// Waiting reports whether the ssh is waiting on a prompt held for the
// user.
func (r *AskpassRun) Waiting() bool {
	if r == nil {
		return false
	}
	r.a.mu.Lock()
	defer r.a.mu.Unlock()
	for _, p := range r.a.prompts {
		if p.State == StatePending && p.askers[r] {
			return true
		}
	}
	return false
}

// Done forgets the ssh: call it as soon as cmd.Wait returns (its pid is
// free from then on), with whether its stderr shows the server refused the
// login (LoginLines.Refused). If this ssh got the saved password, that
// marks the password refused for the host, so the next ssh (a forward's
// restart) does not send it again; saving another password clears that.
// Without that evidence (a network drop, a stop mid-login, an unanswered
// second factor) the password stays in use. Asking again after getting
// the saved password marks it refused as well (in Ask).
func (r *AskpassRun) Done(loginRefused bool) {
	if r == nil {
		return
	}
	r.a.mu.Lock()
	defer r.a.mu.Unlock()
	if r.pid != 0 && r.a.runs[r.pid] == r {
		delete(r.a.runs, r.pid)
	}
	if r.gave != nil && loginRefused && r.a.refused != nil {
		r.a.refused[r.host] = *r.gave
		if r.a.log != nil {
			r.a.log.Warn("askpass: the server refused the login with the saved password; not sending it again until another is saved", "host", r.host, "job", r.job)
		}
	}
}

// LoginLines reads ssh's stderr (LogLevel VERBOSE) for evidence that the
// server refused the login. Feed it every line; it is not safe for
// concurrent use.
type LoginLines struct {
	denied, partial bool
}

// Line takes one stderr line.
func (l *LoginLines) Line(s string) {
	switch {
	case strings.Contains(s, "Permission denied"), strings.Contains(s, "Too many authentication failures"):
		// "user@host: Permission denied (...)." when ssh gives up,
		// "Permission denied, please try again." on a wrong password, and
		// the server's disconnect after too many tries.
		l.denied = true
	case strings.HasPrefix(s, "Authenticated using ") && strings.Contains(s, "with partial success"):
		// A method (the password) was accepted and another is needed: a
		// refusal after this is the second factor's, not the password's.
		l.partial = true
	}
}

// Refused reports whether the server refused the login, not counting a
// second factor after a partial success.
func (l *LoginLines) Refused() bool { return l.denied && !l.partial }

// The environment the askpass helper reads.
const (
	AskpassEnv       = "FERRYBOX_ASKPASS"
	AskpassSocketEnv = "FERRYBOX_ASKPASS_SOCKET"
)

// AskRequest is the body of POST /v1/askpass: what ssh asks.
type AskRequest struct {
	Prompt string `json:"prompt"`
	// SSHPrompt is ssh's SSH_ASKPASS_PROMPT: "confirm", "none" or "".
	SSHPrompt string `json:"ssh_prompt,omitempty"`
}

// AskResponse answers POST /v1/askpass and .../wait. Answer is set only
// for State answered, and only to the helper holding Token.
type AskResponse struct {
	ID     string     `json:"id,omitempty"`
	Token  string     `json:"token,omitempty"`
	Kind   PromptKind `json:"kind"`
	State  string     `json:"state"`
	Answer string     `json:"answer,omitempty"`
}

var (
	// errNotStarted answers before Start.
	errNotStarted = errors.New("askpass is not running yet")
	// ErrNotOurSSH means the client is not an askpass helper of an ssh
	// the daemon runs.
	ErrNotOurSSH = errors.New("askpass answers only the ssh runs of the daemon")
)

func newID(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// dismissKey: a dismissal holds back the same question, asked for the same
// host alias and naming the same user@host (so a jump host's dismissed
// password question does not fail the target's own).
func dismissKey(host string, kind PromptKind, target string) string {
	return host + "\x00" + string(kind) + "\x00" + target
}

// promptTargetKey is "user@host" from a password prompt, or "".
func promptTargetKey(text string) string {
	if u, h := PromptTarget(text); u != "" {
		return u + "@" + h
	}
	return ""
}

// peerStartSlack: a client process may not have started later than this
// after its connection was accepted (Linux start times are within ~10 ms).
const peerStartSlack = 50 * time.Millisecond

// whoAsks finds the registered ssh a socket client runs under, checked
// against pid reuse:
//
//   - the client (the kernel's peer pid) must have started before its
//     connection was accepted (accepted), so a process that got the pid of
//     a client that connected and exited is refused;
//   - its parent must be a registered ssh (direct), or a program named ssh
//     that runs under one within a few levels (a ProxyJump's ssh -W,
//     started by the target's ssh);
//   - the registered pid must still be the process Started saw (same start
//     stamp).
//
// It fails at once unless the chain reaches a child of the daemon that is
// not registered yet (an ssh asking right after it started), which it
// waits for briefly.
func (a *Askpass) whoAsks(c net.Conn, accepted time.Time) (int, bool, error) {
	if a.peer != nil {
		return a.peer(c)
	}
	if accepted.IsZero() {
		return 0, false, fmt.Errorf("%w (no connection time)", ErrNotOurSSH)
	}
	pid, err := PeerPID(c)
	if err != nil {
		return 0, false, err
	}
	me, err := procInfo(pid)
	if err != nil {
		return 0, false, fmt.Errorf("%w: %v", ErrNotOurSSH, err)
	}
	if me.start.After(accepted.Add(peerStartSlack)) {
		return 0, false, fmt.Errorf("%w (the client started after it connected: a reused pid)", ErrNotOurSSH)
	}
	parent, err := procInfo(me.ppid)
	if err != nil {
		return 0, false, fmt.Errorf("%w: %v", ErrNotOurSSH, err)
	}
	daemonPID := os.Getpid()
	for try := 0; ; try++ {
		ours := false
		cur, info := me.ppid, parent
		for depth := 0; depth < 5 && cur > 1; depth++ {
			a.mu.Lock()
			run := a.runs[cur]
			a.mu.Unlock()
			if run != nil {
				if run.startID != info.startID {
					return 0, false, fmt.Errorf("%w (pid %d is no longer the ssh the daemon started)", ErrNotOurSSH, cur)
				}
				return cur, depth == 0, nil
			}
			if depth == 0 && parent.name != "ssh" {
				return 0, false, fmt.Errorf("%w (the client's parent is %q, not ssh)", ErrNotOurSSH, parent.name)
			}
			if info.ppid == daemonPID {
				ours = true // the daemon's child, perhaps not registered yet
				break
			}
			next := info.ppid
			if info, err = procInfo(next); err != nil {
				break
			}
			cur = next
		}
		if !ours || try >= 10 {
			return 0, false, ErrNotOurSSH
		}
		time.Sleep(50 * time.Millisecond)
	}
}

// promptIsFor reports whether a password prompt names the user and host
// ssh -G gives for run's host.
func (a *Askpass) promptIsFor(run *AskpassRun, text string) bool {
	user, host := PromptTarget(text)
	if user == "" {
		return false
	}
	a.mu.Lock()
	cfg := run.target
	a.mu.Unlock()
	if cfg == nil {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		var err error
		if cfg, err = a.Settings(ctx, run.host); err != nil {
			return false
		}
		a.mu.Lock()
		run.target = cfg
		a.mu.Unlock()
	}
	if user != cfg["user"] {
		return false
	}
	for _, k := range []string{"hostname", "hostkeyalias"} {
		if v := cfg[k]; v != "" && v != "none" && strings.EqualFold(v, host) {
			return true
		}
	}
	return false
}

// Ask handles one question from the helper of registered ssh sshPID
// (direct: asked by that ssh itself, not a hop): answered at once, refused
// at once, or held (pending: wait with Wait).
func (a *Askpass) Ask(sshPID int, direct bool, r AskRequest) (AskResponse, error) {
	if len(r.Prompt) > 4096 {
		return AskResponse{}, errors.New("askpass: request too long")
	}
	text := cleanPrompt(r.Prompt)
	kind := ClassifyPrompt(text, r.SSHPrompt)
	a.mu.Lock()
	if a.ctx == nil {
		a.mu.Unlock()
		return AskResponse{}, errNotStarted
	}
	run := a.runs[sshPID]
	if run == nil {
		a.mu.Unlock()
		return AskResponse{}, ErrNotOurSSH
	}
	host, job, now := run.host, run.job, a.now()
	if r.SSHPrompt == "none" {
		a.mu.Unlock()
		// Information only (e.g. "touch your security key"): ssh does not
		// wait for an answer. The server's text is not shown.
		go a.notify(host, "touch:"+host, "ssh is waiting on you, e.g. to touch your security key.", nil)
		return AskResponse{Kind: kind, State: StateAnswered}, nil
	}
	target := promptTargetKey(text)
	if until, ok := a.dismissed[dismissKey(host, kind, target)]; ok {
		if now.Before(until) {
			a.mu.Unlock()
			return AskResponse{Kind: kind, State: StateDismissed}, nil
		}
		delete(a.dismissed, dismissKey(host, kind, target))
	}
	a.mu.Unlock()

	// The saved password goes only to the host's own ssh, asking for the
	// user and host it was saved for.
	note, forHost := "", false
	if kind == KindPassword {
		switch {
		case !direct:
			note = "asked by a jump host (ProxyJump) on the way to " + host
		case !a.promptIsFor(run, text):
			note = "it names another user or host than " + host + " resolves to"
		default:
			forHost = true
		}
	}
	var saved []byte // read outside the lock: the Keychain may be slow
	if forHost {
		passwordMu.RLock()
		if pw, err := a.st.Get(passwordID(host)); err == nil {
			saved = pw
		}
		passwordMu.RUnlock()
	}
	defer store.Wipe(saved)

	a.mu.Lock()
	defer a.mu.Unlock()
	if saved != nil {
		sum := sha256.Sum256(saved)
		switch {
		case run.gave != nil && *run.gave == sum:
			// Asked again after the saved password: the server refused it.
			a.refused[host] = sum
			note = "the saved password was refused; it is not tried again until another is saved"
		case a.refused[host] == sum:
			note = "the saved password was refused earlier; it is not tried again until another is saved"
		default:
			run.gave = &sum
			return AskResponse{Kind: kind, State: StateAnswered, Answer: string(saved)}, nil
		}
	}
	token := newID(16)
	// The same question for the same host waits on the same prompt; each
	// helper has its own token.
	for _, p := range a.prompts {
		if p.State == StatePending && p.Host == host && p.Kind == kind && p.Text == text && p.saveable == forHost {
			p.tokens = append(p.tokens, []byte(token))
			p.askers[run] = true
			return AskResponse{ID: p.ID, Token: token, Kind: kind, State: StatePending}, nil
		}
	}
	p := &prompt{
		PromptView: PromptView{ID: newID(8), Host: host, Job: job, Kind: kind, Text: text,
			State: StatePending, Created: now, Expires: now.Add(a.HoldFor), Note: note},
		tokens:   [][]byte{[]byte(token)},
		askers:   map[*AskpassRun]bool{run: true},
		done:     make(chan struct{}),
		saveable: forHost,
		target:   target,
	}
	a.prompts[p.ID] = p
	a.log.Info("askpass: holding a prompt", "id", p.ID, "host", host, "job", job, "kind", kind)
	go a.notify(host, "prompt:"+p.ID, fmt.Sprintf("%s is waiting for you: %s Answer with: %s", orHost(host), describe(kind), cli.Command("prompts", "answer", p.ID)), p.done)
	return AskResponse{ID: p.ID, Token: token, Kind: kind, State: StatePending}, nil
}

func orHost(h string) string {
	if h == "" {
		return "ssh"
	}
	return h
}

func describe(k PromptKind) string {
	switch k {
	case KindPassword:
		return "a password."
	case KindPassphrase:
		return "a key passphrase."
	case KindHostKey:
		return "trust a new host key?"
	case KindConfirm:
		return "a yes/no question."
	}
	return "an answer."
}

// notify posts a prompt's notification. done, if not nil, is closed when
// the prompt ends: finish dismisses the row then, but its dismiss may run
// before this Post has made the row (a prompt answered within
// milliseconds), so a prompt already done here is dismissed again after
// the Post. Either the Post comes before finish's dismiss, or finish closed
// done before this check sees it.
func (a *Askpass) notify(host, key, body string, done <-chan struct{}) {
	a.mu.Lock()
	ctx, n, log := a.ctx, a.Notify, a.log
	a.mu.Unlock()
	e := notify.Event{Kind: notify.PromptWaiting, Severity: notify.Warning, Title: "ferrybox: " + orHost(host), Body: body, Key: key}
	if err := n.Post(ctx, e); err != nil {
		log.Warn("askpass: notification failed", "err", err)
		return
	}
	if done == nil {
		return
	}
	select {
	case <-done:
	default:
		return
	}
	if d, ok := n.(interface {
		DismissKey(ctx context.Context, key string) error
	}); ok {
		if err := d.DismissKey(ctx, key); err != nil {
			log.Warn("askpass: dismissing the prompt's notification", "err", err)
		}
	}
}

// finish ends p with state (and answer), wakes its waiters and forgets it a
// minute later (so every helper joined to it can collect the answer). The
// caller holds a.mu.
func (a *Askpass) finish(p *prompt, state string, answer []byte) {
	if p.State != StatePending {
		return
	}
	p.State, p.answer = state, answer
	close(p.done)
	// Its notification is done with too (the dashboard's bell).
	if d, ok := a.Notify.(interface {
		DismissKey(ctx context.Context, key string) error
	}); ok {
		ctx, log, key := a.ctx, a.log, "prompt:"+p.ID
		go func() {
			if err := d.DismissKey(ctx, key); err != nil && log != nil {
				log.Warn("askpass: dismissing the prompt's notification", "err", err)
			}
		}()
	}
	time.AfterFunc(time.Minute, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		store.Wipe(p.answer)
		p.answer = nil
		delete(a.prompts, p.ID)
	})
}

// ErrNoPrompt means no prompt has that ID (or the token is wrong).
var ErrNoPrompt = errors.New("no such prompt")

// hasToken compares in constant time.
func (p *prompt) hasToken(token string) bool {
	ok := 0
	for _, t := range p.tokens {
		ok |= subtle.ConstantTimeCompare(t, []byte(token))
	}
	return ok == 1 && token != ""
}

// Wait waits up to max for prompt id to end and returns its state; the
// answer only goes to a caller with one of the prompt's tokens.
func (a *Askpass) Wait(ctx context.Context, id, token string, max time.Duration) (AskResponse, error) {
	a.mu.Lock()
	p, ok := a.prompts[id]
	if !ok || !p.hasToken(token) {
		a.mu.Unlock()
		return AskResponse{}, ErrNoPrompt
	}
	done, sctx := p.done, a.ctx
	a.mu.Unlock()
	t := time.NewTimer(max)
	defer t.Stop()
	select {
	case <-done:
	case <-t.C:
	case <-ctx.Done():
	case <-sctx.Done():
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	res := AskResponse{ID: p.ID, Kind: p.Kind, State: p.State}
	if p.State == StateAnswered {
		res.Answer = string(p.answer)
	}
	return res, nil
}

// Prompts lists the pending prompts, oldest first.
func (a *Askpass) Prompts() []PromptView {
	a.mu.Lock()
	defer a.mu.Unlock()
	var out []PromptView
	for _, p := range a.prompts {
		if p.State == StatePending {
			out = append(out, p.PromptView)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Created.Before(out[j].Created) })
	return out
}

// Answer answers prompt id. A host key prompt takes yes, no or the key's
// fingerprint, as ssh does; a confirm prompt yes or no. With save, a
// password is also saved for the host (replacing a saved one), only when
// the host's own ssh asked it for the host's user and name: never a jump
// host's.
func (a *Askpass) Answer(id string, answer []byte, save bool) error {
	return a.answer(id, answer, save, nil)
}

// answer is Answer; allow, when set, may refuse the prompt (it sees the
// prompt under the lock, before anything is done with the answer).
func (a *Askpass) answer(id string, answer []byte, save bool, allow func(PromptView) error) error {
	notPending := func() error { return fmt.Errorf("%w %q (answered, dismissed or expired?)", ErrNoPrompt, id) }
	a.mu.Lock()
	p, ok := a.prompts[id]
	if !ok || p.State != StatePending || p.saving {
		a.mu.Unlock()
		return notPending()
	}
	if allow != nil {
		if err := allow(p.PromptView); err != nil {
			a.mu.Unlock()
			return err
		}
	}
	kind, host, saveable := p.Kind, p.Host, p.saveable
	a.mu.Unlock()
	switch kind {
	case KindHostKey:
		s := string(answer)
		if s != "yes" && s != "no" && !strings.HasPrefix(s, "SHA256:") {
			return errors.New(`answer a host key question with yes, no or the key's SHA256: fingerprint`)
		}
	case KindConfirm:
		if s := string(answer); s != "yes" && s != "no" {
			return errors.New("answer yes or no")
		}
	}
	if strings.ContainsAny(string(answer), "\r\n\x00") {
		return errors.New("the answer has a newline or NUL")
	}
	if save {
		switch {
		case kind != KindPassword:
			return errors.New("only a password can be saved")
		case !saveable:
			return fmt.Errorf("this password was not asked by %s itself for its own user (a jump host?), so it is not saved for %s; answer without -save", host, host)
		}
		// Claim the prompt (still pending: not dismissed, expired or
		// answered meanwhile), then save outside the lock (the Keychain
		// may be slow).
		a.mu.Lock()
		if p.State != StatePending || p.saving {
			a.mu.Unlock()
			return notPending()
		}
		p.saving = true
		a.mu.Unlock()
		err := savePassword(a.st, host, answer)
		a.mu.Lock()
		p.saving = false
		a.mu.Unlock()
		if err != nil {
			return err
		}
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if p.State != StatePending {
		return notPending()
	}
	if save {
		delete(a.dismissed, dismissKey(host, KindPassword, p.target))
		delete(a.refused, host)
	}
	a.finish(p, StateAnswered, append([]byte(nil), answer...))
	return nil
}

// Dismiss skips prompt id: its ssh fails, and the same question for that
// host fails at once until HoldFor passes.
func (a *Askpass) Dismiss(id string) error { return a.dismiss(id, nil) }

// dismiss is Dismiss; allow, when set, may refuse the prompt.
func (a *Askpass) dismiss(id string, allow func(PromptView) error) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := a.prompts[id]
	if !ok || p.State != StatePending || p.saving {
		return fmt.Errorf("%w %q (answered, dismissed or expired?)", ErrNoPrompt, id)
	}
	if allow != nil {
		if err := allow(p.PromptView); err != nil {
			return err
		}
	}
	a.dismissed[dismissKey(p.Host, p.Kind, p.target)] = a.now().Add(a.HoldFor)
	a.finish(p, StateDismissed, nil)
	return nil
}

// passwordID is the secret store id of host's saved password: the host
// name in hex, so any alias fits the store's id rules and can be listed.
func passwordID(host string) string { return "sshpass:" + hex.EncodeToString([]byte(host)) }

// MaxPasswordHost is the longest host name a password can be saved for.
const MaxPasswordHost = 56

// SavePassword saves (or replaces) host's password in st. The caller wipes
// password.
func SavePassword(st store.Store, host string, password []byte) error {
	return savePassword(st, host, password)
}

func savePassword(st store.Store, host string, password []byte) error {
	if err := validName(host); err != nil {
		return err
	}
	if len(host) > MaxPasswordHost {
		return fmt.Errorf("host name %q is too long to save a password for (at most %d characters)", host, MaxPasswordHost)
	}
	if len(password) == 0 || strings.ContainsAny(string(password), "\r\n\x00") {
		return errors.New("a password must be one line, not empty")
	}
	// The store only adds (Put never overwrites), so replacing is Delete
	// then Put. Saves in this process are serialized (and Ask reads under
	// the same lock), and if the Put fails the old password is put back.
	passwordMu.Lock()
	defer passwordMu.Unlock()
	id := passwordID(host)
	old, err := st.Get(id)
	switch {
	case errors.Is(err, store.ErrNotFound):
		old = nil
	case err != nil:
		return err
	}
	defer store.Wipe(old)
	if old != nil {
		if err := st.Delete(id); err != nil && !errors.Is(err, store.ErrNotFound) {
			return err
		}
	}
	if err := st.Put(id, password); err != nil {
		if old != nil {
			if rerr := st.Put(id, old); rerr != nil {
				return fmt.Errorf("%w (and the old password could not be put back: %v)", err, rerr)
			}
		}
		return err
	}
	return nil
}

// passwordMu serializes password saves, and keeps Ask from reading between
// a save's Delete and Put.
var passwordMu sync.RWMutex

// DeletePassword forgets host's saved password (store.ErrNotFound if none).
func DeletePassword(st store.Store, host string) error { return st.Delete(passwordID(host)) }

// PasswordHosts lists the hosts with a saved password.
func PasswordHosts(st store.Store) ([]string, error) {
	ids, err := st.List()
	if err != nil {
		return nil, err
	}
	var out []string
	for _, id := range ids {
		if h, ok := strings.CutPrefix(id, "sshpass:"); ok {
			if b, err := hex.DecodeString(h); err == nil {
				out = append(out, string(b))
			}
		}
	}
	sort.Strings(out)
	return out, nil
}

// Busy lists the prompts waiting for the user: a daemon restart would fail
// the ssh that asks (selfupdate.Busy). A prompt can be held for hours, so
// the updater waits for these only so long.
func (a *Askpass) Busy() []string {
	var out []string
	for _, p := range a.Prompts() {
		out = append(out, "a prompt for "+p.Host)
	}
	return out
}

// Errors of Hold.
var (
	ErrDismissed = errors.New("the question was dismissed")
	ErrExpired   = errors.New("the question was not answered in time")
)

// Hold asks the user for a password that ferrybox itself needs for a job it
// was told to do, such as sudo's on a server. It is a prompt like ssh's: it
// is shown, answered and dismissed in the same places. It never uses a saved
// password, and the answer cannot be saved: it goes to the caller, who wipes
// it. shown, if not nil, gets the prompt as soon as it is there. For wait
// nobody has to answer; after that it expires.
func (a *Askpass) Hold(ctx context.Context, host, job, text string, wait time.Duration, shown func(PromptView)) ([]byte, error) {
	if a == nil {
		return nil, errNotStarted
	}
	oneLine := func(s string) string { return cleanPrompt(strings.ReplaceAll(s, "\n", " ")) }
	a.mu.Lock()
	if a.ctx == nil {
		a.mu.Unlock()
		return nil, errNotStarted
	}
	sctx, now := a.ctx, a.now()
	p := &prompt{
		PromptView: PromptView{ID: newID(8), Host: oneLine(host), Job: oneLine(job), Kind: KindPassword, Text: oneLine(text),
			State: StatePending, Created: now, Expires: now.Add(wait), Note: "asked by ferrybox, used once and not kept"},
		askers: map[*AskpassRun]bool{},
		done:   make(chan struct{}),
		target: "\x00ferrybox", // a dismissal of it holds back none of ssh's
	}
	a.prompts[p.ID] = p
	a.log.Info("askpass: holding a question of ferrybox", "id", p.ID, "host", p.Host, "job", p.Job)
	a.mu.Unlock()
	go a.notify(p.Host, "prompt:"+p.ID, fmt.Sprintf("%s is waiting for you: a password. Answer with: %s", orHost(p.Host), cli.Command("prompts", "answer", p.ID)), p.done)
	if shown != nil {
		shown(p.PromptView)
	}
	t := time.NewTimer(wait)
	defer t.Stop()
	end := ""
	select {
	case <-p.done:
	case <-t.C:
		end = StateExpired
	case <-ctx.Done():
		end = StateStopped
	case <-sctx.Done():
		end = StateStopped
	}
	a.mu.Lock()
	defer a.mu.Unlock()
	if end != "" {
		a.finish(p, end, nil) // nothing, if it was answered just now
	}
	switch p.State {
	case StateAnswered:
		answer := append([]byte(nil), p.answer...)
		store.Wipe(p.answer)
		p.answer = nil
		return answer, nil
	case StateDismissed:
		return nil, ErrDismissed
	case StateExpired:
		return nil, ErrExpired
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	return nil, errNotStarted
}
