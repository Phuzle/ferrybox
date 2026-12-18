package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
	"github.com/Phuzle/ferrybox/internal/sync/restore"
	syncstore "github.com/Phuzle/ferrybox/internal/sync/store"
)

var snapshotsCommands = []struct {
	name    string
	summary string
	run     func(args []string, stdout, stderr io.Writer) int
}{
	{"ls", "list jobs, or the snapshots of one job", snapshotsList},
	{"show", "show a snapshot's receipt, sources and files", snapshotsShow},
	{"diff", "list what changed between two snapshots", snapshotsDiff},
	{"verify", "re-read and check every blob of a snapshot", snapshotsVerify},
	{"keep", "show or set how long a job keeps its snapshots", snapshotsKeep},
	{"scrub", "show what the weekly check of every stored blob found; -now runs it", snapshotsScrub},
}

// snapshotsWorkspace is the -workspace flag of `ferrybox snapshots`.
var snapshotsWorkspace string

func runSnapshots(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("snapshots", stderr)
	fs.StringVar(&snapshotsWorkspace, "workspace", "", "workspace `dir` (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	help := func(w io.Writer) {
		fmt.Fprintln(w, "Usage: ferrybox snapshots [-workspace dir] <command> [flags]")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "A snapshot is <tenant>/<job>@<tag>; <tenant>/<job> alone means its latest.")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Commands:")
		for _, c := range snapshotsCommands {
			fmt.Fprintf(w, "  %-6s  %s\n", c.name, c.summary)
		}
		fmt.Fprintln(w)
		fmt.Fprintln(w, "To restore one, see ferrybox restore -h.")
	}
	fs.Usage = func() { help(stderr) }
	snapshotsWorkspace = ""
	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return exitOK
		}
		return exitUsage
	}
	args = fs.Args()
	if len(args) == 0 {
		help(stderr)
		return exitUsage
	}
	if args[0] == "help" {
		help(stdout)
		return exitOK
	}
	for _, c := range snapshotsCommands {
		if c.name == args[0] {
			return c.run(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintf(stderr, "ferrybox snapshots: unknown command %q\n", args[0])
	return exitUsage
}

func encodeJSON(w io.Writer, v any) error {
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func snapshotsList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("snapshots ls", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: ferrybox snapshots ls [-json] [<tenant> | <tenant>/<job>]")
		fs.PrintDefaults()
	}
	pos, code, ok := parseMixed(fs, args)
	if !ok {
		return code
	}
	if len(pos) > 1 {
		fs.Usage()
		return exitUsage
	}
	var tenant, job string
	if len(pos) == 1 {
		var hasJob bool
		tenant, job, hasJob = strings.Cut(pos[0], "/")
		if !protocol.ValidName(tenant) || (hasJob && !protocol.ValidName(job)) {
			fmt.Fprintf(stderr, "ferrybox snapshots ls: %q is not <tenant> or <tenant>/<job>\n", pos[0])
			return exitUsage
		}
	}
	return withSync(stderr, "snapshots ls", snapshotsWorkspace, false, func(ctx context.Context, e *syncEnv) error {
		if job != "" {
			rows, err := e.st.JobSnapshots(ctx, tenant, job)
			if err != nil {
				return err
			}
			if *asJSON {
				if rows == nil {
					rows = []syncstore.SnapshotRow{}
				}
				return encodeJSON(stdout, rows)
			}
			if len(rows) == 0 {
				fmt.Fprintf(stdout, "%s/%s has no snapshots.\n", tenant, job)
				return nil
			}
			tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "TAG\tCOMMITTED\tFILES\tSIZE\tBLOBS")
			for _, r := range rows {
				fmt.Fprintf(tw, "%s\t%s\t%d\t%s\t%d\n", r.Tag, r.Committed, r.Files, sizeText(r.Bytes), r.Blobs)
			}
			return tw.Flush()
		}
		jobs, err := e.st.Jobs(ctx, tenant)
		if err != nil {
			return err
		}
		if *asJSON {
			if jobs == nil {
				jobs = []syncstore.JobInfo{}
			}
			return encodeJSON(stdout, jobs)
		}
		if len(jobs) == 0 {
			fmt.Fprintln(stdout, "No jobs yet: a job appears with its first snapshot.")
			return nil
		}
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "JOB\tSNAPSHOTS\tLATEST\tCOMMITTED\tKEEP")
		for _, j := range jobs {
			latest, at := j.Newest, j.NewestAt
			if latest == "" {
				latest, at = "-", "-"
			}
			fmt.Fprintf(tw, "%s/%s\t%d\t%s\t%s\t%s\n", j.Tenant, j.Name, j.Snapshots, latest, at, keepText(j.KeepDays, j.KeepLast))
		}
		return tw.Flush()
	})
}

