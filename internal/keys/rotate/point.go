package rotate

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// identityKeywords are the lines of a host that a rotation changes.
var identityKeywords = []string{"identityfile", "identitiesonly", "identityagent"}

// identityLines are those lines of a ferrybox host, as options in text.
func identityLines(f *sshm.File, name string) ([]string, error) {
	opts, err := f.HostOptions(name)
	if err != nil {
		return nil, err
	}
	out := []string{}
	for _, o := range opts {
		if slices.Contains(identityKeywords, strings.ToLower(o.Keyword)) {
			out = append(out, strings.TrimSpace(o.String()))
		}
	}
	return out, nil
}

// setIdentity replaces a ferrybox host's identity lines, once more if someone
// else wrote the file meanwhile. change gets the lines there now and gives
// the new ones; ok false leaves the host alone.
func (s *Service) setIdentity(name string, change func(now []string) (next []string, ok bool, err error)) error {
	s.config.Lock()
	defer s.config.Unlock()
	var err error
	for range 3 {
		var c *sshm.Config
		if c, err = sshm.Load(s.Paths); err != nil {
			return err
		}
		var now, next []string
		var ok bool
		if now, err = identityLines(c.Ferrybox, name); err != nil {
			return err
		}
		if next, ok, err = change(now); err != nil || !ok {
			return err
		}
		var set []sshm.Option
		used := map[string]bool{}
		for _, l := range next {
			o, err := sshm.ParseOption(l)
			if err != nil {
				return err
			}
			used[strings.ToLower(o.Keyword)] = true
			set = append(set, o)
		}
		var unset []string
		for _, k := range identityKeywords {
			if !used[k] {
				unset = append(unset, k)
			}
		}
		var f *sshm.File
		if f, err = c.Ferrybox.SetHost(name, set, unset); err != nil {
			return err
		}
		if err = c.SaveFerrybox(f); !errors.Is(err, sshm.ErrChanged) {
			return err
		}
	}
	return err
}

// repoint makes a ferrybox host use the new key where it used the old one,
// keeping its other keys. What was there is saved before the file changes.
func (r *run) repoint(sv *Server, name string) error {
	file, err := keys.IdentityFile(r.s.Paths.Home, r.new)
	if err != nil {
		return err
	}
	want, err := sshm.IdentityOptions(file, r.s.AgentSocket)
	if err != nil {
		return err
	}
	f, err := newFinder(r.s.Remote, r.s.Paths.Home, r.old)
	if err != nil {
		return err
	}
	return r.s.setIdentity(name, func(now []string) ([]string, bool, error) {
		var next []string
		placed := false
		for _, l := range now {
			o, err := sshm.ParseOption(l)
			if err != nil {
				return nil, false, err
			}
			if !strings.EqualFold(o.Keyword, "IdentityFile") || len(o.Args) == 0 {
				continue
			}
			if pub, _ := f.publicOf(o.Args[0]); pub != nil && string(pub.Marshal()) == string(f.old.Marshal()) {
				if !placed {
					next = append(next, want[0].String())
					placed = true
				}
				continue
			}
			next = append(next, l)
		}
		if !placed { // it had the old key from elsewhere, e.g. ssh's defaults
			next = append([]string{want[0].String()}, next...)
		}
		for _, o := range want[1:] {
			next = append(next, o.String())
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		if sv.saved == nil {
			sv.saved = map[string]savedLines{}
		}
		before := now
		if was, ok := sv.saved[name]; ok && slices.Equal(was.After, now) {
			before = was.Before
		}
		sv.saved[name] = savedLines{Before: before, After: next}
		return next, true, r.s.repo.save(context.WithoutCancel(r.hard), r.id, sv)
	})
}

// unpoint gives a host its saved lines back, unless someone changed them
// since.
func (r *run) unpoint(sv *Server, name string) error {
	r.mu.Lock()
	was, ok := sv.saved[name]
	r.mu.Unlock()
	if !ok {
		return nil
	}
	err := r.s.setIdentity(name, func(now []string) ([]string, bool, error) {
		return was.Before, slices.Equal(now, was.After), nil
	})
	if err != nil && !errors.Is(err, sshm.ErrNoHost) {
		return fmt.Errorf("the old settings of %s could not be put back: %w", name, err)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(sv.saved, name)
	return r.s.repo.save(context.WithoutCancel(r.hard), r.id, sv)
}
