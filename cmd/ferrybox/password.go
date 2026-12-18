package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/web"
)

// runPassword sets the dashboard password. The CLI writes it to the
// workspace database directly, so it works whether or not the daemon runs,
// and a running daemon uses it at the next sign-in.
func runPassword(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("password", stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: ferrybox password [-workspace dir]")
		fmt.Fprintln(stderr, "\nSets or changes the dashboard password and signs every browser out.")
		fmt.Fprintf(stderr, "It needs at least %d characters. The dashboard is at the daemon's http_addr.\n\n", web.MinPasswordLength)
		fs.PrintDefaults()
	}
	wsFlag := fs.String("workspace", "", "workspace folder (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, "ferrybox password: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	if err := setPassword(*wsFlag, stdout, stderr); err != nil {
		fmt.Fprintf(stderr, "ferrybox password: %v\n", err)
		return exitError
	}
	return exitOK
}

func setPassword(wsDir string, stdout, stderr io.Writer) error {
	ws, err := daemon.ResolveWorkspace(wsDir)
	if err != nil {
		return err
	}
	if !stdinIsTTY() {
		return errors.New("no terminal to ask for the password")
	}
	fmt.Fprint(stderr, "New dashboard password: ")
	pass, err := readPassword()
	fmt.Fprintln(stderr)
	defer store.Wipe(pass)
	if err != nil {
		return err
	}
	if err := web.CheckPassword(string(pass)); err != nil {
		return err
	}
	fmt.Fprint(stderr, "Same password again: ")
	again, err := readPassword()
	fmt.Fprintln(stderr)
	defer store.Wipe(again)
	if err != nil {
		return err
	}
	if string(again) != string(pass) {
		return errors.New("the passwords do not match")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	d, err := db.Open(ctx, ws.Dir)
	if err != nil {
		return err
	}
	defer d.Close()
	if err := web.NewAuth(d.DB).SetPassword(ctx, string(pass)); err != nil {
		return err
	}
	fmt.Fprintln(stdout, "Dashboard password set. Browsers that were signed in have to sign in again.")
	return nil
}
