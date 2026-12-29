package drill

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Phuzle/ferrybox/internal/sync/drill/sqlitecheck"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
	"github.com/Phuzle/ferrybox/internal/sync/pull"
	"github.com/Phuzle/ferrybox/internal/sync/restore"
	"github.com/Phuzle/ferrybox/internal/sync/store"
)

const (
	// MaxDatabases is how many databases of a snapshot are opened.
	MaxDatabases = 50
	maxProblems  = 50
	maxOdd       = 100
	// maxDepth and maxImplied limit the copy's folders: an entry deeper than
	// that is not written, and folders that no entry names cost a backup
	// nothing to ask for.
	maxDepth   = 100
	maxImplied = 100_000
	// maxGivenUp databases that took too long or too much memory end the
	// step: the rest would likely do the same.
	maxGivenUp = 2
	// maxRecheck damaged blobs are marked after a test; a scrub finds more.
	maxRecheck = 1000
	// maxListed is how many tables of all databases together are kept.
	maxListed = 2000
	// sqliteMagic starts every SQLite database.
	sqliteMagic = "SQLite format 3\x00"

	notTested = "Not tested, only checked that the bytes are intact"
)

// reasons a test ends early. The text is for the user.
var (
	errCancelled = errors.New("cancelled")
	errStopping  = errors.New("ferrybox stopped")
	errTooLong   = errors.New("the test took too long. Nothing is known to be wrong with the backup")
	errGone      = errors.New("the backup was removed while it was tested")
)

// noSpaceError: the copy does not fit.
type noSpaceError struct{ need, free int64 }

func (e noSpaceError) Error() string {
	return fmt.Sprintf("not enough disk space: the test needs %s free, and there is %s. Nothing is wrong with the backup", size(e.need), size(e.free))
}

// source reads the store for a test. It lets backups go first, counts what
// it read, and remembers what was damaged.
type source struct {
	restore.Source
	wait func(context.Context) error
	read func(int)
	bad  []string // digests
	// machine is an error that is this machine's, not the backup's.
	machine error
}

func (s *source) Snapshot(ctx context.Context, tenant, job, tag string) ([]byte, error) {
	b, err := s.Source.Snapshot(ctx, tenant, job, tag)
	if err != nil {
		s.machine = err
	}
	return b, err
}

func (s *source) Blob(ctx context.Context, tenant, digest string) ([]byte, error) {
	if s.wait != nil {
		if err := s.wait(ctx); err != nil {
			return nil, err
		}
	}
	b, err := s.Source.Blob(ctx, tenant, digest)
	if err != nil {
		if damaged(err) {
			s.bad = append(s.bad, digest)
		} else {
			s.machine = err
		}
		return nil, err
	}
	if s.read != nil {
		s.read(len(b))
	}
	return b, nil
}

// damaged says that err is about the backup: a blob that is damaged or no
// longer there.
func damaged(err error) bool {
	e, ok := store.AsError(err)
	return errors.Is(err, store.ErrBlobDamaged) || errors.Is(err, restore.ErrDamaged) || ok && e.Code == "BLOB_UNKNOWN"
}

func diskFull(err error) bool {
	return errors.Is(err, syscall.ENOSPC) || errors.Is(err, syscall.EDQUOT)
}

// badName says that the disk here refused an entry for its name.
func badName(err error) bool {
	for _, e := range []error{restore.ErrTooDeep, restore.ErrTooManyFolders, os.ErrExist, os.ErrInvalid, syscall.EINVAL, syscall.EILSEQ, syscall.ENAMETOOLONG} {
		if errors.Is(err, e) {
			return true
		}
	}
	return false
}

// opened says whether a source of this kind is restored and looked at. The
// rest are dumps, and kinds this ferrybox does not know.
func opened(kind string) bool { return kind == "folder" || kind == "file" || kind == "sqlite" }

func sourceOf(p string) string { s, _, _ := strings.Cut(p, "/"); return s }

