package main

import (
	"context"
	"crypto/ed25519"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
	"github.com/Phuzle/ferrybox/internal/sync/restore"
	syncstore "github.com/Phuzle/ferrybox/internal/sync/store"
)

// syncEnv is an open sync store for the CLI: the workspace's database and,
// when asked for, its secret store (receipts are signed with keys kept
// there).
type syncEnv struct {
	ws daemon.Workspace
	st *syncstore.Store
}

// withSync opens the workspace's sync store and runs f with it. With
// secrets, the store can sign receipts (restore, verify, show, diff, keys).
func withSync(stderr io.Writer, cmd, workspace string, secrets bool, f func(context.Context, *syncEnv) error) int {
	ctx := context.Background()
	err := func() error {
		ws, err := daemon.ResolveWorkspace(workspace)
		if err != nil {
			return err
		}
		d, err := db.Open(ctx, ws.Dir)
		if err != nil {
			return err
		}
		defer d.Close()
		opts := syncstore.Options{Dir: filepath.Join(ws.Dir, "sync"), DB: d}
		if secrets {
			if opts.Secrets, err = openSecrets(ws.Dir); err != nil {
				return fmt.Errorf("secret store: %w", err)
			}
		}
		st, err := syncstore.Open(opts)
		if err != nil {
			return err
		}
		return f(ctx, &syncEnv{ws: ws, st: st})
	}()
	if err != nil {
		var ee exitErr
		if errors.As(err, &ee) {
			if ee.msg != "" {
				fmt.Fprintf(stderr, "ferrybox %s: %s\n", cmd, ee.msg)
			}
			return ee.code
		}
		fmt.Fprintf(stderr, "ferrybox %s: %v\n", cmd, err)
		return exitError
	}
	return exitOK
}

// exitErr ends a command with a code, after printing msg if it is set.
type exitErr struct {
	code int
	msg  string
}

func (e exitErr) Error() string { return e.msg }

// source reads snapshots and blobs from the store.
func (e *syncEnv) source() restore.Source { return storeSource{e.st} }

type storeSource struct{ st *syncstore.Store }

func (s storeSource) Snapshot(ctx context.Context, tenant, job, tag string) ([]byte, error) {
	return s.st.Snapshot(ctx, tenant, job, tag)
}

func (s storeSource) Blob(ctx context.Context, tenant, digest string) ([]byte, error) {
	return s.st.ReadBlob(ctx, tenant, digest)
}

// ReceiptKeysEnv lists receipt keys to trust instead of the daemon's own
// (comma-separated), as clients read it (protocol.md, section 8.3).
const ReceiptKeysEnv = "FERRYBOX_RECEIPT_KEYS"

// keyList is a repeatable -key flag.
type keyList []string

func (k *keyList) String() string     { return strings.Join(*k, ",") }
func (k *keyList) Set(v string) error { *k = append(*k, v); return nil }

// trusted returns the receipt keys to verify with: the -key flags, else
// $FERRYBOX_RECEIPT_KEYS, else every key the daemon holds.
func (e *syncEnv) trusted(ctx context.Context, flags keyList) ([]ed25519.PublicKey, error) {
	ids := []string(flags)
	if len(ids) == 0 {
		if v := os.Getenv(ReceiptKeysEnv); v != "" {
			for _, s := range strings.Split(v, ",") {
				if s = strings.TrimSpace(s); s != "" {
					ids = append(ids, s)
				}
			}
		}
	}
	if len(ids) == 0 {
		keys, err := e.st.ReceiptKeys(ctx)
		if err != nil {
			return nil, err
		}
		if len(keys) == 0 {
			return nil, errors.New("no receipt keys yet: nothing has been committed")
		}
		for _, k := range keys {
			ids = append(ids, k.Key)
		}
	}
	out := make([]ed25519.PublicKey, 0, len(ids))
	for _, id := range ids {
		p, err := protocol.ParseKeyID(id)
		if err != nil {
			return nil, fmt.Errorf("receipt key %q: %w", id, err)
		}
		out = append(out, p)
	}
	return out, nil
}

// parseMixed parses flags that may come before, between or after the
// positional arguments, and returns the positional ones.
func parseMixed(fs *flag.FlagSet, args []string) ([]string, int, bool) {
	var pos []string
	for {
		if code, ok := parse(fs, args); !ok {
			return nil, code, false
		}
		if fs.NArg() == 0 {
			return pos, exitOK, true
		}
		pos = append(pos, fs.Arg(0))
		args = fs.Args()[1:]
	}
}
