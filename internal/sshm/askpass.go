package sshm

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// Askpass makes ferrybox the SSH_ASKPASS helper of the ssh runs the daemon
// starts (forwards, installs...). When such an ssh asks for something:
//
//   - a password for a host with a saved one (in the secret store, see
//     SavePassword) is answered at once, once per ssh process, so a wrong
//     saved password is not tried again and again;
//   - anything else is held: a pending prompt (GET /v1/prompts), a desktop
//     notification, and the ssh waits until the user answers (ferrybox
//     prompts answer, the dashboard or the menu bar), dismisses it, or
//     HoldFor passes. A dismissed or expired prompt fails the ssh, and the
//     same question for that host then fails at once, with no new
//     notification, until HoldFor passes or a password is saved.
//
// ssh runs the helper (ferrybox itself, with FERRYBOX_ASKPASS=1) with only
// the prompt text; the helper talks to the daemon over its unix socket
// (socket-only routes), and the answer goes back on the helper's stdout to
// ssh. A password is never in argv or the environment.
type Askpass struct {
	// OpenStore opens the secret store; nil means keys.OpenStore.
	OpenStore func(dir string) (store.Store, error)
	// Notifier shows notifications; nil means Osascript.
	Notifier Notifier
	// HoldFor is how long a prompt waits for the user; 0 means the
	// hold_for setting in config.json.
	HoldFor time.Duration
	// Executable is the helper program; "" means this program.
	Executable string
	// Now is the clock (tests); nil means time.Now.
	Now func() time.Time

	mu        sync.Mutex
	ctx       context.Context
	st        store.Store
	log       *slog.Logger
	sock      string
	prompts   map[string]*prompt   // by ID
	dismissed map[string]time.Time // dismissKey -> until
	usedSaved map[string]time.Time // "job\x00host" that got the saved password, when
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
	token  string // given to the helpers waiting on it; needed to read the answer
	answer []byte
	done   chan struct{}
	timer  *time.Timer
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
	// Note says why it was not answered from the saved password.
	Note string `json:"note,omitempty"`
}

func (a *Askpass) Name() string { return "askpass" }

func (a *Askpass) now() time.Time {
	if a.Now != nil {
		return a.Now()
	}
	return time.Now()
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
		if cfg, err := daemon.LoadConfig(ws.ConfigPath()); err == nil && cfg.HoldFor != "" {
			if d, err := time.ParseDuration(cfg.HoldFor); err == nil && d > 0 {
				a.HoldFor = d
			}
		}
	}
	if a.Executable == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("askpass: %w", err)
		}
		a.Executable = exe
	}
	if a.Notifier == nil {
		a.Notifier = Osascript{}
	}
	sctx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	a.mu.Lock()
	a.ctx, a.st, a.log, a.sock = sctx, st, h.Logger(), ws.SocketPath()
	a.prompts, a.dismissed, a.usedSaved = map[string]*prompt{}, map[string]time.Time{}, map[string]time.Time{}
	a.mu.Unlock()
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

// Env is what to add to the environment of an ssh the daemon runs, so its
// questions come to ferrybox: SSH_ASKPASS (this program),
// SSH_ASKPASS_REQUIRE=force, and which daemon, host and job they are for.
// It holds no secret. ssh must not get BatchMode=yes, which turns askpass
// off.
func (a *Askpass) Env(host, job string) []string {
	clean := func(s string) string {
		return strings.Map(func(r rune) rune {
			if r < 0x20 || r == 0x7f {
				return ' '
			}
			return r
		}, s)
	}
	a.mu.Lock()
	sock := a.sock
	a.mu.Unlock()
	return []string{
		"SSH_ASKPASS=" + a.Executable,
		"SSH_ASKPASS_REQUIRE=force",
		AskpassEnv + "=1",
		AskpassSocketEnv + "=" + sock,
		AskpassHostEnv + "=" + clean(host),
		AskpassJobEnv + "=" + clean(job),
	}
}

// The environment the askpass helper reads.
const (
	AskpassEnv       = "FERRYBOX_ASKPASS"
	AskpassSocketEnv = "FERRYBOX_ASKPASS_SOCKET"
	AskpassHostEnv   = "FERRYBOX_ASKPASS_HOST"
	AskpassJobEnv    = "FERRYBOX_ASKPASS_JOB"
)