// room is how much disk a copy of snap's opened sources takes.
func room(snap *restore.Snapshot) (files int, bytes, disk int64) {
	kinds := kindsOf(snap)
	// The folders above an entry are made too, named or not.
	folders, implied := map[string]bool{}, 0
	for _, e := range snap.Manifest.Entries {
		if e.Type == "dir" {
			folders[e.Path] = true
		}
	}
	for _, e := range snap.Manifest.Entries {
		if !opened(kinds[sourceOf(e.Path)]) || strings.Count(e.Path, "/") >= maxDepth {
			continue
		}
		for p := e.Path; implied < maxImplied; implied++ {
			i := strings.LastIndexByte(p, '/')
			if i < 0 || folders[p[:i]] {
				break // and so are those above it
			}
			p = p[:i]
			folders[p] = true
		}
	}
	disk = int64(implied) * 4096
	for _, e := range snap.Manifest.Entries {
		if e.Type == "file" {
			files++
			bytes += *e.Size
		}
		if opened(kinds[sourceOf(e.Path)]) {
			disk += 4096
			if e.Type == "file" {
				disk += (*e.Size + 4095) &^ 4095
			}
		}
	}
	return files, bytes, disk
}

func kindsOf(snap *restore.Snapshot) map[string]string {
	out := map[string]string{}
	for _, s := range snap.Manifest.Sources {
		out[s.Name] = s.Kind
	}
	return out
}

// work is one test being carried out. Only its goroutine uses it, but for
// t, which is behind Tester.mu.
type work struct {
	r     *Tester
	t     *Test // see edit
	snap  *restore.Snapshot
	src   *source
	dir   string // the temporary folder
	kinds map[string]string
	c     *counts

	skip      map[string]bool   // paths that were not restored
	failed    map[string]bool   // by source
	odd       map[string]bool   // by source
	untested  map[string]string // by source: what was not tested
	details   map[string]string // by source
	loaded    map[string]bool   // dumps loaded by Tester.Loader, by source
	databases map[string]int    // opened, by source
	tables    int
	listed    int
	rows      int64
	files     int
	// stopped is why a database could not be looked at (limits, a crash).
	stopped error
}

func (w *work) edit(f func(*Test)) { w.r.edit(w.t, f) }

func (w *work) step(id string) {
	w.edit(func(t *Test) {
		for i := range t.Steps {
			if t.Steps[i].ID == id {
				t.Step, t.Steps[i].Result = i+1, StepRunning
			}
		}
	})
}

func (w *work) stepDone(id, result, detail string) {
	w.edit(func(t *Test) {
		for i := range t.Steps {
			if t.Steps[i].ID == id {
				t.Steps[i].Result, t.Steps[i].Detail = result, detail
			}
		}
	})
}

func (w *work) problem(p, text string) {
	w.failed[sourceOf(p)] = true
	if len(w.t.Problems) >= maxProblems {
		return
	}
	w.edit(func(t *Test) {
		t.Problems = append(t.Problems, Problem{Path: sqlitecheck.Clean(p), Text: text})
	})
}

// strange adds what is odd. partly says that it only means that something
// was not tested.
func (w *work) strange(src string, partly bool, o Odd) {
	if partly {
		w.untested[src] = o.Text
	} else {
		w.odd[src] = true
	}
	w.edit(func(t *Test) {
		if len(t.Odd) < maxOdd {
			t.Odd = append(t.Odd, o)
		}
	})
}

