package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/ns"
)

// Seams for tests: how `aws credentials` opens the store, and which
// binary a credential_process line runs.
var (
	openCredentialStore = store.Open
	awsSelf             = aws.StableSelf
)

// awsCredentials is `ferrybox aws credentials <profile>`: the AWS CLI and
// SDKs run it as a profile's credential_process. It prints the profile's
// key pair from the secret store as the JSON they read, and nothing else;
// errors go to stderr. It needs no daemon, and never logs the keys.
func awsCredentials(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws credentials", stderr)
	nsFlag := fs.String("namespace", "", "read the secret store items of this ferrybox namespace (default: this one, "+ns.Name()+")")
	storeFlag := fs.String("store", "", "secret store backend: keychain or file (default $"+keys.SecretStoreEnv+", else the Keychain on macOS)")
	wsFlag := fs.String("workspace", "", "workspace folder of the file store (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" aws credentials [-namespace n] [-store keychain|file] [-workspace dir] <profile>")
		fmt.Fprintln(stderr, "\nPrints the profile's access keys from ferrybox's secret store as credential_process JSON.")
		fmt.Fprintln(stderr, prog+" aws keys move writes the line that runs it.")
		fs.PrintDefaults()
	}
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fs.Usage()
		return exitUsage
	}
	profile := pos[0]
	fail := func(err error) int {
		fmt.Fprintf(stderr, prog+" aws credentials %s: %v\n", profile, err)
		return exitError
	}
	opts := store.Options{Backend: *storeFlag}
	if opts.Backend == "" {
		opts.Backend = os.Getenv(keys.SecretStoreEnv)
	}
	if *nsFlag != "" {
		if err := ns.Valid(*nsFlag); err != nil {
			return fail(err)
		}
		opts.Service = ns.Label(*nsFlag)
	}
	ws, err := daemon.ResolveWorkspace(*wsFlag)
	if err != nil {
		return fail(err)
	}
	opts.Dir = filepath.Join(ws.Dir, "secrets")
	st, err := openCredentialStore(opts)
	if err != nil {
		return fail(err)
	}
	k, err := aws.ReadKeys(st, profile)
	if errors.Is(err, aws.ErrNoKeys) {
		return fail(fmt.Errorf("no keys in the secret store for this profile; %s aws keys restore puts moved keys back, or edit its credential_process", prog))
	}
	if err != nil {
		return fail(err)
	}
	out, err := aws.CredentialProcessOutput(k)
	if err != nil {
		return fail(err)
	}
	_, err = stdout.Write(append(out, '\n'))
	store.Wipe(out)
	if err != nil {
		return exitError
	}
	return exitOK
}

// awsKeys is `ferrybox aws keys move|restore|forget`.
func awsKeys(args []string, stdout, stderr io.Writer) int {
	help := func(w io.Writer) {
		fmt.Fprintln(w, "Usage: "+prog+" aws keys <command> [-y] <profile>")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Commands:")
		fmt.Fprintln(w, "  move     move a profile's access keys from ~/.aws/credentials into the Keychain")
		fmt.Fprintln(w, "           (its section then runs "+prog+" aws credentials as its credential_process)")
		fmt.Fprintln(w, "  restore  put them back into the file, and delete them from the Keychain")
		fmt.Fprintln(w, "  forget   delete a profile's keys from the Keychain (one that no longer reads them)")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Each change to the file is backed up in ~/.aws/"+ns.Name()+"/backups and can be undone with "+prog+" aws revert.")
	}
	if len(args) == 0 {
		help(stderr)
		return exitUsage
	}
	switch args[0] {
	case "move":
		return awsKeysChange("move", args[1:], stdout, stderr)
	case "restore":
		return awsKeysChange("restore", args[1:], stdout, stderr)
	case "forget":
		return awsKeysForget(args[1:], stdout, stderr)
	case "help", "-h", "-help", "--help":
		help(stdout)
		return exitOK
	}
	fmt.Fprintf(stderr, prog+" aws keys: unknown command %q\n", args[0])
	return exitUsage
}

// awsKeyMover is a KeyMover on this user's files, the secret store and
// this binary.
func awsKeyMover(wsFlag string) (*aws.KeyMover, error) {
	p, err := aws.DefaultPaths()
	if err != nil {
		return nil, err
	}
	ws, err := daemon.ResolveWorkspace(wsFlag)
	if err != nil {
		return nil, err
	}
	st, err := openSecrets(ws.Dir)
	if err != nil {
		return nil, err
	}
	m := &aws.KeyMover{Paths: p, Store: st, Now: awsNow}
	if bin, err := awsSelf(); err != nil {
		m.CommandErr = err
	} else {
		m.Command = aws.NewCredentialCommand(bin, st, ws.Dir)
	}
	return m, nil
}

