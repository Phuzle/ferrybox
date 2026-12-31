//go:build !windows

package backup

// Ports of the lead's TestReviewRedisPageClosed and TestReviewRedisBusy: the
// real swap script (redisSwapScript, inside quietScript) run by this
// computer's sh with a stand-in docker and flock in a temp folder.

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const stubDocker = `#!/usr/bin/env python3
import sys, os, json, fcntl, time
D = os.environ['STUB']; a = sys.argv[1:]
lk = open(D + '/lk', 'w'); fcntl.flock(lk, fcntl.LOCK_EX)
S = json.load(open(D + '/s.json'))
def save(): json.dump(S, open(D + '/s.json', 'w'))
def log(m): open(D + '/log', 'a').write(m + '\n')
def out(m): sys.stdout.write(m)
def die(m): sys.stderr.write(m + '\n'); sys.exit(1)
C, V = S['c'], S['v']; last = a[-1]
LAB = 'com.phuzle.ferrybox.restore='
def create_c(n, key): C[n] = {'key': key, 'n': V.get(n, {}).get('n', 2), 'rep': '', 'run': True, 'id2': '', 'id': 'r-' + n}
if a[0] == 'exec':
    i = 2 if a[1] == '-i' else 1
    c = C.get(a[i]) or die('no such container')
    x = a[i+5:]
    if x[0] in ('rdb', 'rdbfile'): out('RDB%d' % c['n'])
    elif x[0] == 'free': out(str(10 << 30))
    elif x[0] == 'mem': out(str(S.get('mem', 4 << 30)))
    elif x[1:3] == ['CLIENT', 'LIST']: out('id=1 cmd=client|list flags=N\n')
    elif x[1] == 'INFO':
        s = x[2]
        if s == 'server': out('redis_version:8.0.0\n')
        elif s == 'persistence': out('loading:0\n')
        elif s == 'keyspace': out('db0:keys=%d,expires=0\n' % c['n'])
        elif s == 'memory': out('used_memory:1000\n')
        elif s == 'replication':
            if c['rep']:
                out('role:slave\nmaster_link_status:%s\nmaster_sync_in_progress:0\n' % ('up' if c['rep'] in C else 'down'))
            else: out('role:master\nmaster_replid:%s\nmaster_replid2:%s\n' % (c['id'], c['id2']))
    elif x[1] == 'REPLICAOF':
        log('REPLICAOF ' + ' '.join(x[2:]))
        if x[2] == 'NO':
            if c['rep']: c['n'] += S.get('extra', 0)
            c['rep'] = ''
        else:
            m = x[2]
            if m in C: c['rep'] = m; c['n'] = C[m]['n']; c['id2'] = C[m]['id']
        save(); lk.close()
        if x[2] != 'NO': time.sleep(float(os.environ.get('SLOW', '0')))
        out('OK\n')
elif a[0] == 'ps':
    if '--format' in a and 'compose.project' in a[-1]:
        for n in S['app']:
            if S['app'][n]: out('%s shop_production_v1\n' % n)
    else:
        n = a[a.index('--filter') + 1][len('name=^/'):-1]
        if n in C: out(n + '\n')
elif a[0] == 'stop':
    log('stop ' + ' '.join(a[1:]))
    for n in a[1:]: S['app'][n] = False
    save()
elif a[0] == 'start':
    log('start ' + ' '.join(a[1:]))
    for n in a[1:]:
        if n in S['app']: S['app'][n] = True
        elif n in C: C[n]['run'] = True
        else: die('no such container')
    save()
elif a[0] == 'inspect' or a[:2] == ['container', 'inspect']:
    f = a[a.index('-f') + 1] if '-f' in a else ''
    if last not in C: die('no such object')
    if 'Config.Image' in f: out('redis:8\tnet ')
    elif 'IPAddress' in f: out(last + '\n')
    elif 'Running' in f: out('true\n')
    else: out(C[last]['key'] + '\n')
elif a[0] == 'volume':
    if a[1] == 'ls':
        n = a[a.index('--filter') + 1][len('name=^'):-1]
        if n in V: out(n + '\n')
    elif a[1] == 'create':
        V[last] = {'key': a[a.index('--label') + 1][len(LAB):], 'n': 0}; save()
    elif a[1] == 'inspect':
        if last not in V: die('no such volume')
        out(V[last]['key'] + '\n')
    elif a[1] == 'rm': log('volume rm ' + last); V.pop(last, None); save()
elif a[0] == 'run':
    if 'head -c' in last: sys.stdout.buffer.write(b'30\nREDIS0011' + bytes(S.get('head', [])))
    elif a[1] == '-d':
        log('run ' + ' '.join(a[a.index('--memory'):a.index('--memory') + 4]))
        n = a[a.index('--name') + 1]; create_c(n, a[a.index('--label') + 1][len(LAB):]); save()
    else:
        lk.close(); b = sys.stdin.read()
        lk = open(D + '/lk', 'w'); fcntl.flock(lk, fcntl.LOCK_EX); S = json.load(open(D + '/s.json'))
        v = a[a.index('-v') + 1].split(':')[0]
        S['v'][v]['n'] = int(b[3:]) if b.startswith('RDB') else 2
        save()
elif a[0] == 'rm': log('rm ' + last); C.pop(last, None); save()
elif a[0] == 'logs': pass
else: die('stub: ' + repr(a))
`