// AskRequest is the body of POST /v1/askpass: what one ssh asks.
type AskRequest struct {
	Host string `json:"host"`
	// Job names the daemon's work and the ssh process ("forward 3 #4711"):
	// a saved password is offered once per Job.
	Job    string `json:"job"`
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

// errNotStarted answers before Start.
var errNotStarted = errors.New("askpass is not running yet")

func newID(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func dismissKey(host string, kind PromptKind) string { return host + "\x00" + string(kind) }

// Ask handles one question from a helper: answered at once, refused at
// once, or held (pending: wait with Wait).
func (a *Askpass) Ask(r AskRequest) (AskResponse, error) {
	if len(r.Prompt) > 4096 || len(r.Host) > 1024 || len(r.Job) > 1024 {
		return AskResponse{}, errors.New("askpass: request too long")
	}
	kind := ClassifyPrompt(r.Prompt, r.SSHPrompt)
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.ctx == nil {
		return AskResponse{}, errNotStarted
	}
	now := a.now()
	if r.SSHPrompt == "none" {
		// Information only (e.g. "touch your security key"): show it, ssh
		// does not wait for an answer.
		go a.notify(r.Host, r.Prompt)
		return AskResponse{Kind: kind, State: StateAnswered}, nil
	}
	// An ssh asks again within seconds when a password is refused; forget
	// which jobs used the saved one after a day (ssh processes come and go).
	for k, at := range a.usedSaved {
		if now.Sub(at) > 24*time.Hour {
			delete(a.usedSaved, k)
		}
	}
	note := ""
	if kind == KindPassword && r.Host != "" {
		_, used := a.usedSaved[r.Job+"\x00"+r.Host]
		if pw, err := a.st.Get(passwordID(r.Host)); err == nil {
			if !used {
				a.usedSaved[r.Job+"\x00"+r.Host] = now
				ans := string(pw)
				store.Wipe(pw)
				return AskResponse{Kind: kind, State: StateAnswered, Answer: ans}, nil
			}
			store.Wipe(pw)
			note = "the saved password was refused"
		}
	}
	if until, ok := a.dismissed[dismissKey(r.Host, kind)]; ok {
		if now.Before(until) {
			return AskResponse{Kind: kind, State: StateDismissed}, nil
		}
		delete(a.dismissed, dismissKey(r.Host, kind))
	}
	// The same question for the same host waits on the same prompt.
	for _, p := range a.prompts {
		if p.State == StatePending && p.Host == r.Host && p.Kind == kind && p.Text == r.Prompt {
			return AskResponse{ID: p.ID, Token: p.token, Kind: kind, State: StatePending}, nil
		}
	}
	p := &prompt{
		PromptView: PromptView{ID: newID(8), Host: r.Host, Job: r.Job, Kind: kind, Text: r.Prompt,
			State: StatePending, Created: now, Expires: now.Add(a.HoldFor), Note: note},
		token: newID(16),
		done:  make(chan struct{}),
	}
	a.prompts[p.ID] = p
	p.timer = time.AfterFunc(a.HoldFor, func() {
		a.mu.Lock()
		defer a.mu.Unlock()
		if p.State == StatePending {
			a.dismissed[dismissKey(p.Host, p.Kind)] = a.now().Add(a.HoldFor)
			a.finish(p, StateExpired, nil)
		}
	})
	a.log.Info("askpass: holding a prompt", "id", p.ID, "host", p.Host, "job", p.Job, "kind", kind)
	go a.notify(r.Host, fmt.Sprintf("%s is waiting for you: %s Answer with: ferrybox prompts answer %s", orHost(r.Host), describe(kind), p.ID))
	return AskResponse{ID: p.ID, Token: p.token, Kind: kind, State: StatePending}, nil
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

func (a *Askpass) notify(host, body string) {
	a.mu.Lock()
	ctx, n, log := a.ctx, a.Notifier, a.log
	a.mu.Unlock()
	if err := n.Notify(ctx, "ferrybox: "+orHost(host), body); err != nil {
		log.Warn("askpass: notification failed", "err", err)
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
	if p.timer != nil {
		p.timer.Stop()
	}
	close(p.done)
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

// Wait waits up to max for prompt id to end and returns its state; the
// answer only goes to a caller with the prompt's token.
func (a *Askpass) Wait(ctx context.Context, id, token string, max time.Duration) (AskResponse, error) {
	a.mu.Lock()
	p, ok := a.prompts[id]
	if !ok || token == "" || p.token != token {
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
// password is also saved for the host (replacing a saved one).
func (a *Askpass) Answer(id string, answer []byte, save bool) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := a.prompts[id]
	if !ok || p.State != StatePending {
		return fmt.Errorf("%w %q (answered, dismissed or expired?)", ErrNoPrompt, id)
	}
	switch p.Kind {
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
		if p.Kind != KindPassword {
			return errors.New("only a password can be saved")
		}
		if err := savePassword(a.st, p.Host, answer); err != nil {
			return err
		}
		delete(a.dismissed, dismissKey(p.Host, KindPassword))
	}
	a.finish(p, StateAnswered, append([]byte(nil), answer...))
	return nil
}

// Dismiss skips prompt id: its ssh fails, and the same question for that
// host fails at once until HoldFor passes or a password is saved.
func (a *Askpass) Dismiss(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	p, ok := a.prompts[id]
	if !ok || p.State != StatePending {
		return fmt.Errorf("%w %q (answered, dismissed or expired?)", ErrNoPrompt, id)
	}
	a.dismissed[dismissKey(p.Host, p.Kind)] = a.now().Add(a.HoldFor)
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
	id := passwordID(host)
	if err := st.Delete(id); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return st.Put(id, password)
}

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
