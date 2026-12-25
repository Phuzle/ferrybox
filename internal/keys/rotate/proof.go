package rotate

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/agent"
	"github.com/Phuzle/ferrybox/internal/remotesh"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// settings is `ssh -G`: keywords in lower case, every value of each.
type settings map[string][]string

func (s settings) get(k string) string {
	if v := s[k]; len(v) > 0 && v[0] != "none" {
		return v[0]
	}
	return ""
}

// readSettings asks ssh what it would use for dest.
func readSettings(ctx context.Context, bin string, args []string, dest string) (settings, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, append(append([]string{"-G"}, args...), "--", dest)...).Output()
	if err != nil {
		return nil, fmt.Errorf("ssh -G %s: %w", dest, err)
	}
	s := settings{}
	for _, l := range strings.Split(string(out), "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), " "); ok {
			s[k] = append(s[k], v)
		}
	}
	return s, nil
}

// routeKeywords are what a proof takes from the user's configuration: how to
// reach the server and how to know it is the right one. Everything else is
// left out by not being here: identities, certificates, agents, control
// sockets, commands, forwards, other ways to log in.
var routeKeywords = []string{
	"hostname", "port", "user", "hostkeyalias", "proxycommand", "proxyusefdpass",
	"userknownhostsfile", "globalknownhostsfile", "knownhostscommand", "revokedhostkeys", "checkhostip",
	"kexalgorithms", "ciphers", "macs", "hostkeyalgorithms", "casignaturealgorithms", "pubkeyacceptedalgorithms",
	"addressfamily", "bindaddress", "bindinterface", "ipqos", "requiredrsasize",
}

// proofSettings end the proof's configuration: one key, from one agent, and
// no other way in.
const proofSettings = `  IdentityFile %s
  IdentityAgent %s
  IdentitiesOnly yes
  CertificateFile none
  PreferredAuthentications publickey
  PubkeyAuthentication yes
  PasswordAuthentication no
  KbdInteractiveAuthentication no
  GSSAPIAuthentication no
  HostbasedAuthentication no
  StrictHostKeyChecking yes
  UpdateHostKeys no
  BatchMode yes
  ControlMaster no
  ControlPath none
  ControlPersist no
  ForwardAgent no
  ForwardX11 no
  ClearAllForwardings yes
  PermitLocalCommand no
  RemoteCommand none
  RequestTTY no
  ConnectTimeout 10
  ServerAliveInterval 10
  ServerAliveCountMax 3
`

// proof logs in to one destination with one key and nothing else, and knows
// whether that key was really used. It lives in a private folder with its
// own ssh configuration and an agent that holds only that key; Close removes
// both.
type proof struct {
	dest   string
	key    keys.Key
	remote keys.Remote
	dir    string
	srv    *agent.Server
	signed atomic.Int64
}

// oneKey is an agent.Keys with a single key.
type oneKey struct {
	key    keys.Key
	signer ssh.Signer
}

func (o oneKey) List() ([]keys.Key, error)           { return []keys.Key{o.key}, nil }
func (o oneKey) Signer(keys.Key) (ssh.Signer, error) { return o.signer, nil }

// newProof prepares logins to dest with k. base says which ssh and which
// configuration the user's own logins use.
func newProof(ctx context.Context, m *keys.Manager, k keys.Key, dest string, base keys.Remote) (*proof, error) {
	return newProofAs(ctx, m, k, dest, "", base)
}