func keepText(days, last int) string {
	return fmt.Sprintf("%d days, at least %d", days, last)
}

// openRef parses one snapshot argument and opens it, verified.
func openRef(ctx context.Context, e *syncEnv, s string, keys keyList) (*restore.Snapshot, error) {
	ref, err := restore.ParseRef(s)
	if err != nil {
		return nil, exitErr{exitUsage, err.Error()}
	}
	trusted, err := e.trusted(ctx, keys)
	if err != nil {
		return nil, err
	}
	return restore.Open(ctx, e.source(), ref, trusted)
}

func snapshotsShow(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("snapshots show", stderr)
	asJSON := fs.Bool("json", false, "print the receipt and manifest as JSON")
	files := fs.Bool("files", false, "list every entry")
	var keys keyList
	fs.Var(&keys, "key", "trust this receipt `key` (repeat; default the daemon's keys)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: ferrybox snapshots show [-files] [-json] <tenant>/<job>[@tag]")
		fs.PrintDefaults()
	}
	pos, code, ok := parseMixed(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fs.Usage()
		return exitUsage
	}
	return withSync(stderr, "snapshots show", snapshotsWorkspace, true, func(ctx context.Context, e *syncEnv) error {
		snap, err := openRef(ctx, e, pos[0], keys)
		if err != nil {
			return err
		}
		if *asJSON {
			return encodeJSON(stdout, struct {
				Receipt  any `json:"receipt"`
				Manifest any `json:"manifest"`
			}{snap.Receipt, snap.Manifest})
		}
		r, m := snap.Receipt, snap.Manifest
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintf(tw, "Snapshot:\t%s (receipt verified)\n", snap.Ref)
		fmt.Fprintf(tw, "Committed:\t%s\n", r.Committed)
		fmt.Fprintf(tw, "Created:\t%s by %s %s\n", m.Created, m.Client.Name, m.Client.Version)
		fmt.Fprintf(tw, "Files:\t%d (%s in %d blobs)\n", r.Files, sizeText(r.Bytes), r.Blobs)
		fmt.Fprintf(tw, "Manifest:\t%s\n", r.Manifest)
		for i, src := range m.Sources {
			label := "Sources:"
			if i > 0 {
				label = ""
			}
			fmt.Fprintf(tw, "%s\t%s (%s)\n", label, src.Name, src.Kind)
		}
		for i, k := range sortedKeys(m.Labels) {
			label := "Labels:"
			if i > 0 {
				label = ""
			}
			fmt.Fprintf(tw, "%s\t%s=%s\n", label, k, m.Labels[k])
		}
		if err := tw.Flush(); err != nil {
			return err
		}
		if *files {
			fmt.Fprintln(stdout)
			tw = tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "MODE\tSIZE\tMTIME\tPATH")
			for _, en := range m.Entries {
				mode, size, mt, p := "-", "-", "-", en.Path
				if en.Mode != nil {
					mode = fmt.Sprintf("%04o", *en.Mode)
				}
				if en.Mtime != nil {
					mt = *en.Mtime
				}
				switch en.Type {
				case "file":
					size = strconv.FormatInt(*en.Size, 10)
				case "dir":
					p += "/"
				case "symlink":
					p += " -> " + *en.Target
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", mode, size, mt, p)
			}
			return tw.Flush()
		}
		return nil
	})
}

func sortedKeys(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	for i := 1; i < len(out); i++ {
		for j := i; j > 0 && out[j] < out[j-1]; j-- {
			out[j], out[j-1] = out[j-1], out[j]
		}
	}
	return out
}