// run does the steps. A returned error means that the test could not be
// carried out; what is wrong with the backup is in the Test.
func (w *work) run(ctx context.Context) error {
	w.skip, w.failed, w.odd = map[string]bool{}, map[string]bool{}, map[string]bool{}
	w.untested, w.details, w.databases = map[string]string{}, map[string]string{}, map[string]int{}
	w.loaded = map[string]bool{}
	w.kinds = kindsOf(w.snap)
	err := w.steps(ctx)
	if c := context.Cause(ctx); c != nil {
		err = c
	}
	w.src.wait, w.src.read = nil, nil

	// Whatever happened, the copy goes, and the user can see that it did.
	w.step(StepDelete)
	if rmErr := os.RemoveAll(w.dir); rmErr != nil {
		w.r.log.Error("sync: test restore: the copy could not be deleted", "test", w.t.ID, "err", plain(rmErr))
		w.stepDone(StepDelete, StepFailed, "The copy could not be deleted. It is tried again when ferrybox starts")
	} else {
		w.stepDone(StepDelete, StepOK, "")
	}
	return err
}

func (w *work) steps(ctx context.Context) error {
	if err := w.restore(ctx); err != nil {
		return err
	}
	if err := w.checkFiles(ctx); err != nil {
		return err
	}
	if err := w.checkDatabases(ctx); err != nil {
		return err
	}
	return w.checkDumps(ctx)
}

func (w *work) restore(ctx context.Context) error {
	w.step(StepRestore)
	part := w.snap.Filter(func(e protocol.Entry) bool { return opened(w.kinds[sourceOf(e.Path)]) })
	to := filepath.Join(w.dir, "files")
	if err := os.Mkdir(to, 0o700); err != nil {
		return err
	}
	res, err := part.ToDir(ctx, to, restore.Options{Plain: true, MaxDepth: maxDepth, MaxImplied: maxImplied})
	if err != nil {
		return err
	}
	w.files = res.Files
	lost, names, refused := 0, map[string]int{}, map[string]bool{}
	for _, p := range res.Problems {
		w.skip[p.Path] = true
		src := sourceOf(p.Path)
		switch {
		case damaged(p.Err):
			lost++
			w.problem(p.Path, "It cannot be restored: some of its data is missing or damaged")
		case diskFull(p.Err):
			return noSpaceError{w.r.floor(), w.r.freeNow()}
		case badName(p.Err):
			names[src]++
			refused[p.Path] = true
		default:
			return fmt.Errorf("a file could not be copied: %w", p.Err)
		}
	}
	if len(refused) > 0 {
		// Not the backup's fault: check that their bytes are there, all in
		// one pass, as there can be very many.
		res, err := part.Filter(func(e protocol.Entry) bool { return within(refused, e.Path) }).Verify(ctx)
		if err != nil {
			return err
		}
		for _, q := range res.Problems {
			if !damaged(q.Err) {
				return fmt.Errorf("reading the backup: %w", q.Err)
			}
			lost++
			w.problem(q.Path, "It cannot be restored: some of its data is missing or damaged")
		}
	}
	for _, s := range slices.Sorted(mapKeys(names)) {
		w.strange(s, false, Odd{Code: OddNames, Text: fmt.Sprintf("%s in %s cannot be written on this machine: their names differ only in upper and lower case, its disk cannot hold them, or they are in too many folders. Their bytes are intact",
			plural(names[s], "entry", "entries"), s)})
	}
	detail := plural(res.Files, "file", "files") + ", " + size(res.Bytes)
	switch {
	case lost > 0:
		w.stepDone(StepRestore, StepFailed, detail+"; "+plural(lost, "file", "files")+" cannot be restored")
	case len(names) > 0:
		w.stepDone(StepRestore, StepOdd, detail)
	default:
		w.stepDone(StepRestore, StepOK, detail)
	}
	return nil
}

