package backup

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/Phuzle/ferrybox/internal/sync/pull"
)

// Engine does the steps of a restore on one kind of server: check, load,
// look, swap (and back), drop. Manager keeps the restores and their states;
// a test restore uses the Engine on a short-lived server (Sandbox).
type Engine struct {
	Run Runner
	// Margin is how much disk is left free after a load, on top of twice the
	// dump's size (DefaultMargin if 0).
	Margin int64
	// Owner is this ferrybox's id (apps.Owner.ID): a swap on an app's host
	// checks the host's OwnerFile names it. "" checks nothing (this machine,
	// tests).
	Owner string
}

// CodeWarning is said before the yes of a PostgreSQL restore whose dump has
// functions, procedures or triggers: in the official image the app's user
// is a superuser, and they run with its rights once the app uses them.
const CodeWarning = "This backup has its own functions. They will run as the database's superuser; restore it only if you trust where it comes from."

// DefaultMargin is the disk a load leaves free on top of twice the dump.
const DefaultMargin = 256 << 20

// Plan is a restore that was checked and may start. Nothing has changed yet.
type Plan struct {
	Target Target `json:"target"`
	Key    string `json:"key"`
	Names
	Dump Dump `json:"dump"`
	// Server is the version of the server it goes into.
	Server string `json:"server"`
	// Free is the disk free where the server keeps its data, Need what the
	// load wants.
	Free     int64    `json:"free"`
	Need     int64    `json:"need"`
	Warnings []string `json:"warnings,omitempty"`
}

// KeyFor makes the key of a restore of a dump into t: the same dump into the
// same database gives the same names, so a second load of it is refused
// until the first is thrown away.
func KeyFor(t Target, dumpSum string) string {
	h := sha256.Sum256([]byte(t.Host + "\x00" + t.Kind + "\x00" + t.Container + "\x00" + t.Database + "\x00" + dumpSum))
	return hex.EncodeToString(h[:])[:8]
}

