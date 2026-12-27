// Package alerts is what ferrybox tells the user about: one list of what is
// wrong and was, on servers, with Docker, hosts and backups; the rules that
// say when, and the channels that say where.
//
// Who tells depends on who sees it. A server's probe tells its own alerts,
// also while this computer sleeps: this package gives it the rules and the
// channels (Config), and shows what it says (Heard). What only this computer
// sees (a host that does not answer, a backup, Docker) this package sends
// itself. Nothing is told twice.
//
// Channels have secrets. Those are in the secret store, never in the
// database, an answer or the log.
package alerts

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/Phuzle/ferrybox/internal/confirm"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/docker"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/probe"
	"github.com/Phuzle/ferrybox/internal/send"
)

// Notifier is the part of notify.Service that this package uses.
type Notifier interface {
	notify.Poster
	notify.Changer
	Prefs(ctx context.Context) ([]notify.Pref, error)
	SetPrefs(ctx context.Context, modes map[notify.Kind]notify.Mode) error
	DismissKey(ctx context.Context, key string) error
}

// Docker is the part of docker.Places that this package uses.
type Docker interface {
	AllAlerts(ctx context.Context, before time.Time, ended int) []docker.PlaceAlerts
	OneAlert(ctx context.Context, at, id string) (docker.AlertDetail, error)
	SnoozeAlert(ctx context.Context, at, id, length string) (docker.Alert, error)
	WakeAlert(ctx context.Context, at, id string) (docker.Alert, error)
	QuietAt() map[string]docker.QuietHours
	SetQuiet(ctx context.Context, at string, q docker.QuietHours) error
}

// Server is a monitored server, as internal/monitor knows it.
type Server struct {
	Host string
	// On: it is monitored. Else only its history is kept.
	On bool
	// Answers: the last visit got an answer.
	Answers bool
	// Unreached: ssh does not get there, and not for want of a password.
	Unreached bool
	// Stopped: it answers, and its probe does not run or is gone.
	Stopped bool
	// Old: its probe is too old to be told anything.
	Old bool
	// Left: it is not Old, but does not take our rules all the same.
	Left bool
}

// ChangeAlerts is the notify.Change sent when a list, a rule or a channel
// changed.
const ChangeAlerts = "alerts"

// Desktop is the channel that is this computer's own notifications.
const Desktop = "desktop"

// RelayServer is the Relay that a user connects to, if Service.Relay is "".
const RelayServer = "https://relay.phuzle.com"

// Service is the daemon service behind /v1/alerts. The fields are set before
// Start; those that are nil are not there. Start it before the services that
// it hears of.
type Service struct {
	Notify Notifier
	Docker Docker
	// Servers are the monitored servers. ok is false until they are known.
	Servers func() (list []Server, ok bool)
	// Visit has a server visited soon.
	Visit func(host string)
	// Address is host:port of a host that others can connect to without a
	// jump host; "" for none.
	Address func(host string) string
	// HasJob says whether a backup is still set up.
	HasJob func(ctx context.Context, app, job string) (bool, error)
	// CheckHosts has all hosts checked now.
	CheckHosts func()
	// Relay is the Relay server.
	Relay string
	// OpenSecrets opens the secret store of a workspace; nil: keys.OpenStore.
	OpenSecrets func(dir string) (store.Store, error)
	// Send sends a message; nil: send.Send. Tests have their own.
	Send func(ctx context.Context, c send.Channel, m send.Message) error
	Now  func() time.Time

	db      *sql.DB
	dir     string
	log     *slog.Logger
	started atomic.Bool
	tokens  confirm.Tokens
	// kicks wake the loops.
	kicks [3]chan struct{}
	ctx   context.Context
	wg    sync.WaitGroup

	// edit is held while rules, channels or settings change, and work while
	// alerts begin, end or are told. edit comes first.
	edit, work sync.Mutex
	tidied     time.Time // by look

	mu       sync.Mutex // guards the rest
	set      settings
	rules    []Rule
	channels []channel
	secrets  store.Store
	cache    map[string][]byte // what was read from the secret store
	watching
	delivering
	relaying
}

// watching is what is known of hosts and servers. It is not kept.
type watching struct {
	hosts map[string]*hostState
	round bool // hosts were checked since the start
	since map[string]time.Time
	asked map[string]time.Time
	heads map[string]*heard
	// edition counts the changes of rules, channels and settings.
	edition int
}