// checkFiles compares the copy with the backup's list.
func (w *work) checkFiles(ctx context.Context) error {
	w.step(StepFiles)
	root, err := os.OpenRoot(filepath.Join(w.dir, "files"))
	if err != nil {
		return err
	}
	defer root.Close()
	want, bad := 0, 0
	perSource := map[string]int{}
	for _, e := range w.snap.Manifest.Entries {
		src := sourceOf(e.Path)
		if e.Type != "file" || !opened(w.kinds[src]) {
			continue
		}
		if ctx.Err() != nil {
			return context.Cause(ctx)
		}
		want++
		perSource[src]++
		if w.skipped(e.Path) {
			continue
		}
		fi, err := root.Lstat(e.Path)
		if err != nil || !fi.Mode().IsRegular() || fi.Size() != *e.Size {
			bad++
			w.skip[e.Path] = true
			w.problem(e.Path, "It is not complete after restoring it")
		}
	}
	for _, s := range w.snap.Manifest.Sources {
		if !opened(s.Kind) {
			continue
		}
		n := perSource[s.Name]
		w.details[s.Name] = plural(n, "file", "files")
		if n == 0 {
			w.strange(s.Name, false, Odd{Code: OddNoFiles, Text: s.Name + " has no files"})
		}
	}
	switch {
	case want == 0:
		w.stepDone(StepFiles, StepSkipped, "There are none")
	case bad > 0 || len(w.failed) > 0:
		w.stepDone(StepFiles, StepFailed, "Not all of the "+plural(want, "file", "files")+" are complete")
	default:
		w.stepDone(StepFiles, StepOK, "All of the "+plural(want, "file", "files")+" are complete")
	}
	return nil
}

// skipped says that p, or a folder above it, was not restored.
func (w *work) skipped(p string) bool { return within(w.skip, p) }

// within says that p, or a folder above it, is in set.
func within(set map[string]bool, p string) bool {
	for {
		if set[p] {
			return true
		}
		i := strings.LastIndexByte(p, '/')
		if i < 0 {
			return false
		}
		p = p[:i]
	}
}

// candidate is a file that is, or should be, an SQLite database.
type candidate struct {
	path, source string
	bytes        int64
	should       bool // its source says so
	// live: it is a plain copy of a file whose newest rows can be in
	// another one, the write-ahead log. SQLite sources are copied whole.
	live bool
}

func (w *work) find(ctx context.Context, root *os.Root) (list []candidate, err error) {
	for _, e := range w.snap.Manifest.Entries {
		src := sourceOf(e.Path)
		kind := w.kinds[src]
		if e.Type != "file" || !opened(kind) || w.skipped(e.Path) {
			continue
		}
		c := candidate{path: e.Path, source: src, bytes: *e.Size, should: kind == "sqlite"}
		if !c.should {
			if *e.Size < 512 {
				continue
			}
			if ctx.Err() != nil {
				return nil, context.Cause(ctx)
			}
			f, err := root.Open("files/" + e.Path)
			if err != nil {
				return nil, err
			}
			b := make([]byte, 20)
			_, err = io.ReadFull(f, b)
			f.Close()
			if err != nil {
				return nil, err
			}
			if string(b[:len(sqliteMagic)]) != sqliteMagic {
				continue
			}
			c.live = b[18] == 2 || b[19] == 2 // the format versions; 2 is WAL
		}
		list = append(list, c)
	}
	return list, nil
}

