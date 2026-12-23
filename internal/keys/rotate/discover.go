package rotate

import (
	"bytes"
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	"golang.org/x/crypto/ssh"
	sshagent "golang.org/x/crypto/ssh/agent"

	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// codeHosts take keys in their own settings page, not in authorized_keys.
var codeHosts = []string{"github.com", "gitlab.com", "bitbucket.org", "dev.azure.com", "visualstudio.com", "codeberg.org",
	"git.sr.ht", "hf.co", "launchpad.net", "gitea.com"}

func isCodeHost(hostname, user string) bool {
	hostname = strings.ToLower(hostname)
	for _, h := range codeHosts {
		if hostname == h || strings.HasSuffix(hostname, "."+h) {
			return true
		}
	}
	return user == "git" || strings.HasPrefix(hostname, "git-codecommit.")
}

// found is one destination as ssh resolves it.
type found struct {
	dest, address, hostname, user string
	hops                          []string // destinations, first hop first
	namesOld                      bool
	unreadable                    []string // identity files ferrybox could not read
}

// finder resolves destinations against the current ssh configuration.
type finder struct {
	remote keys.Remote
	home   string
	old    ssh.PublicKey

	mu    sync.Mutex
	cache map[string]*found
}

func newFinder(remote keys.Remote, home string, old keys.Key) (*finder, error) {
	pub, _, err := keys.ParsePublic([]byte(old.PublicKey))
	if err != nil {
		return nil, err
	}
	return &finder{remote: remote, home: home, old: pub, cache: map[string]*found{}}, nil
}

func (f *finder) resolve(ctx context.Context, dest string) (*found, error) {
	f.mu.Lock()
	r := f.cache[dest]
	f.mu.Unlock()
	if r != nil {
		return r, nil
	}
	bin := f.remote.SSH
	if bin == "" {
		bin = "ssh"
	}
	s, err := readSettings(ctx, bin, f.remote.Args, dest)
	if err != nil {
		return nil, err
	}
	r = &found{dest: dest, hostname: strings.ToLower(s.get("hostname")), user: s.get("user")}
	r.address = r.user + "@" + net.JoinHostPort(r.hostname, s.get("port"))
	if j := s.get("proxyjump"); j != "" {
		for _, h := range strings.Split(j, ",") {
			r.hops = append(r.hops, hopDest(h))
		}
		r.address += " via " + j
	} else if c := s.get("proxycommand"); c != "" {
		// The command may name the host itself (%n, or a typed name), so
		// two names are one server only when it is the same text.
		r.address += " via " + c
	}
	for _, file := range s["identityfile"] {
		if file == "none" {
			continue
		}
		switch pub, ok := f.publicOf(file); {
		case pub != nil && bytes.Equal(pub.Marshal(), f.old.Marshal()):
			r.namesOld = true
		case !ok:
			r.unreadable = append(r.unreadable, file)
		}
	}
	f.mu.Lock()
	f.cache[dest] = r
	f.mu.Unlock()
	return r, nil
}

// publicOf is the public key an IdentityFile stands for (nil: no file), and
// false for a file that is there but does not say.
func (f *finder) publicOf(file string) (ssh.PublicKey, bool) {
	if rest, ok := strings.CutPrefix(file, "~/"); ok {
		file = filepath.Join(f.home, rest)
	}
	file = strings.NewReplacer("%%", "%", "%d", f.home).Replace(file)
	there := false
	for _, p := range []string{file, file + ".pub"} {
		st, err := os.Stat(p)
		if err != nil || !st.Mode().IsRegular() || st.Size() > 96<<10 {
			continue
		}
		data, err := os.ReadFile(p)
		if err != nil {
			there = true
			continue
		}
		there = true
		if !keys.LooksPrivate(data) {
			if pub, _, err := keys.ParsePublic(data); err == nil {
				return pub, true
			}
			continue
		}
		if pub := keys.PublicFromPrivate(data); pub != nil {
			clear(data)
			return pub, true
		}
		if k, err := keys.ParsePrivate(data, nil); err == nil {
			clear(data)
			return k.Pub, true
		}
		clear(data)
	}
	return nil, !there
}

// resolveAll resolves many destinations, a few at a time. One that ssh
// cannot read is left out.
func (f *finder) resolveAll(ctx context.Context, dests []string) map[string]*found {
	out := map[string]*found{}
	var mu sync.Mutex
	var wg sync.WaitGroup
	sem := make(chan struct{}, 8)
	for _, d := range dests {
		wg.Go(func() {
			sem <- struct{}{}
			defer func() { <-sem }()
			if r, err := f.resolve(ctx, d); err == nil {
				mu.Lock()
				out[d] = r
				mu.Unlock()
			}
		})
	}
	wg.Wait()
	return out
}

// names lists the concrete host names in the ssh configuration.
func (s *Service) names() ([]sshm.Host, error) {
	c, err := sshm.Load(s.Paths)
	if err != nil {
		return nil, err
	}
	return slices.DeleteFunc(c.Hosts(sshm.LocalUser()), func(h sshm.Host) bool { return h.Shadowed }), nil
}

func hostRef(h sshm.Host) HostRef {
	return HostRef{Name: h.Name, Source: string(h.Source), File: h.File, Line: h.Line}
}

// discover finds the servers that use old: where ferrybox put it, every host
// in the ssh configuration that names it, jump hosts that do, and on. scanned
// are the other known hosts (with scan), which may or may not have it.
// Nothing is contacted.
func (s *Service) discover(ctx context.Context, old keys.Key, on []string, scan bool) (servers, scanned []Server, warnings []string, err error) {
	hosts, err := s.names()
	if err != nil {
		return nil, nil, nil, err
	}
	f, err := newFinder(s.Remote, s.Paths.Home, old)
	if err != nil {
		return nil, nil, nil, err
	}
	refs := map[string]HostRef{}
	var dests []string
	for _, h := range hosts {
		refs[h.Name] = hostRef(h)
		dests = append(dests, h.Name)
	}
	wanted := map[string]bool{}
	for _, d := range append(slices.Clone(old.Hosts), on...) {
		wanted[d] = true
		if _, ok := refs[d]; !ok && !slices.Contains(dests, d) {
			dests = append(dests, d)
		}
	}
	all := f.resolveAll(ctx, dests)
	for _, d := range dests {
		if all[d] == nil {
			warnings = append(warnings, fmt.Sprintf("ssh cannot read the settings of %s, so it was left out", d))
		}
	}
	// Jump hosts, and theirs. ProxyJump may name an address that is no host
	// of its own in the configuration.
	jump := map[string]bool{}
	queue := slices.Clone(dests)
	for depth := 0; len(queue) > 0 && depth < 8; depth++ {
		var next []string
		for _, d := range queue {
			r := all[d]
			if r == nil {
				continue
			}
			for _, h := range r.hops {
				jump[h] = true
				if all[h] == nil && !slices.Contains(next, h) {
					next = append(next, h)
				}
			}
		}
		for d, r := range f.resolveAll(ctx, next) {
			all[d] = r
		}
		for _, d := range next {
			if all[d] != nil {
				dests = append(dests, d)
			}
		}
		queue = next
	}

	byAddress := map[string]int{}
	add := func(list *[]Server, index map[string]int, d string, r *found) {
		i, ok := index[r.address]
		if !ok {
			i = len(*list)
			index[r.address] = i
			srv := Server{Dest: d, Kind: KindAddress, Address: r.address, Hosts: []HostRef{}, State: Pending}
			if isCodeHost(r.hostname, r.user) {
				srv.Kind, srv.State = KindElsewhere, Elsewhere
				srv.Detail = "ferrybox cannot change the key here: add the new key and remove the old one in its settings, then skip it"
			}
			*list = append(*list, srv)
		}
		srv := &(*list)[i]
		if r.namesOld {
			ref, ok := refs[d]
			if !ok {
				ref = HostRef{Name: d}
			}
			srv.Hosts = append(srv.Hosts, ref)
		}
		if srv.Kind == KindAddress {
			if _, ok := refs[d]; ok {
				srv.Kind = KindHost
			}
		}
		if srv.Kind != KindElsewhere && jump[d] {
			srv.Kind = KindJump
		}
		for _, h := range r.hops {
			if hr := all[h]; hr != nil && !slices.Contains(srv.Jumps, hr.address) {
				srv.Jumps = append(srv.Jumps, hr.address)
			}
		}
	}
	unreadable := map[string]bool{}
	for _, d := range dests {
		if r := all[d]; r != nil {
			for _, u := range r.unreadable {
				unreadable[u] = true
			}
			if r.namesOld || wanted[d] {
				add(&servers, byAddress, d, r)
			}
		}
	}
	if scan {
		index := map[string]int{}
		for _, d := range dests {
			r := all[d]
			if r == nil {
				continue
			}
			if _, ok := byAddress[r.address]; !ok && !isCodeHost(r.hostname, r.user) {
				add(&scanned, index, d, r)
			}
		}
	}
	for u := range unreadable {
		warnings = append(warnings, fmt.Sprintf("%s is a key file that does not say which key it is, so hosts that use it are not listed", u))
	}
	slices.Sort(warnings)
	if agentHolds(f.old) {
		warnings = append(warnings, "your own ssh-agent holds the old key too: hosts that name no key may be using it (look for it on all hosts to find them)")
	}
	number(servers)
	return servers, scanned, warnings, nil
}

func number(servers []Server) {
	for i := range servers {
		servers[i].ID = i + 1
	}
}

// agentHolds reports whether the ssh-agent of the user's session has pub.
func agentHolds(pub ssh.PublicKey) bool {
	sock := os.Getenv("SSH_AUTH_SOCK")
	if sock == "" {
		return false
	}
	c, err := net.DialTimeout("unix", sock, time.Second)
	if err != nil {
		return false
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(2 * time.Second))
	list, err := sshagent.NewClient(c).List()
	if err != nil {
		return false
	}
	return slices.ContainsFunc(list, func(k *sshagent.Key) bool { return bytes.Equal(k.Blob, pub.Marshal()) })
}
