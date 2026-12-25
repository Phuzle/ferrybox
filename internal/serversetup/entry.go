package serversetup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/sshm"
)

// readSome reads r to its end and keeps at most most bytes.
func readSome(r io.Reader, most int64) string {
	b, _ := io.ReadAll(io.LimitReader(r, most))
	io.Copy(io.Discard, io.LimitReader(r, 1<<20)) // a server that goes on for ever is cut off
	return string(b)
}

// enter gives one of ferrybox's hosts the new user and key, and tries it as
// the user would. A host of the user's own configuration is left alone: the
// run shows its lines.
func (w *work) enter() error {
	b := w.run.basis
	if b.Entry != EntryChanged {
		return nil
	}
	set, err := w.s.entry(b.User, w.key)
	if err != nil {
		return err
	}
	old, backup, err := w.s.setEntry(b.Host, set)
	if err != nil {
		return fmt.Errorf("the server is ready, but ferrybox could not change its host entry: %w. Its lines should be:\n%s", err, w.run.After.Lines)
	}
	ctx, cancel := context.WithTimeout(w.hard, connectWait)
	defer cancel()
	remote, forget := w.asking(w.s.remote("-o", "PreferredAuthentications=publickey"))
	defer forget()
	_, err = remote.Run(ctx, b.Host, "true")
	if err == nil {
		w.s.log.Info("server setup: host entry changed", "host", b.Host, "backup", backup)
		return nil
	}
	if backup == "" { // it had these lines before
		return fmt.Errorf("the host entry has the setup's user and key, but ssh %s did not work with it: %s", b.Host, cleanError(err))
	}
	if b.has(pluginSSHD) { // the old lines would not get in either
		return fmt.Errorf("the server is ready and the host entry has the new user and key, but ssh %s did not work with it: %s. The entry as it was is in %s", b.Host, cleanError(err), backup)
	}
	if old == nil {
		return fmt.Errorf("ssh %s did not work: %s", b.Host, cleanError(err))
	}
	if _, _, back := w.s.setEntry(b.Host, old); back != nil {
		return fmt.Errorf("ssh %s did not work with the new user and key (%s), and the old lines could not be put back: %w. They are in %s", b.Host, cleanError(err), back, backup)
	}
	return fmt.Errorf("ssh %s did not work with the new user and key, so its old settings are back: %s", b.Host, cleanError(err))
}

// loginKeywords are the lines of a host that a setup changes.
var loginKeywords = []string{"user", "identityfile", "identitiesonly", "identityagent"}

// setEntry makes set the login lines of a ferrybox host, after a backup of
// the file, once more if someone else wrote it meanwhile. old are the lines
// as they were, nil if they were the same.
func (s *Service) setEntry(host string, set []sshm.Option) (old []sshm.Option, backup string, err error) {
	s.config.Lock()
	defer s.config.Unlock()
	for range 3 {
		var c *sshm.Config
		if c, err = sshm.Load(s.Paths); err != nil {
			return nil, "", err
		}
		h, ok := c.Host(host, sshm.LocalUser())
		if !ok || h.Source != sshm.FromFerrybox {
			return nil, "", fmt.Errorf("%s is not one of ferrybox's hosts any more", host)
		}
		opts, err := c.Ferrybox.HostOptions(host)
		if err != nil {
			return nil, "", err
		}
		old = []sshm.Option{}
		for _, o := range opts {
			if slices.Contains(loginKeywords, strings.ToLower(o.Keyword)) {
				old = append(old, o)
			}
		}
		if slices.EqualFunc(old, set, func(a, b sshm.Option) bool { return a.String() == b.String() }) {
			return nil, "", nil
		}
		var unset []string
		for _, k := range loginKeywords {
			if !slices.ContainsFunc(set, func(o sshm.Option) bool { return strings.EqualFold(o.Keyword, k) }) {
				unset = append(unset, k)
			}
		}
		f, err := c.Ferrybox.SetHost(host, set, unset)
		if err != nil {
			return nil, "", err
		}
		backup, err = c.SaveFerryboxBackup(f, s.Now())
		if err == nil {
			return old, backup, nil
		}
		if !errors.Is(err, sshm.ErrChanged) {
			return nil, backup, err
		}
		time.Sleep(50 * time.Millisecond)
	}
	return nil, "", sshm.ErrChanged
}