// awsKeysChange is `ferrybox aws keys move|restore [-y] <profile>`: it
// shows the preview, asks (unless -y) and does it, without the daemon.
func awsKeysChange(action string, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws keys "+action, stderr)
	yes := fs.Bool("y", false, "do not ask")
	wsFlag := fs.String("workspace", "", "workspace `dir` (for the file secret store)")
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "Usage: "+prog+" aws keys "+action+" [-y] <profile>")
		return exitUsage
	}
	profile := pos[0]
	fail := func(err error) int {
		fmt.Fprintf(stderr, prog+" aws keys %s: %v\n", action, err)
		return exitError
	}
	m, err := awsKeyMover(*wsFlag)
	if err != nil {
		return fail(err)
	}
	preview := m.PreviewMove
	do := m.Move
	if action == "restore" {
		preview, do = m.PreviewRestore, m.Restore
	}
	p, err := preview(profile)
	if err != nil {
		return fail(err)
	}
	if p.Blocked != "" {
		return fail(errors.New(p.Blocked))
	}
	where := "the Keychain"
	if p.Store != "keychain" {
		where = "ferrybox's secret store (" + p.Store + ")"
	}
	if action == "move" {
		fmt.Fprintf(stderr, "Move the keys of profile %s (%s) from %s into %s.\n", profile, p.AccessKeyID, p.File, where)
		fmt.Fprintf(stderr, "In their place [%s] gets:\n  credential_process = %s\n", profile, p.CredentialProcess)
	} else {
		fmt.Fprintf(stderr, "Put the keys of profile %s (%s) from %s back into %s, in place of its credential_process.\n", profile, p.AccessKeyID, where, p.File)
	}
	fmt.Fprintf(stderr, "\n%s:\n%s\n", p.File, p.Diff)
	for _, w := range p.Warnings {
		fmt.Fprintln(stderr, "  - "+w)
	}
	fmt.Fprintf(stderr, "A backup of %s goes in %s.\n", p.File, p.BackupDir)
	q := "Move the keys of " + profile + "?"
	if action == "restore" {
		q = "Put the keys of " + profile + " back?"
	}
	if !*yes && !confirm(stderr, q) {
		fmt.Fprintln(stderr, "Nothing changed.")
		return exitOK
	}
	res, _, err := do(profile, p.Confirm)
	if err != nil {
		return fail(err)
	}
	fmt.Fprintln(stdout, res.Summary+".")
	if res.Backup != "" {
		fmt.Fprintf(stdout, "The old %s is in %s.\n", filepath.Base(res.File), res.Backup)
	}
	if res.History != "" {
		fmt.Fprintf(stdout, "Undo it with: %s aws revert %s\n", prog, res.History)
	}
	if action == "move" {
		fmt.Fprintf(stdout, "Check it with: aws sts get-caller-identity --profile %s\n", profile)
	}
	for _, w := range res.Warnings {
		fmt.Fprintln(stderr, "note: "+w)
	}
	return exitOK
}

// awsKeysForget is `ferrybox aws keys forget [-y] <profile>`.
func awsKeysForget(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws keys forget", stderr)
	yes := fs.Bool("y", false, "do not ask")
	wsFlag := fs.String("workspace", "", "workspace `dir` (for the file secret store)")
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) != 1 {
		fmt.Fprintln(stderr, "Usage: "+prog+" aws keys forget [-y] <profile>")
		return exitUsage
	}
	profile := pos[0]
	m, err := awsKeyMover(*wsFlag)
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws keys forget: %v\n", err)
		return exitError
	}
	if has, err := aws.HasKeys(m.Store, profile); err != nil || !has {
		if err == nil {
			err = fmt.Errorf("the secret store has no keys for %s", profile)
		}
		fmt.Fprintf(stderr, prog+" aws keys forget: %v\n", err)
		return exitError
	}
	if !*yes && !confirm(stderr, "Delete the keys of "+profile+" from the secret store? This cannot be undone.") {
		fmt.Fprintln(stderr, "Nothing deleted.")
		return exitOK
	}
	masked, err := m.Forget(profile)
	if err != nil {
		fmt.Fprintf(stderr, prog+" aws keys forget: %v\n", err)
		return exitError
	}
	fmt.Fprintf(stdout, "Deleted the keys of %s (%s) from the secret store.\n", profile, masked)
	return exitOK
}

// awsDoctorCmd is `ferrybox aws doctor`: doctor's AWS lines alone.
func awsDoctorCmd(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("aws doctor", stderr)
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, prog+" aws doctor: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	failed := false
	awsDoctor(ctx, func(level, what, fix string) {
		fmt.Fprintf(stdout, "%-4s  %s\n", level, what)
		if fix != "" {
			fmt.Fprintf(stdout, "      → %s\n", fix)
		}
		failed = failed || level == "fail"
	})
	if failed {
		return exitError
	}
	return exitOK
}