func snapshotsDiff(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("snapshots diff", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	var keys keyList
	fs.Var(&keys, "key", "trust this receipt `key` (repeat; default the daemon's keys)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: ferrybox snapshots diff [-json] <tenant>/<job>@<tag> <tenant>/<job>@<tag> | @<tag>")
		fmt.Fprintln(stderr, "  The second may be just @<tag>, for another snapshot of the same job.")
		fs.PrintDefaults()
	}
	pos, code, ok := parseMixed(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 2 {
		fs.Usage()
		return exitUsage
	}
	second := pos[1]
	if strings.HasPrefix(second, "@") {
		tj, _, _ := strings.Cut(pos[0], "@")
		second = tj + second
	}
	return withSync(stderr, "snapshots diff", snapshotsWorkspace, true, func(ctx context.Context, e *syncEnv) error {
		a, err := openRef(ctx, e, pos[0], keys)
		if err != nil {
			return err
		}
		b, err := openRef(ctx, e, second, keys)
		if err != nil {
			return err
		}
		changes := restore.Diff(a.Manifest, b.Manifest)
		if *asJSON {
			if changes == nil {
				changes = []restore.Change{}
			}
			return encodeJSON(stdout, changes)
		}
		if len(changes) == 0 {
			fmt.Fprintf(stdout, "No differences between %s and %s.\n", a.Ref, b.Ref)
			return nil
		}
		fmt.Fprintf(stdout, "From %s to %s:\n", a.Ref, b.Ref)
		var add, del, mod int
		for _, c := range changes {
			fmt.Fprintf(stdout, "  %s\n", c)
			switch c.Op {
			case "+":
				add++
			case "-":
				del++
			default:
				mod++
			}
		}
		fmt.Fprintf(stdout, "%d added, %d removed, %d changed.\n", add, del, mod)
		return nil
	})
}

func snapshotsVerify(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("snapshots verify", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	var keys keyList
	fs.Var(&keys, "key", "trust this receipt `key` (repeat; default the daemon's keys)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: ferrybox snapshots verify [-json] <tenant>/<job>[@tag]")
		fmt.Fprintln(stderr, "  Checks the receipt and the manifest, then reads every blob and checks its id.")
		fs.PrintDefaults()
	}
	pos, code, ok := parseMixed(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fs.Usage()
		return exitUsage
	}
	return withSync(stderr, "snapshots verify", snapshotsWorkspace, true, func(ctx context.Context, e *syncEnv) error {
		snap, err := openRef(ctx, e, pos[0], keys)
		if err != nil {
			return err
		}
		res, err := snap.Verify(ctx)
		if err != nil {
			return err
		}
		if *asJSON {
			encodeJSON(stdout, struct {
				Snapshot string `json:"snapshot"`
				OK       bool   `json:"ok"`
				*restore.Result
			}{snap.Ref.String(), len(res.Problems) == 0, res})
		} else if len(res.Problems) == 0 {
			fmt.Fprintf(stdout, "%s is intact: receipt, manifest and %d blobs verified (%d files, %s).\n",
				snap.Ref, res.Blobs, res.Files, sizeText(res.Bytes))
		} else {
			fmt.Fprintf(stdout, "%s is damaged: %d of %d blobs failed.\n", snap.Ref, len(res.Problems), res.Blobs)
			for _, p := range res.Problems {
				fmt.Fprintf(stdout, "  %s\n", p)
			}
		}
		if len(res.Problems) > 0 {
			return exitErr{exitError, ""}
		}
		return nil
	})
}

func snapshotsKeep(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("snapshots keep", stderr)
	days := fs.Int("days", -1, "keep every snapshot from the last `n` days")
	last := fs.Int("last", -1, "and at least the `n` newest (1 or more)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: ferrybox snapshots keep <tenant>/<job> [-days n] [-last n]")
		fmt.Fprintln(stderr, "  Without flags, shows the job's retention. The newest snapshot is always kept.")
		fs.PrintDefaults()
	}
	pos, code, ok := parseMixed(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fs.Usage()
		return exitUsage
	}
	tenant, job, ok := strings.Cut(pos[0], "/")
	if !ok || !protocol.ValidName(tenant) || !protocol.ValidName(job) {
		fmt.Fprintf(stderr, "ferrybox snapshots keep: %q is not <tenant>/<job>\n", pos[0])
		return exitUsage
	}
	return withSync(stderr, "snapshots keep", snapshotsWorkspace, false, func(ctx context.Context, e *syncEnv) error {
		jobs, err := e.st.Jobs(ctx, tenant)
		if err != nil {
			return err
		}
		var cur *syncstore.JobInfo
		for i := range jobs {
			if jobs[i].Name == job {
				cur = &jobs[i]
			}
		}
		if cur == nil {
			return fmt.Errorf("tenant %s has no job %s", tenant, job)
		}
		if *days < 0 && *last < 0 {
			fmt.Fprintf(stdout, "%s/%s keeps %s.\n", tenant, job, keepText(cur.KeepDays, cur.KeepLast))
			return nil
		}
		d, l := cur.KeepDays, cur.KeepLast
		if *days >= 0 {
			d = *days
		}
		if *last >= 0 {
			l = *last
		}
		if err := e.st.SetRetention(ctx, tenant, job, d, l); err != nil {
			return err
		}
		fmt.Fprintf(stdout, "%s/%s now keeps %s. Snapshots outside that go at the next daily prune.\n", tenant, job, keepText(d, l))
		return nil
	})
}