// Prepare checks everything before anything changes, and refuses (an error
// that wraps ErrRefused) a dump that is cut off or not of t's kind, from a
// newer server or tool, with lines that reach outside its database, too big
// for the disk, or names that are taken.
func (e *Engine) Prepare(ctx context.Context, t Target, dump io.Reader) (Plan, error) {
	if err := t.Check(); err != nil {
		return Plan{}, err
	}
	d, err := Inspect(t.Kind, dump)
	if err != nil {
		return Plan{}, err
	}
	p := Plan{Target: t, Dump: d, Key: KeyFor(t, d.Sum)}
	p.Names = NamesFor(t, p.Key)
	drv := e.driver(t)
	if p.Server, err = drv.server(ctx); err != nil {
		return Plan{}, err
	}
	if t.Kind == Postgres && t.Database == "postgres" {
		return Plan{}, refuse("the database postgres is the server's own and cannot be swapped; load the dump into another one by hand")
	}
	// What a swap cannot move is refused before the load, not after it.
	if c, ok := drv.(interface{ canSwap(context.Context) error }); ok {
		if err := c.canSwap(ctx); err != nil {
			return Plan{}, err
		}
	}
	switch t.Kind {
	case Postgres:
		if newer(d.Server, p.Server, true) {
			return Plan{}, refuse("the dump is from PostgreSQL %s, newer than this server (%s); load it into a server at least as new", d.Server, p.Server)
		}
		psql, err := drv.tool(ctx)
		if err != nil {
			return Plan{}, err
		}
		if !psqlRestricts(psql) {
			return Plan{}, errNoRestrict(psql)
		}
		if newer(d.Tool, psql, false) {
			return Plan{}, refuse("the dump was made by pg_dump %s, newer than the psql here (%s), which may not read it; update the server's image first", d.Tool, psql)
		}
		if d.Code {
			p.Warnings = append(p.Warnings, CodeWarning)
		}
		if others, owner, err := drv.(*pgDriver).otherOwners(ctx); err != nil {
			return Plan{}, err
		} else if len(others) > 0 {
			p.Warnings = append(p.Warnings, fmt.Sprintf("in %s, %s own tables, not the database's owner %s; after the swap everything restored is %s's, so they may get \"permission denied\" until you give them their rights again", t.Database, strings.Join(others, ", "), owner, owner))
		}
	case MySQL:
		dumpMaria, serverMaria := strings.Contains(strings.ToLower(d.Server), "mariadb"), strings.Contains(strings.ToLower(p.Server), "mariadb")
		switch {
		case dumpMaria != serverMaria && d.Server != "":
			p.Warnings = append(p.Warnings, fmt.Sprintf("the dump is from %s and this server is %s; it may not load, and then nothing is changed", d.Server, p.Server))
		case newer(d.Server, p.Server, false):
			return Plan{}, refuse("the dump is from version %s, newer than this server (%s); load it into a server at least as new", d.Server, p.Server)
		}
	case MongoDB:
		if newer(d.Server, p.Server, false) {
			return Plan{}, refuse("the dump is from MongoDB %s, newer than this server (%s); load it into a server at least as new", d.Server, p.Server)
		}
		if len(d.Databases) > 1 && !slices.Contains(d.Databases, t.Database) {
			return Plan{}, refuse("the archive holds the databases %s, not %s", strings.Join(d.Databases, ", "), t.Database)
		}
		if len(d.Databases) > 1 {
			p.Warnings = append(p.Warnings, "the archive holds more databases; only "+t.Database+" is loaded")
		}
	case Redis:
		if newer(d.Server, p.Server, false) {
			return Plan{}, refuse("the dump is from Redis %s, newer than this server (%s), which cannot read it", d.Server, p.Server)
		}
		if err := drv.(*redisDriver).canHold(ctx, d); err != nil {
			return Plan{}, err
		}
	}
	if p.Free, err = drv.free(ctx); err != nil {
		return Plan{}, err
	}
	margin := e.Margin
	if margin == 0 {
		margin = DefaultMargin
	}
	before, err := beforeSize(ctx, drv, t)
	if err != nil {
		return Plan{}, err
	}
	if p.Need = 2*d.Size + before + margin; p.Free < p.Need {
		return Plan{}, refuse("too little disk: loading this dump and keeping what is there now needs %s free and there is %s", bytesText(p.Need), bytesText(p.Free))
	}
	if t.Kind != MongoDB && t.Kind != Redis {
		ok, err := drv.exists(ctx, t.Database)
		if err != nil {
			return Plan{}, err
		}
		if !ok {
			return Plan{}, refuse("there is no database %s on this server", t.Database)
		}
	}
	for _, n := range []string{p.Aside, p.Before} {
		ok, err := drv.exists(ctx, n)
		if err != nil {
			return Plan{}, err
		}
		if ok {
			return Plan{}, refuse("%s is there already: this dump was loaded before; throw that one away first", n)
		}
	}
	return p, nil
}

// beforeSize is the disk a swap needs to keep the database in use. The SQL
// servers rename it. MongoDB copies each collection to its new name before
// it removes the old one. Redis saves it in the container, then in a volume
// (its file is smaller than the memory it uses).
func beforeSize(ctx context.Context, drv driver, t Target) (int64, error) {
	if t.Kind != MongoDB && t.Kind != Redis {
		return 0, nil
	}
	l, err := drv.look(ctx, t.Database, false)
	if t.Kind == Redis {
		l.Size *= 2
	}
	return max(l.Size, 0), err
}

// Load loads the dump of p into a new database (p.Aside) and looks at it.
// The dump is checked again as it goes in, and must be the one p checked. If
// anything fails, the new database is removed; the one in use is never
// touched.
func (e *Engine) Load(ctx context.Context, p Plan, dump io.Reader) (Look, error) {
	drv := e.driver(p.Target)
	if ok, err := drv.exists(ctx, p.Aside); err != nil || ok {
		return Look{}, errors.Join(refuse("%s is there already", p.Aside), err)
	}
	if err := drv.create(ctx, p.Aside, p.Key); err != nil {
		return Look{}, err
	}
	sum := sha256.New()
	err := drv.load(ctx, p.Aside, p.Dump, pull.CheckedDump(p.Target.Kind, io.TeeReader(dump, sum)))
	if err == nil && hex.EncodeToString(sum.Sum(nil)) != p.Dump.Sum {
		err = errors.New("the dump changed after it was checked")
	}
	var l Look
	if err == nil {
		l, err = drv.look(ctx, p.Aside, true)
	}
	if err != nil {
		// Never the one in use: p.Aside is a name this restore made.
		if err2 := drv.drop(ctx, p.Aside, p.Key); err2 != nil {
			err = fmt.Errorf("%w (and %s could not be removed: %v)", err, p.Aside, err2)
		}
		return Look{}, fmt.Errorf("the load failed, nothing in use was changed: %w", err)
	}
	return l, nil
}

