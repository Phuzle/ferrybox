package backup

import (
	"context"
	"fmt"
	"io"
	"os"

	"github.com/Phuzle/ferrybox/internal/fsperm"
)

// FillWarning is said before an environment is filled from another one.
const FillWarning = "The data of the other environment may be about real people: names, addresses, passwords. " +
	"Everyone who can use this environment will see it. Fill it only if that is allowed, or with data that was made up."

// fillWarning says what a fill replaces, and FillWarning; first of all when
// it is production.
func fillWarning(from, to Target) string {
	what := fmt.Sprintf("The copy of %s is loaded next to %s, to look at; when you swap, it replaces the data in use there. ", envName(from), envName(to))
	if to.Environment == "production" {
		what = "This fills production. " + what
	}
	return what + FillWarning
}

func envName(t Target) string {
	if t.Environment != "" {
		return t.Environment + "'s " + t.Database
	}
	return t.Database
}

// FillFrom fills the database to (of one environment) with a dump of from
// (the same data service of another environment), the restore way: into a
// new database next to the one in use, to look at, then swap or throw away.
// The first request (no token) only warns (FillWarning) and gives a token;
// from is only read. dir is a private folder for the dump while it loads.
func (m *Manager) FillFrom(ctx context.Context, scope, service, label string, from, to Target, dir, token string) (Restore, error) {
	if from.Kind != to.Kind {
		return Restore{}, refuse("the two databases are not of the same kind (%s and %s)", from.Kind, to.Kind)
	}
	if from == to {
		return Restore{}, refuse("an environment cannot be filled from itself")
	}
	for _, t := range []Target{from, to} {
		if err := t.Check(); err != nil {
			return Restore{}, err
		}
	}
	target := fmt.Sprintf("fill %s %q in %q on %q from %q in %q on %q", to.Kind, to.Database, to.Container, to.Host, from.Database, from.Container, from.Host)
	if token == "" {
		tok, exp := m.Tokens.Issue(m.now(), target)
		return Restore{}, &ConfirmNeeded{Token: tok, Expires: exp, Target: target, Warning: fillWarning(from, to)}
	}
	if _, err := m.Tokens.Take(m.now(), token, target); err != nil {
		return Restore{}, err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return Restore{}, err
	}
	if _, err := fsperm.PrivateDir(dir); err != nil {
		return Restore{}, err
	}
	f, err := os.CreateTemp(dir, "fill-*.dump")
	if err != nil {
		return Restore{}, err
	}
	path := f.Name()
	cleanup := func() { _ = os.Remove(path) }
	err = m.engine(from).Dump(ctx, from, f)
	if err2 := f.Close(); err == nil {
		err = err2
	}
	open := func(context.Context) (io.ReadCloser, error) { return os.Open(path) }
	var p Plan
	if err == nil {
		p, err = m.prepare(ctx, to, open)
	}
	if err != nil {
		cleanup()
		return Restore{}, err
	}
	return m.start(ctx, scope, service, label, p, open, cleanup)
}