// scrubPoll is how often `scrub -now` checks on a scrub the daemon runs.
var scrubPoll = time.Second

func snapshotsScrub(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("snapshots scrub", stderr)
	now := fs.Bool("now", false, "scrub now and wait for it (\"Verify now\")")
	asJSON := fs.Bool("json", false, "print JSON")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: ferrybox snapshots scrub [-now] [-json]")
		fmt.Fprintln(stderr, "  Every week the daemon re-reads every stored blob and marks the damaged ones; the")
		fmt.Fprintln(stderr, "  next push that has them uploads them again. This shows what the last scrub found.")
		fs.PrintDefaults()
	}
	pos, code, ok := parseMixed(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 0 {
		fs.Usage()
		return exitUsage
	}
	return withSync(stderr, "snapshots scrub", snapshotsWorkspace, false, func(ctx context.Context, e *syncEnv) error {
		c := api.NewSocketClient(e.ws.SocketPath())
		var st *syncapi.ScrubStatus
		if *now {
			err := c.Post(ctx, "/v1/sync/scrub", &st)
			switch {
			case errors.Is(err, api.ErrNotRunning):
				fmt.Fprintln(stderr, "ferrybox is not running: scrubbing here.")
				if _, err := e.st.Scrub(ctx, syncstore.ScrubOptions{Rate: -1}); err != nil {
					return err
				}
			case err != nil:
				return err
			default:
				for st.Running != nil {
					time.Sleep(scrubPoll)
					st = nil // a fresh value: decoding leaves fields the answer omits
					if err := c.Get(ctx, "/v1/sync/scrub", &st); err != nil {
						return err
					}
				}
			}
			st = nil
		}
		if st == nil {
			var err error
			if st, err = syncapi.StatusOf(ctx, e.st); err != nil {
				return err
			}
			if !*now {
				// The daemon knows whether a scrub is running; the store
				// opened here does not.
				var live *syncapi.ScrubStatus
				if err := c.Get(ctx, "/v1/sync/scrub", &live); err == nil {
					st = live
				} else if !errors.Is(err, api.ErrNotRunning) {
					return err
				}
			}
		}
		if *asJSON {
			return encodeJSON(stdout, st)
		}
		if st.Running != nil {
			fmt.Fprintf(stdout, "A scrub is running since %s: %d blobs read so far, %d bad.\n", st.Running.Started, st.Running.Blobs, st.Running.Bad)
		}
		switch l := st.Last; {
		case l == nil:
			fmt.Fprintln(stdout, "No scrub has run yet. The daemon runs one each week; -now runs one now.")
		case l.Finished != "":
			fmt.Fprintf(stdout, "Last scrub: %s to %s, %d blobs (%s) read, %d bad.\n", l.Started, l.Finished, l.Blobs, sizeText(l.Bytes), l.Bad)
		case st.Running == nil:
			fmt.Fprintf(stdout, "Last scrub: started %s and did not finish (%s); %d blobs read.\n", l.Started, orText(l.Error, "stopped"), l.Blobs)
		}
		if len(st.Bad) == 0 {
			fmt.Fprintln(stdout, "No damaged blobs.")
			return nil
		}
		fmt.Fprintf(stdout, "\nDamaged blobs (%d), uploaded again by the next push that has them:\n", len(st.Bad))
		for _, b := range st.Bad {
			fmt.Fprintf(stdout, "  %s %s (since %s)\n", b.Tenant, b.Digest, b.Since)
		}
		if len(st.Damaged) > 0 {
			fmt.Fprintf(stdout, "\nSnapshots that cannot be fully restored (%d):\n", len(st.Damaged))
			for _, d := range st.Damaged {
				fmt.Fprintf(stdout, "  %s/%s@%s (%d bad blobs)\n", d.Tenant, d.Job, d.Tag, d.Bad)
			}
		}
		return exitErr{exitError, ""}
	})
}

func orText(s, def string) string {
	if s == "" {
		return def
	}
	return s
}