func (w *work) checkDatabases(ctx context.Context) error {
	w.step(StepDatabases)
	root, err := os.OpenRoot(w.dir)
	if err != nil {
		return err
	}
	defer root.Close()
	list, err := w.find(ctx, root)
	if err != nil {
		return err
	}
	if err := root.Mkdir("check", 0o700); err != nil {
		return err
	}
	sizes := map[string]int64{}
	for _, e := range w.snap.Manifest.Entries {
		if e.Type == "file" {
			sizes[e.Path] = *e.Size
		}
	}
	done, bad, gaveUp, oddBefore := 0, 0, 0, len(w.odd)
	names := newNamer()
	for i, c := range list {
		name := names.unique(sqlitecheck.Clean(c.path))
		if i >= MaxDatabases {
			w.c.kept[name] = true
			w.strange(c.source, true, Odd{Code: OddTooMany, Text: fmt.Sprintf("Only the first %d databases were opened, of %d", MaxDatabases, len(list))})
			for _, r := range list[i+1:] {
				if ctx.Err() != nil {
					return context.Cause(ctx)
				}
				w.c.kept[names.unique(sqlitecheck.Clean(r.path))] = true
			}
			break
		}
		d := Database{Path: name, Source: c.source, Bytes: c.bytes, Tables: []Table{}}
		if err := w.r.yield(ctx, w.t); err != nil {
			return err
		}
		hot := c.live || !c.should && (sizes[c.path+"-wal"] > 0 || sizes[c.path+"-journal"] > 0)
		if hot {
			// What is in the main file alone may be old or half written.
			w.c.kept[name] = true
			d.Result, d.Detail = NotTested, "It may have been copied while its app used it, and lack its newest rows, so it was not opened"
			w.strange(c.source, true, Odd{Code: OddInUse, Database: name,
				Text: base(name) + " may have been copied while its app used it, and lack its newest rows, so it was not tested. Back it up as an SQLite database instead of in a folder"})
		} else if gaveUp >= maxGivenUp {
			w.c.kept[name] = true
			d.Result, d.Detail = NotTested, "Not opened: databases before it took too long or too much memory"
			w.untested[c.source] = d.Detail
		} else {
			// A name of ferrybox's own: nothing about the file the process
			// opens comes from the backup but its bytes.
			link := "check/" + strconv.Itoa(i) + ".db"
			if err := root.Rename("files/"+c.path, link); err != nil {
				return fmt.Errorf("opening a database: %w", err)
			}
			rep, err := w.r.Checker.Run(ctx, filepath.Join(w.dir, link), limitFor(c.bytes))
			if ctx.Err() != nil {
				return context.Cause(ctx)
			}
			if err != nil {
				if errors.Is(err, sqlitecheck.ErrTooSlow) || errors.Is(err, sqlitecheck.ErrTooBig) {
					gaveUp++
				}
				w.c.kept[name] = true
				text := sentence(plain(err))
				d.Result, d.Detail = NotTested, text
				w.untested[c.source] = text
				w.r.log.Warn("sync: test restore: a database was not checked", "test", w.t.ID, "err", plain(err))
				if w.stopped == nil {
					w.stopped = err
				}
			} else {
				done++
				w.report(&d, c, rep)
				if d.Result == Failed {
					bad++
				}
			}
			w.databases[c.source]++
		}
		w.edit(func(t *Test) { t.Databases = append(t.Databases, d) })
	}
	w.gone(names.taken)

	perSource := map[string][2]int{}
	for _, d := range w.t.Databases {
		v := perSource[d.Source]
		perSource[d.Source] = [2]int{v[0] + 1, v[1] + d.TableCount}
	}
	for s, v := range perSource {
		text := plural(v[0], "database", "databases") + ", " + plural(v[1], "table", "tables")
		if w.kinds[s] == "sqlite" {
			w.details[s] = text
		} else {
			w.details[s] += ", " + text
		}
	}
	detail := plural(done, "database", "databases") + ", " + plural(w.tables, "table", "tables")
	switch {
	case len(list) == 0 && len(w.odd) == oddBefore:
		w.stepDone(StepDatabases, StepSkipped, "There are none")
	case bad > 0:
		w.stepDone(StepDatabases, StepFailed, detail+"; "+strconv.Itoa(bad)+" damaged")
	case w.stopped != nil:
		w.stepDone(StepDatabases, StepFailed, sentence(plain(w.stopped)))
	case len(w.odd) > oddBefore || len(w.untested) > 0:
		w.stepDone(StepDatabases, StepOdd, detail)
	default:
		w.stepDone(StepDatabases, StepOK, detail)
	}
	return nil
}