// newProofAs is newProof with another user on the server ("" is the
// configuration's). Only the last login gets it, never a jump host.
func newProofAs(ctx context.Context, m *keys.Manager, k keys.Key, dest, user string, base keys.Remote) (_ *proof, err error) {
	signer, err := m.Signer(k)
	if err != nil {
		return nil, err
	}
	bin := base.SSH
	if bin == "" {
		bin = "ssh"
	}
	was, err := readSettings(ctx, bin, base.Args, dest)
	if err != nil {
		return nil, err
	}
	if user != "" {
		was["user"] = []string{user}
	}
	p := &proof{dest: dest, key: k, remote: base}
	// MkdirTemp makes it 0700; the short name keeps the socket's path legal.
	if p.dir, err = os.MkdirTemp("", "fbrot"); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			p.Close()
		}
	}()
	pub, cfg, sock := filepath.Join(p.dir, "key.pub"), filepath.Join(p.dir, "config"), filepath.Join(p.dir, "a")
	if strings.ContainsAny(p.dir, " \t\"'%$") {
		return nil, fmt.Errorf("the temporary folder %s has a character ssh_config cannot take", p.dir)
	}
	if err = os.WriteFile(pub, []byte(k.PublicKey+"\n"), 0o600); err != nil {
		return nil, err
	}
	var b strings.Builder
	b.WriteString("Host *\n")
	jumps := was.get("proxyjump") != ""
	for _, kw := range routeKeywords {
		if kw == "proxycommand" && jumps {
			continue // ours, below
		}
		for _, v := range was[kw] {
			b.WriteString("  " + kw + " " + v + "\n")
		}
	}
	if j := was.get("proxyjump"); j != "" {
		cmd, err := jumpCommand(bin, base.Args, j)
		if err != nil {
			return nil, err
		}
		b.WriteString("  ProxyCommand " + cmd + "\n")
	}
	fmt.Fprintf(&b, proofSettings, pub, sock)
	if err = os.WriteFile(cfg, []byte(b.String()), 0o600); err != nil {
		return nil, err
	}
	p.remote.SSH, p.remote.Args = bin, []string{"-F", cfg}

	// ssh must read the route back as it was: ssh -G prints some values
	// (paths with spaces) in a way that a file does not mean the same.
	now, err := readSettings(ctx, bin, p.remote.Args, dest)
	if err != nil {
		return nil, err
	}
	for _, kw := range routeKeywords {
		if kw == "proxycommand" && jumps {
			continue
		}
		if !slices.Equal(was[kw], now[kw]) {
			return nil, fmt.Errorf("ferrybox cannot copy the setting %s of %s for a login with only the new key", kw, dest)
		}
	}
	if ids := now["identityfile"]; len(ids) != 1 || ids[0] != pub {
		return nil, fmt.Errorf("ssh would offer other keys too: %v", ids)
	}

	a := agent.New(oneKey{k, signer}, agent.ConfirmFunc(func(context.Context, agent.Request) error {
		p.signed.Add(1)
		return nil
	}), slog.New(slog.DiscardHandler))
	if p.srv, err = agent.Listen(sock, a); err != nil {
		return nil, err
	}
	go p.srv.Serve()
	return p, nil
}

// Close ends the agent and removes the folder.
func (p *proof) Close() {
	if p.srv != nil {
		p.srv.Close()
	}
	os.RemoveAll(p.dir)
}

// login logs in and out again. It works only if the server ran our command
// and the key was used for it: a server that lets anyone in proves nothing.
func (p *proof) login(ctx context.Context, remote keys.Remote) error {
	b := make([]byte, 8)
	rand.Read(b)
	nonce := "ferrybox-in-" + hex.EncodeToString(b)
	before := p.signed.Load()
	out, err := remote.Run(ctx, p.dest, "echo "+nonce)
	if err != nil {
		return err
	}
	if !strings.Contains(out, nonce) {
		return errors.New("the server did not run ferrybox's command")
	}
	if p.signed.Load() == before {
		return keys.ErrUnproved
	}
	return nil
}

// jumpCommand is ProxyJump jumps as a ProxyCommand. ssh would give the jump
// the proof's own configuration; this gives it the user's, since only the
// last login is being proved.
func jumpCommand(bin string, args []string, jumps string) (string, error) {
	hops := strings.Split(jumps, ",")
	words := append([]string{bin}, args...)
	if len(hops) > 1 {
		words = append(words, "-J", strings.Join(hops[:len(hops)-1], ","))
	}
	last := hopDest(hops[len(hops)-1])
	if last == "" || strings.HasPrefix(last, "-") {
		return "", fmt.Errorf("ferrybox cannot read the jump host in %q", jumps)
	}
	for i, w := range words {
		words[i] = remotesh.Quote(sshm.EscapePercent(w))
	}
	return strings.Join(words, " ") + " -W '[%h]:%p' -- " + remotesh.Quote(sshm.EscapePercent(last)), nil
}

// hopDest is one ProxyJump hop ([user@]host[:port] or ssh://...) as ssh takes
// a destination: a port needs the ssh:// form.
func hopDest(hop string) string {
	hop = strings.TrimSpace(hop)
	if strings.HasPrefix(hop, "ssh://") {
		return hop
	}
	host := hop[strings.LastIndex(hop, "@")+1:]
	i := strings.LastIndex(host, ":")
	if i < 0 || strings.Count(host, ":") > 1 && !strings.Contains(host, "]:") {
		return strings.Trim(hop, "[]")
	}
	return "ssh://" + hop
}