type redisState struct {
	C map[string]struct {
		N   int    `json:"n"`
		Rep string `json:"rep"`
	} `json:"c"`
	V   map[string]map[string]any `json:"v"`
	App map[string]bool           `json:"app"`
}

type stubHost struct {
	t   *testing.T
	dir string
	env []string
	// lost: the link breaks this long after a swap's command began (it
	// goes on by itself on the host, as quietScript is made to).
	lost time.Duration
}

func newStubHost(t *testing.T, extra int) *stubHost {
	t.Helper()
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("no python3")
	}
	dir := t.TempDir()
	h := &stubHost{t: t, dir: dir}
	w := func(n, s string) {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(s), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	w("docker", stubDocker)
	w("flock", "#!/bin/sh\nexit 0\n")
	st, _ := json.Marshal(map[string]any{"c": map[string]any{"live": map[string]any{"key": "", "n": 5, "rep": "", "run": true, "id": "r-live", "id2": ""}},
		"v": map[string]any{}, "app": map[string]bool{"aaa111": true}, "extra": extra})
	w("s.json", string(st))
	w("log", "")
	old := hostLock
	hostLock = filepath.Join(dir, "lock")
	t.Cleanup(func() { hostLock = old })
	h.env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"), "STUB="+dir)
	return h
}

func (h *stubHost) Run(ctx context.Context, argv []string, in io.Reader, out io.Writer) error {
	isSwap := argv[0] == "sh"
	var cmd *exec.Cmd
	if isSwap && h.lost > 0 {
		cmd = exec.Command(argv[0], argv[1:]...) // not ended with the link
		cmd.Env = h.env
		if err := cmd.Start(); err != nil {
			return err
		}
		h.t.Cleanup(func() { _ = cmd.Wait() })
		time.Sleep(h.lost)
		return errors.New("the host stopped answering")
	}
	cmd = exec.CommandContext(ctx, argv[0], argv[1:]...)
	if argv[0] == "docker" {
		cmd = exec.CommandContext(ctx, filepath.Join(h.dir, "docker"), argv[1:]...)
	}
	cmd.Env, cmd.Stdin, cmd.Stdout = h.env, in, out
	var se strings.Builder
	cmd.Stderr = &se
	err := cmd.Run()
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return &RunError{Argv: argv, Code: ee.ExitCode(), Stderr: se.String()}
	}
	return err
}

func (h *stubHost) state() (s redisState) {
	b, _ := os.ReadFile(filepath.Join(h.dir, "s.json"))
	_ = json.Unmarshal(b, &s)
	return s
}
func (h *stubHost) log() string { b, _ := os.ReadFile(filepath.Join(h.dir, "log")); return string(b) }