// report puts what the process said of a database into d.
func (w *work) report(d *Database, c candidate, rep *sqlitecheck.Report) {
	d.Check, d.TableCount, d.Result = rep.Check, rep.TableCount, Passed
	w.tables += rep.TableCount
	rep.Tables = rep.Tables[:min(len(rep.Tables), maxListed-w.listed)]
	w.listed += len(rep.Tables)
	before := w.c.before[d.Path]
	names := newNamer()
	now := map[string]int64{}
	limit := w.r.now().Add(-rememberRows)
	for _, t := range rep.Tables {
		out := Table{Name: names.unique(t.Name), Rows: t.Rows}
		switch {
		case t.Virtual:
			out.Note = "a virtual table: not counted"
		case t.Rows == nil:
			out.Note = "it could not be counted"
		default:
			d.Rows += *t.Rows
			now[out.Name] = *t.Rows
			b, ok := before[out.Name]
			if !ok {
				break
			}
			n, at := b.rows, b.at
			if *t.Rows == 0 && n == 0 {
				if had, when := b.had(limit); had > 0 {
					n, at = had, when
				}
			}
			out.Before = &n
			if d.BeforeAt < at {
				d.BeforeAt = at
			}
			if *t.Rows == 0 && n > 0 && rep.Status != sqlitecheck.Damaged {
				d.Result = OddResult
				w.strange(c.source, false, Odd{Code: OddTableEmpty, Database: d.Path, Table: out.Name, Before: &n, BeforeAt: at,
					Text: fmt.Sprintf("%s has 0 rows, %s before", out.Name, number(n))})
			}
		}
		d.Tables = append(d.Tables, out)
	}
	w.rows += d.Rows
	if rep.Status == sqlitecheck.Damaged {
		w.c.kept[d.Path] = true
		d.Result = Failed
		if len(rep.Problems) > 0 {
			d.Detail = rep.Problems[0]
		}
		for _, p := range rep.Problems {
			w.problem(c.path, p)
		}
		return
	}
	w.c.now[d.Path] = now
	if len(rep.Tables) < rep.TableCount {
		w.strange(c.source, true, Odd{Code: OddTooMany, Database: d.Path,
			Text: fmt.Sprintf("Only the first %d tables of %s were counted, of %s", len(rep.Tables), base(d.Path), number(int64(rep.TableCount)))})
	} else {
		for _, name := range slices.Sorted(mapKeys(before)) {
			if n, at := before[name].had(limit); n > 0 && !names.taken[name] {
				w.c.gone[d.Path] = append(w.c.gone[d.Path], name)
				d.Result = OddResult
				w.strange(c.source, false, Odd{Code: OddTableGone, Database: d.Path, Table: name, Before: &n, BeforeAt: at,
					Text: fmt.Sprintf("%s is gone, it had %s before", name, plural64(n, "row", "rows"))})
			}
		}
	}
	if rep.TableCount == 0 {
		d.Result = OddResult
		w.strange(c.source, false, Odd{Code: OddNoTables, Database: d.Path, Text: base(d.Path) + " has no tables"})
	}
	if rep.Check != sqlitecheck.Full {
		d.Detail = "It uses functions or a sort order that only its app has, so only part of it could be checked"
		if d.Result == Passed {
			d.Result = Partial
		}
		w.strange(c.source, true, Odd{Code: OddQuickCheck, Database: d.Path,
			Text: base(d.Path) + " could be checked only in part: it uses functions or a sort order that only its app has"})
	}
}

// gone says which databases earlier tests had and this backup has not.
func (w *work) gone(names map[string]bool) {
	for _, d := range slices.Sorted(mapKeys(w.c.before)) {
		if names[d] || w.c.kept[d] {
			continue
		}
		src := sourceOf(d)
		if w.failed[src] {
			w.c.kept[d] = true // most likely what could not be restored
			continue
		}
		if _, ok := w.kinds[src]; !ok {
			continue // the job no longer backs that up
		}
		limit := w.r.now().Add(-rememberRows)
		for _, name := range slices.Sorted(mapKeys(w.c.before[d])) {
			if n, _ := w.c.before[d][name].had(limit); n > 0 {
				w.c.gone[d] = append(w.c.gone[d], name)
			}
		}
		w.strange(src, false, Odd{Code: OddDatabaseGone, Database: d, Text: base(d) + " is gone, an earlier test found it"})
	}
}

