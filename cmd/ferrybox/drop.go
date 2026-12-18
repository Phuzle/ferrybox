package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/notify"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// Seams for tests: nothing runs and nothing pops up in tests.
var (
	// dropRun runs ssh or scp with the terminal attached, so scp shows its
	// progress meter and ssh can ask for a password.
	dropRun = func(name string, args []string, stdout, stderr io.Writer) error {
		cmd := exec.Command(name, args...)
		cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, stdout, stderr
		return cmd.Run()
	}
	dropNotifier notify.Alerter = notify.Desktop()
)

func runDrop(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("drop", stderr)
	workspace := fs.String("workspace", "", "workspace `dir` (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	to := fs.String("to", "", "the `folder` on the host (default: the host's drop folder, else "+sshm.DefaultDropFolder+")")
	save := fs.Bool("save", false, "make -to the host's drop folder from now on")
	notify := fs.Bool("notify", true, "show a notification when done")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" drop [-to folder [-save]] [-notify=false] host file...")
		fmt.Fprintln(stderr, "Copies files (folders too) to the host's drop folder with the system scp, making the")
		fmt.Fprintln(stderr, "folder if needed. scp shows its progress; a notification says when it is done.")
		fs.PrintDefaults()
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() < 2 {
		fs.Usage()
		return exitUsage
	}
	fail := func(err error) int {
		fmt.Fprintf(stderr, prog+" drop: %v\n", err)
		return exitError
	}
	if *save && *to == "" {
		return fail(errors.New("-save needs -to"))
	}
	d := sshm.Drop{Host: fs.Arg(0), Folder: *to, Files: fs.Args()[1:]}
	if _, _, err := d.Check(); err != nil {
		return fail(err)
	}
	ctx := context.Background()
	ws, err := daemon.ResolveWorkspace(*workspace)
	if err != nil {
		return fail(err)
	}
	if *to == "" || *save {
		if err := dropFolderSetting(ctx, ws, &d, *save); err != nil {
			return fail(err)
		}
	}
	mkdir, err := d.MkdirArgs()
	if err != nil {
		return fail(err)
	}
	scpArgs, err := d.SCPArgs()
	if err != nil {
		return fail(err)
	}
	if err := dropRun("ssh", mkdir, stdout, stderr); err != nil {
		return fail(fmt.Errorf("making %s: %w", d.Where(), err))
	}
	if err := dropRun("scp", scpArgs, stdout, stderr); err != nil {
		if *notify {
			dropNotifier.Alert(ctx, "ferrybox: drop failed", fmt.Sprintf("Copying to %s failed: %v", d.Where(), err))
		}
		return fail(fmt.Errorf("copying to %s: %w", d.Where(), err))
	}
	what := fmt.Sprintf("%d files", len(d.Files))
	if len(d.Files) == 1 {
		what = "1 file"
	}
	fmt.Fprintf(stdout, "Dropped %s on %s\n", what, d.Where())
	if *notify {
		if err := dropNotifier.Alert(ctx, "ferrybox: dropped on "+d.Host, fmt.Sprintf("%s copied to %s", what, d.Where())); err != nil {
			fmt.Fprintf(stderr, prog+" drop: %v\n", err)
		}
	}
	return exitOK
}

// dropFolderSetting reads the host's saved drop folder into d (when d has
// none), or saves d's (save).
func dropFolderSetting(ctx context.Context, ws daemon.Workspace, d *sshm.Drop, save bool) error {
	if save {
		if err := sshm.ValidDropFolder(d.Folder); err != nil {
			return err
		}
		mdb, err := openMetaDB(ctx, ws, true)
		if err != nil {
			return err
		}
		defer mdb.Close()
		return sshm.SetDropFolder(ctx, mdb.DB, d.Host, d.Folder)
	}
	mdb, err := openMetaDB(ctx, ws, false)
	if err != nil || mdb == nil {
		return err
	}
	defer mdb.Close()
	d.Folder, err = sshm.DropFolder(ctx, mdb.DB, d.Host)
	return err
}

// openMetaDB opens the workspace's database; without create, nil (and no
// error) if there is none yet.
func openMetaDB(ctx context.Context, ws daemon.Workspace, create bool) (*db.DB, error) {
	if create {
		return db.Open(ctx, ws.Dir)
	}
	return openWorkspaceDB(ctx, ws)
}
