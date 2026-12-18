package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/sync/restore"
)

// restoreStdout is where `-tar -` writes; tests replace it.
var restoreStdout = func(stdout io.Writer) io.Writer { return stdout }

func runRestore(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("restore", stderr)
	workspace := fs.String("workspace", "", "workspace `dir` (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	to := fs.String("to", "", "restore into `dir` (made if missing; nothing in it is overwritten)")
	tarOut := fs.String("tar", "", "write a tar stream to `file`, or - for standard output")
	keepSetID := fs.Bool("keep-setid", false, "keep setuid and setgid bits (dropped by default)")
	asJSON := fs.Bool("json", false, "print the result as JSON")
	var keys keyList
	fs.Var(&keys, "key", "trust this receipt `key` (ed25519:…; repeat; default $"+ReceiptKeysEnv+", else the daemon's keys)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: ferrybox restore <tenant>/<job>[@tag] -to <dir> | -tar <file|->")
		fmt.Fprintln(stderr)
		fmt.Fprintln(stderr, "Restores a snapshot (the latest when no tag is given). The receipt is verified first.")
		fmt.Fprintln(stderr, "Names a folder cannot hold (collisions by case or Unicode form) are reported and")
		fmt.Fprintln(stderr, "skipped; a tar keeps them all.")
		fmt.Fprintln(stderr)
		fs.PrintDefaults()
	}
	pos, code, ok := parseMixed(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 || (*to == "") == (*tarOut == "") {
		fs.Usage()
		return exitUsage
	}
	ref, err := restore.ParseRef(pos[0])
	if err != nil {
		fmt.Fprintf(stderr, "ferrybox restore: %v\n", err)
		return exitUsage
	}
	// With -tar -, standard output is the archive: messages go to stderr.
	msgs := stdout
	if *tarOut == "-" {
		msgs = stderr
	}
	return withSync(stderr, "restore", *workspace, true, func(ctx context.Context, e *syncEnv) error {
		trusted, err := e.trusted(ctx, keys)
		if err != nil {
			return err
		}
		snap, err := restore.Open(ctx, e.source(), ref, trusted)
		if err != nil {
			return err
		}
		opt := restore.Options{KeepSetID: *keepSetID}
		var res *restore.Result
		var where string
		switch {
		case *to != "":
			where = *to
			res, err = snap.ToDir(ctx, *to, opt)
		case *tarOut == "-":
			where = "standard output"
			out := restoreStdout(stdout)
			if stdoutIsTTY(out) {
				return exitErr{exitUsage, "will not write a tar stream to a terminal; redirect it or use -tar <file>"}
			}
			res, err = snap.ToTar(ctx, out, opt)
		default:
			where = *tarOut
			var f *os.File
			if f, err = os.OpenFile(*tarOut, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600); err != nil {
				return err
			}
			res, err = snap.ToTar(ctx, f, opt)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				// A cut-short tar reads as a whole one with files missing.
				os.Remove(*tarOut)
			}
		}
		if err != nil {
			return err
		}
		if *asJSON {
			enc := json.NewEncoder(msgs)
			enc.SetIndent("", "  ")
			enc.Encode(struct {
				Snapshot string `json:"snapshot"`
				*restore.Result
			}{snap.Ref.String(), res})
		} else {
			fmt.Fprintf(msgs, "Restored %s to %s: %d files (%s), %d folders, %d symlinks.\n",
				snap.Ref, where, res.Files, sizeText(res.Bytes), res.Dirs, res.Symlinks)
			if res.SetIDs > 0 {
				fmt.Fprintf(msgs, "Dropped setuid/setgid from %d entries (use -keep-setid to keep them).\n", res.SetIDs)
			}
			if len(res.Problems) > 0 {
				fmt.Fprintf(msgs, "\nNot restored (%d):\n", len(res.Problems))
				for _, p := range res.Problems {
					fmt.Fprintf(msgs, "  %s\n", p)
				}
			}
		}
		if len(res.Problems) > 0 {
			return exitErr{exitError, fmt.Sprintf("%d entries were not restored; -tar keeps every name", len(res.Problems))}
		}
		return nil
	})
}