func readyStub(t *testing.T, h *stubHost) (*Manager, Restore) {
	m := mgrFor(t, h)
	tg := Target{Kind: Redis, Container: "live", App: "shop", Environment: "production"}
	const dump = "REDIS0011\xfa\x09redis-ver\x058.0.0\xff12345678"
	_, err := m.Begin(context.Background(), "s", "r", "x", tg, opener(dump), "")
	var need *ConfirmNeeded
	if !errors.As(err, &need) {
		t.Fatal(err)
	}
	r, err := m.Begin(context.Background(), "s", "r", "x", tg, opener(dump), need.Token)
	if err != nil {
		t.Fatal(err)
	}
	if r = waitState(t, m, r.ID); r.State != StateReady {
		t.Fatalf("%+v", r)
	}
	return m, r
}

// The page closes while redis copies.
func TestReviewRedisPageClosed(t *testing.T) {
	h := newStubHost(t, 0)
	h.env = append(h.env, "SLOW=0.5")
	m, r := readyStub(t, h)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for !strings.Contains(h.log(), "REPLICAOF "+r.Aside) {
			time.Sleep(10 * time.Millisecond)
		}
		cancel()
	}()
	_, err := yes(t, ctx, m.Swap, r.ID)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("the page was not closed during it: %v", err)
	}
	r = waitFor(t, m, r.ID, func(r Restore) bool { return r.Progress == "" })
	s := h.state()
	t.Logf("state=%s error=%q live=%+v app=%v\n%s", r.State, r.Error, s.C["live"], s.App, h.log())
	if r.State != StateSwapped || s.C["live"].Rep != "" || s.C["live"].N != 2 || !s.App["aaa111"] {
		t.Error("not swapped, still a replica, or the app is down")
	}
	if _, err := m.ThrowAway(context.Background(), r.ID, ""); !errors.Is(err, ErrState) {
		t.Errorf("throw away: %v", err)
	}
	if r, err = yes(t, context.Background(), m.Back, r.ID); err != nil || h.state().C["live"].N != 5 {
		t.Errorf("back: %v %+v", err, h.state().C["live"])
	}
}

// The app writes one key as soon as redis takes writes again.
func TestReviewRedisBusy(t *testing.T) {
	h := newStubHost(t, 1)
	m, r := readyStub(t, h)
	r, err := yes(t, context.Background(), m.Swap, r.ID)
	if err != nil || r.State != StateSwapped || !r.CanGoBack {
		t.Fatalf("%+v %v", r, err)
	}
	if r, err = yes(t, context.Background(), m.Back, r.ID); err != nil || r.State != StateReady {
		t.Fatalf("back: %+v %v", r, err)
	}
	if r, err = yes(t, context.Background(), m.Swap, r.ID); err != nil || r.State != StateSwapped {
		t.Fatalf("again: %+v %v", r, err)
	}
}

// NEW: the link breaks while the swap goes on, on the host. The state is
// taken from a look made before the swap ended.
func TestR2BLinkLostRedisThrowAway(t *testing.T) {
	h := newStubHost(t, 0)
	h.env = append(h.env, "SLOW=2")
	m, r := readyStub(t, h)
	h.lost = 200 * time.Millisecond // before the copy begins
	_, err := yes(t, context.Background(), m.Swap, r.ID)
	got, _ := m.Get(context.Background(), r.ID)
	t.Logf("swap: %v; state=%s error=%q", err, got.State, got.Error)
	time.Sleep(6 * time.Second)
	s := h.state()
	got, _ = m.Get(context.Background(), r.ID)
	t.Logf("later, on the host: live has %d keys (restored: 2), aside there=%v; ferrybox says %s, can go back=%v", s.C["live"].N, hasC(s, r.Aside), got.State, got.CanGoBack)
	if s.C["live"].N == 2 && got.State != StateSwapped {
		t.Error("the restored data is in use, ferrybox says it is not, with no way back")
	}
	h.lost = 0
	got, err = m.ThrowAway(context.Background(), r.ID, "")
	t.Logf("throw away, no yes asked: state=%s err=%v; the old data is in volume %s (there: %v)", got.State, err, r.Before, h.state().V[r.Before] != nil)
}

func hasC(s redisState, n string) bool { _, ok := s.C[n]; return ok }