// heard is a server's last word.
type heard struct {
	head  probe.Head
	names map[string]string
	at    time.Time
	// built is the ID of the Config that it should have, and when it was
	// made.
	built     string
	builtAt   time.Time
	revisited bool
	alive     string // the watch in it
}

type delivering struct {
	pause map[string]time.Time // channels that are left alone for now
	test  *probe.Test
}

type relaying struct {
	connects map[string]*connect
	tryAt    map[string]time.Time
	silences map[string]time.Time
	polled   time.Time
}

var (
	_ daemon.Service = (*Service)(nil)
	_ daemon.Router  = (*Service)(nil)
)

// Name implements daemon.Service.
func (s *Service) Name() string { return "alerts" }

func (s *Service) now() time.Time {
	if s.Now != nil {
		return s.Now()
	}
	return time.Now()
}

// Start implements daemon.Service.
func (s *Service) Start(ctx context.Context, h daemon.Host) (func(context.Context) error, error) {
	if h.DB() == nil {
		return nil, errors.New("alerts: no database")
	}
	if err := s.init(ctx, h.DB().DB, h.Workspace().Dir, h.Logger().With("service", s.Name())); err != nil {
		return nil, err
	}
	bg, cancel := context.WithCancel(context.WithoutCancel(ctx))
	s.ctx = bg
	s.wg.Go(func() { s.loop(bg, 0, 15*time.Second, s.look) })
	s.wg.Go(func() { s.loop(bg, 1, 5*time.Second, s.deliver) })
	s.wg.Go(func() { s.loop(bg, 2, 30*time.Second, s.upkeep) })
	return func(ctx context.Context) error {
		s.started.Store(false)
		cancel()
		done := make(chan struct{})
		go func() { s.wg.Wait(); close(done) }()
		select {
		case <-done:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	}, nil
}

func (s *Service) init(ctx context.Context, d *sql.DB, dir string, log *slog.Logger) error {
	s.db, s.dir, s.log, s.ctx = d, dir, log, ctx
	for i := range s.kicks {
		s.kicks[i] = make(chan struct{}, 1)
	}
	s.cache = map[string][]byte{}
	s.watching = watching{hosts: map[string]*hostState{}, since: map[string]time.Time{}, asked: map[string]time.Time{}, heads: map[string]*heard{}}
	s.delivering = delivering{pause: map[string]time.Time{}}
	s.relaying = relaying{connects: map[string]*connect{}, tryAt: map[string]time.Time{}, silences: map[string]time.Time{}}
	if s.Send == nil {
		s.Send = send.Send
	}
	if s.Relay == "" {
		s.Relay = RelayServer
	}
	if err := s.load(ctx); err != nil {
		return err
	}
	s.started.Store(true)
	return nil
}

// load reads the settings, rules and channels. The first time it makes them,
// from what the user had set before there was this package.
func (s *Service) load(ctx context.Context) (err error) {
	ok, err := s.loadSettings(ctx)
	if err != nil {
		return err
	}
	if !ok {
		if err := s.first(ctx); err != nil {
			return err
		}
	}
	if s.rules, err = placed[Rule](ctx, s.db, "alert_rules"); err != nil {
		return err
	}
	s.channels, err = placed[channel](ctx, s.db, "alert_channels")
	return err
}

// first makes the rules and settings. Docker's quiet hours are the ones for
// all, and a backup that fails already is in the list.
func (s *Service) first(ctx context.Context) error {
	s.set = settings{Quiet: Quiet{From: "22:00", To: "07:30"}, Silent: true, Salt: make([]byte, 32)}
	rand.Read(s.set.Salt)
	var value string
	if s.db.QueryRowContext(ctx, `SELECT value FROM docker_alert_settings`).Scan(&value) == nil {
		if q := dockerQuiet(value); q != nil {
			s.set.Quiet = *q
		}
	}
	return s.inTx(ctx, func(tx *sql.Tx) error {
		for _, r := range defaultRules() {
			if err := put(ctx, tx, "alert_rules", r.ID, r); err != nil {
				return err
			}
		}
		// The tables of other packages may not be there in a test.
		if rows, err := tx.QueryContext(ctx, `SELECT dedupe_key, title, body, created_at FROM notifications
			WHERE dismissed_at IS NULL AND kind IN (?, ?) AND dedupe_key LIKE 'sync:%'`, notify.SyncBackupFailed, notify.SyncBackupLate); err == nil {
			var list []*item
			for rows.Next() {
				a := &item{source: sourceBackup, rule: RuleBackup, kind: RuleBackup, tone: send.Bad}
				var at int64
				if err := rows.Scan(&a.about, &a.title, &a.body, &at); err != nil {
					rows.Close()
					return err
				}
				a.about, a.at = strings.TrimPrefix(a.about, "sync:"), ofMS(at)
				a.changed, a.id = a.at, idOf(sourceBackup, a.about, a.at)
				a.more.Link = backupLink(a.about)
				list = append(list, a)
			}
			if err := errors.Join(rows.Err(), rows.Close()); err != nil {
				return err
			}
			for _, a := range list {
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO alerts (`+itemColumns+`) VALUES (?, ?, '', ?, ?, ?, ?, 0, ?, ?, ?, NULL, ?, ?)`,
					a.id, a.source, a.rule, a.kind, a.about, a.tone, a.title, a.body, ms(a.at), ms(a.changed), `{"link":"`+a.more.Link+`"}`); err != nil {
					return err
				}
				if _, err := tx.ExecContext(ctx, `INSERT OR IGNORE INTO alert_told (alert, channel, what, at, error, relay) VALUES (?, ?, 'begin', ?, '', 0)`, a.id, Desktop, ms(a.at)); err != nil {
					return err
				}
			}
		}
		return saveSettings(ctx, tx, s.set)
	})
}

// kick wakes a loop: 0 looks, 1 delivers, 2 looks after Relay.
func (s *Service) kick(loops ...int) {
	for _, i := range loops {
		select {
		case s.kicks[i] <- struct{}{}:
		default:
		}
	}
}

func (s *Service) loop(ctx context.Context, i int, every time.Duration, do func(ctx context.Context, now time.Time) error) {
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		if err := do(ctx, s.now()); err != nil && ctx.Err() == nil {
			s.log.Warn("alerts: not all could be done", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		case <-s.kicks[i]:
		}
	}
}

// changed tells the dashboard to ask again.
func (s *Service) changed() {
	if s.Notify != nil {
		s.Notify.Changed(notify.Change{Kind: ChangeAlerts})
	}
}

func (s *Service) servers() ([]Server, bool) {
	if s.Servers == nil {
		return nil, false
	}
	return s.Servers()
}

func (s *Service) visit(host string) {
	if s.Visit != nil {
		s.Visit(host)
	}
}

// visitAll has every monitored server visited, after something in the
// Configs changed.
func (s *Service) visitAll() {
	list, _ := s.servers()
	for _, h := range list {
		if h.On {
			s.visit(h.Host)
		}
	}
}

// openSecrets is the secret store. It is opened when a channel first needs
// it. The caller holds s.mu.
func (s *Service) openSecrets() (store.Store, error) {
	if s.secrets != nil {
		return s.secrets, nil
	}
	open := s.OpenSecrets
	if open == nil {
		open = keys.OpenStore
	}
	st, err := open(s.dir)
	if err == nil {
		s.secrets = st
	}
	return st, err
}

func (s *Service) secret(id string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.cache[id]; ok {
		return v, nil
	}
	st, err := s.openSecrets()
	if err != nil {
		return nil, err
	}
	v, err := st.Get(id)
	if err == nil {
		s.cache[id] = v
	}
	return v, err
}

func (s *Service) setSecret(id string, v []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	st, err := s.openSecrets()
	if err != nil {
		return err
	}
	if err := st.Delete(id); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	delete(s.cache, id)
	if err := st.Put(id, v); err != nil {
		return err
	}
	s.cache[id] = v
	return nil
}

func (s *Service) dropSecret(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.cache, id)
	st, err := s.openSecrets()
	if err != nil {
		return err
	}
	if err := st.Delete(id); err != nil && !errors.Is(err, store.ErrNotFound) {
		return err
	}
	return nil
}

// clean makes a text of a server fit to show: one line, no control
// characters, at most n characters.
func clean(text string, n int) string {
	text = strings.Join(strings.FieldsFunc(text, func(r rune) bool {
		return unicode.IsSpace(r) || unicode.IsControl(r) || unicode.Is(unicode.Cf, r)
	}), " ")
	if r := []rune(text); len(r) > n {
		text = string(r[:n-1]) + "…"
	}
	return text
}