func (w *work) checkDumps(ctx context.Context) error {
	w.step(StepDumps)
	part := w.snap.Filter(func(e protocol.Entry) bool { return !opened(w.kinds[sourceOf(e.Path)]) })
	res, err := part.Verify(ctx)
	if err != nil {
		return err
	}
	bad := map[string]bool{}
	for _, p := range res.Problems {
		if !damaged(p.Err) {
			return fmt.Errorf("reading the backup: %w", p.Err)
		}
		if !bad[p.Path] {
			bad[p.Path] = true
			w.problem(p.Path, "Some of its data is missing or damaged")
		}
	}
	perSource := map[string]int{}
	for _, e := range part.Manifest.Entries {
		perSource[sourceOf(e.Path)]++
	}
	dumps := 0
	for _, s := range w.snap.Manifest.Sources {
		if opened(s.Kind) {
			continue
		}
		dumps++
		if perSource[s.Name] == 0 {
			w.strange(s.Name, false, Odd{Code: OddNoFiles, Text: s.Name + " has no files"})
		}
	}
	loaded := 0
	if w.r.Loader != nil && len(bad) == 0 {
		var err error
		if loaded, err = w.loadDumps(ctx, part); err != nil {
			return err
		}
	}
	switch {
	case dumps == 0:
		w.stepDone(StepDumps, StepSkipped, "There are none")
	case len(bad) > 0:
		w.stepDone(StepDumps, StepFailed, plural(len(bad), "dump is", "dumps are")+" damaged")
	case loaded > 0 && loaded == dumps:
		w.stepDone(StepDumps, StepOK, "Loaded into a database of its own")
	default:
		w.stepDone(StepDumps, StepOK, notTested)
	}
	return nil
}

// DumpLoader loads a database dump into a database of its own, that it
// removes after, and says in a few words what was in it (internal/apps/backup's
// Sandbox). kind is the source's (postgres, mysql, mongodb, redis), database
// the dump's name in it ("" for redis).
type DumpLoader interface {
	TestDump(ctx context.Context, kind, database string, dump io.Reader) (string, error)
}

// loadDumps loads each dump with the Tester's Loader: the test restore uses
// the restore's own step. It gives how many sources loaded whole.
func (w *work) loadDumps(ctx context.Context, part *restore.Snapshot) (int, error) {
	n := 0
	for _, s := range w.snap.Manifest.Sources {
		if opened(s.Kind) || !pull.IsDumpKind(s.Kind) {
			continue
		}
		ok, found := true, false
		var said []string
		for _, e := range part.Manifest.Entries {
			if e.Type != "file" || sourceOf(e.Path) != s.Name {
				continue
			}
			found = true
			db := ""
			if s.Kind != pull.KindRedis {
				db = strings.TrimSuffix(strings.TrimSuffix(base(e.Path), ".sql"), ".archive")
			}
			pr, pw := io.Pipe()
			go func() { pw.CloseWithError(part.WriteFile(ctx, e.Path, pw)) }()
			text, err := w.r.Loader.TestDump(ctx, s.Kind, db, pr)
			pr.CloseWithError(errors.New("stopped"))
			if ctx.Err() != nil {
				return n, ctx.Err()
			}
			if err != nil {
				ok = false
				w.problem(e.Path, "It does not load: "+err.Error())
				continue
			}
			said = append(said, text)
		}
		if ok && found {
			n++
			w.loaded[s.Name] = true
			w.details[s.Name] = "Loaded: " + strings.Join(said, "; ")
		}
	}
	return n, nil
}