// Look says what is in a database of t's server: name, or the one in use for
// "".
func (e *Engine) Look(ctx context.Context, t Target, name string) (Look, error) {
	if name == "" {
		name = t.Database
	}
	return e.driver(t).look(ctx, name, false)
}

// NotCopied says what the database in use has that a restore does not bring
// along ("" for nothing), for the user to see before the swap: PostgreSQL
// keeps some settings and rights beside the database, not in its dump.
func (e *Engine) NotCopied(ctx context.Context, t Target) (string, error) {
	if t.Kind != Postgres {
		return "", nil
	}
	return e.driver(t).(*pgDriver).notCopied(ctx)
}

// Swap puts in where the database in use is, and that one at out, which must
// not be there yet. Swap(Aside, Before) swaps a restore in, Swap(Before,
// Aside) goes back. For an app's database (t.App set) it runs under the
// host's lock with the app stopped (quietRunner); ErrBusy when the host is
// busy. Warnings are what went wrong that did not stop it.
func (e *Engine) Swap(ctx context.Context, t Target, in, out, key string) (warnings []string, err error) {
	if err := t.Check(); err != nil {
		return nil, err
	}
	live := t.Database
	if t.Kind == Redis {
		live = t.Container
	}
	if in == live || out == live || in == out || in == "" || out == "" {
		return nil, errors.New("a swap needs two other names than the one in use")
	}
	var q Runner
	if t.App != "" || t.Environment != "" {
		q = quietRunner{r: e.Run, app: t.App, env: t.Environment, owner: e.Owner, key: key, warn: &warnings}
	}
	drv := e.driverWith(t, q)
	if ok, err := drv.exists(ctx, in); err != nil || !ok {
		return nil, errors.Join(fmt.Errorf("%s is not there", in), err)
	}
	if t.Kind != Redis { // the redis swap removes what is left of its own
		if ok, err := drv.exists(ctx, out); err != nil || ok {
			return nil, errors.Join(fmt.Errorf("%s is there already", out), err)
		}
	}
	return warnings, drv.swap(ctx, in, out, key)
}

// Swapped says from what is on t's server whether Swap(in, out) took place,
// after one that was cut off or whose answer was lost.
func (e *Engine) Swapped(ctx context.Context, t Target, in, out, key string) (bool, error) {
	return e.driver(t).swapped(ctx, in, out, key)
}

// Dump writes a dump of the database in use to w, made by the server's own
// tool in its container and checked as Sync checks a backup. It only reads.
func (e *Engine) Dump(ctx context.Context, t Target, w io.Writer) error {
	if err := t.Check(); err != nil {
		return err
	}
	script, args := map[string]string{Postgres: pgScript, MySQL: myScript, MongoDB: mongoScript, Redis: redisScript}[t.Kind], []string{"dump", t.Database}
	switch t.Kind {
	case MongoDB:
		args = append(args, "")
	case Redis:
		args = []string{"rdb"}
	}
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := shell(ctx, e.Run, t.Container, script, args, nil, dumpWriter{pw})
		pw.CloseWithError(err)
		done <- err
	}()
	_, err := io.Copy(w, pull.CheckedDump(t.Kind, pr))
	pr.CloseWithError(errors.New("stopped"))
	return errors.Join(err, <-done)
}

// Drop removes name, a database this restore made. It is never the one in
// use.
func (e *Engine) Drop(ctx context.Context, t Target, name, key string) error {
	if name == "" || name == t.Database || name == t.Container {
		return errors.New("that is the one in use")
	}
	return e.driver(t).drop(ctx, name, key)
}

func bytesText(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d KiB", (n+1023)/1024)
}
