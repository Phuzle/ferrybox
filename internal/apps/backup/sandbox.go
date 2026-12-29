package backup

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"strings"
	"time"
)

// Sandbox is a test restore that really loads a dump: a short-lived database
// server of its own (a container without a network), the same check and load
// as a restore, a look at what is in it, then everything is removed. Nothing
// of the backed-up app is touched.
type Sandbox struct {
	Run Runner
	// Dir is a private folder for the dump while it is checked and loaded.
	Dir string
	// Image picks the server's image for a dump; DefaultImage if nil.
	Image func(d Dump) string
	// Memory limits the container (docker's --memory); "1g" if empty.
	Memory string
	// Prefix starts the container's name; "fbx-test-" if empty.
	Prefix string
}

// DefaultImage is the official image of the dump's kind: for PostgreSQL the
// major version that made it, so its psql reads the dump.
func DefaultImage(d Dump) string {
	switch d.Kind {
	case Postgres:
		if m, _, ok := version(d.Server); ok && m >= 10 {
			return fmt.Sprintf("postgres:%d-alpine", m)
		}
		return "postgres:17-alpine"
	case MySQL:
		if strings.Contains(strings.ToLower(d.Server), "mariadb") || d.Server == "" {
			return "mariadb:11.8"
		}
		return "mysql:8.4"
	case MongoDB:
		return "mongo:8"
	}
	return "redis:8-alpine"
}

// What each image prints when its first start is over.
var readyMark = map[string]string{
	Postgres: "PostgreSQL init process complete",
	MySQL:    "init process done. Ready for start up",
}

// roleRE finds the roles a PostgreSQL dump gives things to; the sandbox makes
// them, as a server it is restored to has them.
var roleRE = regexp.MustCompile(`(?m)(?:OWNER TO|GRANT [^\n;]* TO) ([a-z_][a-z0-9_$]*|"[^"\n]+");`)

// LoadDump loads one dump of kind (the file of a Sync source; database is its
// name in the source, "" for Redis) and says what is in it.
func (s *Sandbox) LoadDump(ctx context.Context, kind, database string, dump io.Reader) (Look, error) {
	if err := os.MkdirAll(s.Dir, 0o700); err != nil {
		return Look{}, err
	}
	f, err := os.CreateTemp(s.Dir, "test-*.dump")
	if err != nil {
		return Look{}, err
	}
	defer os.Remove(f.Name())
	_, err = io.Copy(f, dump)
	if err2 := f.Close(); err == nil {
		err = err2
	}
	if err != nil {
		return Look{}, err
	}
	open := func() (*os.File, error) { return os.Open(f.Name()) }
	r, err := open()
	if err != nil {
		return Look{}, err
	}
	d, err := Inspect(kind, r)
	r.Close()
	if err != nil {
		return Look{}, err
	}
	image := DefaultImage(d)
	if s.Image != nil {
		image = s.Image(d)
	}
	if database == "" || !dbNameRE.MatchString(database) {
		database = "restore"
	}
	if kind == MongoDB && len(d.Databases) == 1 && dbNameRE.MatchString(d.Databases[0]) {
		database = d.Databases[0]
	}
	if kind == Redis {
		database = ""
	}
	b := make([]byte, 4)
	_, _ = rand.Read(b)
	key := hex.EncodeToString(b)
	name := "fbx-test-" + key
	if s.Prefix != "" {
		name = s.Prefix + key
	}
	mem := s.Memory
	if mem == "" {
		mem = "1g"
	}
	args := []string{"docker", "run", "-d", "--name", name, "--label", LabelRestore + "=" + key, "--network", "none", "--memory", mem}
	switch kind {
	case Postgres:
		args = append(args, "-e", "POSTGRES_HOST_AUTH_METHOD=trust", "-e", "POSTGRES_DB="+database)
	case MySQL:
		args = append(args, "-e", "MARIADB_ALLOW_EMPTY_ROOT_PASSWORD=1", "-e", "MYSQL_ALLOW_EMPTY_PASSWORD=1", "-e", "MARIADB_DATABASE="+database, "-e", "MYSQL_DATABASE="+database)
	}
	if _, err := output(ctx, s.Run, append(args, image), nil); err != nil {
		return Look{}, fmt.Errorf("could not start a %s server to test the dump in: %w", kind, err)
	}
	// Removed whatever happens, with its volumes.
	defer func() { _ = s.Run.Run(context.Background(), []string{"docker", "rm", "-f", "-v", name}, nil, nil) }()
	t := Target{Kind: kind, Container: name, Database: database}
	e := &Engine{Run: s.Run}
	drv := e.driver(t)
	err = wait(ctx, 3*time.Minute, 500*time.Millisecond, func() (bool, error) {
		if m := readyMark[kind]; m != "" {
			logs, _ := output(ctx, s.Run, []string{"docker", "logs", name}, nil)
			if !strings.Contains(logs, m) {
				return false, nil
			}
		}
		_, err := drv.server(ctx)
		return err == nil, nil
	})
	if err != nil {
		return Look{}, fmt.Errorf("the %s server to test the dump in did not start: %w", kind, err)
	}
	if kind == Postgres {
		if err := s.roles(ctx, drv.(*pgDriver), f.Name()); err != nil {
			return Look{}, err
		}
	}
	r, err = open()
	if err != nil {
		return Look{}, err
	}
	p, err := e.Prepare(ctx, t, r)
	r.Close()
	if err != nil {
		return Look{}, err
	}
	if r, err = open(); err != nil {
		return Look{}, err
	}
	defer r.Close()
	return e.Load(ctx, p, r)
}

// roles makes the roles a PostgreSQL dump names.
func (s *Sandbox) roles(ctx context.Context, p *pgDriver, path string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	seen := map[string]bool{"postgres": true, "PUBLIC": true, "public": true}
	var q strings.Builder
	sc := bufio.NewScanner(f)
	sc.Buffer(make([]byte, 64<<10), 16<<20)
	for sc.Scan() {
		for _, m := range roleRE.FindAllStringSubmatch(sc.Text(), -1) {
			n := strings.Trim(m[1], `"`)
			if !seen[n] && len(seen) < 1000 {
				seen[n] = true
				fmt.Fprintf(&q, "DO $$BEGIN CREATE ROLE %s; EXCEPTION WHEN duplicate_object THEN NULL; END$$;\n", qident(n))
			}
		}
	}
	if err := sc.Err(); err != nil && !errors.Is(err, bufio.ErrTooLong) {
		return err
	}
	if q.Len() == 0 {
		return nil
	}
	_, err = p.sql(ctx, "postgres", q.String())
	return err
}

// TestDump is LoadDump in a few words, for Sync's test restores
// (drill.DumpLoader).
func (s *Sandbox) TestDump(ctx context.Context, kind, database string, dump io.Reader) (string, error) {
	l, err := s.LoadDump(ctx, kind, database, dump)
	if err != nil {
		return "", err
	}
	what := "tables"
	switch kind {
	case MongoDB:
		what = "collections"
	case Redis:
		what = "databases"
	}
	return fmt.Sprintf("%d %s, %d rows, %s", len(l.Tables), what, l.Rows(), bytesText(max(l.Size, 0))), nil
}