// conclude puts the result together.
func (w *work) conclude(t *Test) {
	has := map[string]bool{}
	for _, s := range w.snap.Manifest.Sources {
		p := Part{Source: s.Name, Kind: s.Kind, Result: Passed, Detail: w.details[s.Name]}
		switch {
		case w.failed[s.Name]:
			p.Result = Failed
		case w.odd[s.Name]:
			p.Result = OddResult
		case !opened(s.Kind) && !w.loaded[s.Name]:
			p.Result, p.Detail = NotTested, notTested
		case w.untested[s.Name] != "":
			p.Result = Partial
		}
		has[p.Result] = true
		t.Parts = append(t.Parts, p)
	}
	switch {
	case has[Failed]:
		t.Result = Failed
	case has[OddResult]:
		t.Result = OddResult
	case has[Partial], has[NotTested] && has[Passed]:
		t.Result = Partial
	case has[NotTested]:
		t.Result = NotTested
	default:
		t.Result = Passed
	}
	t.Summary = w.summary(t)
}

func (w *work) summary(t *Test) string {
	switch t.Result {
	case Failed:
		if len(t.Problems) > 0 {
			s := t.Problems[0]
			if n := len(t.Problems) - 1; n > 0 {
				return fmt.Sprintf("%s: %s, and %d more", base(s.Path), s.Text, n)
			}
			return base(s.Path) + ": " + s.Text
		}
	case OddResult:
		for _, o := range t.Odd {
			switch o.Code {
			case OddInUse, OddTooMany, OddQuickCheck:
				continue
			}
			if o.Table != "" {
				return base(o.Database) + ": " + o.Text
			}
			return o.Text
		}
	case NotTested:
		return notTested
	}
	s := plural(w.files, "file", "files") + " restored"
	if w.tables > 0 {
		s = fmt.Sprintf("Opened: %s, %s; %s", plural(w.tables, "table", "tables"), plural64(w.rows, "row", "rows"), plural(w.files, "file", "files"))
	}
	if t.Result == Partial {
		var not []string
		for _, p := range t.Parts {
			if p.Result != Passed {
				not = append(not, p.Source)
			}
		}
		s += ". Not fully tested: " + strings.Join(not, ", ")
	}
	return s
}

// limitFor is how long a database of n bytes may take: ten minutes, and
// more for a big one on a slow disk.
func limitFor(n int64) time.Duration {
	return min(10*time.Minute+time.Duration(n/(10<<20))*time.Second, 6*time.Hour)
}

// namer keeps names apart: two can become one when they are cleaned.
type namer struct {
	taken map[string]bool
	last  map[string]int // the last number given to a name
}

func newNamer() *namer { return &namer{taken: map[string]bool{}, last: map[string]int{}} }

// unique returns name, or name with a number when it is taken. It goes on
// from the last number, so that many equal names do not take forever.
func (n *namer) unique(name string) string {
	out := name
	for n.taken[out] {
		n.last[name]++
		out = fmt.Sprintf("%s (%d)", name, n.last[name]+1)
	}
	n.taken[out] = true
	return out
}

func base(p string) string { return path.Base(p) }

func sentence(err error) string {
	s := err.Error()
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

func mapKeys[V any](m map[string]V) func(func(string) bool) {
	return func(yield func(string) bool) {
		for k := range m {
			if !yield(k) {
				return
			}
		}
	}
}

// number is n with commas: 48,210.
func number(n int64) string {
	s := strconv.FormatInt(n, 10)
	for i := len(s) - 3; i > 0 && s[i-1] != '-'; i -= 3 {
		s = s[:i] + "," + s[i:]
	}
	return s
}

func plural(n int, one, many string) string { return plural64(int64(n), one, many) }

func plural64(n int64, one, many string) string {
	if n == 1 {
		return "1 " + one
	}
	return number(n) + " " + many
}

func size(n int64) string {
	units := []string{"bytes", "kB", "MB", "GB", "TB"}
	v, i := float64(n), 0
	for v >= 1000 && i < len(units)-1 {
		v, i = v/1000, i+1
	}
	if i == 0 || v >= 100 {
		return fmt.Sprintf("%.0f %s", v, units[i])
	}
	return fmt.Sprintf("%.1f %s", v, units[i])
}
