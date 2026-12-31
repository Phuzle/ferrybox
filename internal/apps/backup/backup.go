// Package backup loads a database dump back (part 9 of Apps, and Sync's own
// restores). The dump goes into a NEW, empty database next to the one in use;
// the user looks at what is in it (tables, rows, size) and then swaps it in or
// throws it away. The old database stays, under another name, until the user
// removes it, so a swap has a way back.
//
// Rules this package keeps:
//   - Everything is checked before anything changes: a dump that is cut off,
//     from a newer server, with statements that reach outside its own
//     database, or too big for the disk is refused first.
//   - A database in use is never dropped, emptied or written to. Only the
//     swap changes which one is in use, and only with a yes (a confirm token
//     bound to exactly that swap).
//   - Only what this package made is ever removed: the new database of a
//     restore that was not swapped in, the old one after a swap once the user
//     says so, and containers and volumes labelled with LabelRestore.
//
// PostgreSQL, MySQL and MariaDB, and MongoDB get a database of their own on the
// same server. Redis is the whole server: its dump goes into a new container
// next to the old one, and the swap copies it over by replication.
package backup

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

// Kinds of database, the same words as Sync's sources (pull.KindPostgres...).
const (
	Postgres = "postgres"
	MySQL    = "mysql" // MySQL and MariaDB
	MongoDB  = "mongodb"
	Redis    = "redis"
)

// LabelRestore is on every container and volume a restore makes; its value is
// the restore's key. Nothing without it is ever removed.
const LabelRestore = "com.phuzle.ferrybox.restore"

// Target is a database in use: the server's container on the host the Runner
// reaches, and the database's name in it (none for Redis, whose dump is the
// whole server).
type Target struct {
	// Host is where the container runs ("" for this machine).
	Host      string `json:"host,omitempty"`
	Kind      string `json:"kind"`
	Container string `json:"container"`
	Database  string `json:"database,omitempty"`
	// App and Environment are whose database it is, when an app's: its
	// containers are stopped during a swap.
	App         string `json:"app,omitempty"`
	Environment string `json:"environment,omitempty"`
}

// Errors.
var (
	// ErrRefused: the restore was refused before anything changed. The
	// error's text says why and what to do.
	ErrRefused = errors.New("refused")
	// ErrNotFound: no such restore.
	ErrNotFound = errors.New("no such restore")
	// ErrState: the restore is not in a state that allows this.
	ErrState = errors.New("not now")
)

// refuse makes an error that wraps ErrRefused.
func refuse(format string, a ...any) error {
	return fmt.Errorf("%w: %s", ErrRefused, fmt.Sprintf(format, a...))
}

var (
	// A database's name. The names this package makes from it go into SQL
	// and commands; a name outside this set is refused, not quoted.
	dbNameRE = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_-]{0,39}$`)
	// A container's name, as Docker allows it.
	containerRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)
	keyRE       = regexp.MustCompile(`^[a-z0-9]{6,16}$`)
)

// Check says whether t can be restored into, without asking the server.
func (t Target) Check() error {
	switch t.Kind {
	case Postgres, MySQL, MongoDB:
		if !dbNameRE.MatchString(t.Database) {
			return refuse("the database's name %q has characters a restore does not handle (letters, digits, _ and - only, at most 40); load it by hand", clip(t.Database))
		}
	case Redis:
		if t.Database != "" {
			return refuse("a redis dump is the whole server: give no database")
		}
	default:
		return refuse("%q is not a database kind a restore knows (postgres, mysql, mongodb, redis)", clip(t.Kind))
	}
	return t.checkPlace()
}

// checkPlace checks the kind and the container only.
func (t Target) checkPlace() error {
	switch t.Kind {
	case Postgres, MySQL, MongoDB, Redis:
	default:
		return refuse("%q is not a database kind a restore knows (postgres, mysql, mongodb, redis)", clip(t.Kind))
	}
	if !containerRE.MatchString(t.Container) {
		return refuse("name the container the database runs in")
	}
	return nil
}

// Names are where the new database goes (Aside) and where the old one goes
// at the swap (Before). For Redis, Aside is a container and Before a volume.
type Names struct {
	Aside  string `json:"aside"`
	Before string `json:"before"`
}

// NamesFor gives the names of a restore of t with key.
func NamesFor(t Target, key string) Names {
	if t.Kind == Redis {
		return Names{Aside: t.Container + "-restore-" + key, Before: t.Container + "-before-" + key}
	}
	return Names{Aside: t.Database + "_restore_" + key, Before: t.Database + "_before_" + key}
}

// Table is one table (a collection for MongoDB, a numbered database for
// Redis) as Look found it. Rows is exact for tables up to exactUpTo bytes and
// the server's own estimate above that; -1 is not known.
type Table struct {
	Name string `json:"name"`
	Rows int64  `json:"rows"`
	Size int64  `json:"size"`
}

// Look is what is in a database.
type Look struct {
	Tables []Table `json:"tables"`
	Size   int64   `json:"size"`
	// About: the rows are the server's estimates, not counted (PostgreSQL's
	// database in use: a count could run its code).
	About bool `json:"about,omitempty"`
}

// Rows is the sum of the tables' known rows.
func (l Look) Rows() int64 {
	var n int64
	for _, t := range l.Tables {
		if t.Rows > 0 {
			n += t.Rows
		}
	}
	return n
}

// exactUpTo is the largest table whose rows are counted one by one.
const exactUpTo = 64 << 20

func clip(s string) string {
	if len(s) > 60 {
		s = s[:60] + "…"
	}
	return strings.ToValidUTF8(s, "?")
}

// wait polls f every step until it says done, gives an error, or d passes.
func wait(ctx context.Context, d, step time.Duration, f func() (bool, error)) error {
	end := time.Now().Add(d)
	for {
		ok, err := f()
		if err != nil || ok {
			return err
		}
		if time.Now().After(end) {
			return context.DeadlineExceeded
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(step):
		}
	}
}
