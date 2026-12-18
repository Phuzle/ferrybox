package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"

	"github.com/Phuzle/ferrybox/internal/keys"
)

// keysRemote is how install and uninstall reach servers; tests add ssh
// options to it.
var keysRemote keys.Remote

const hostHelp = "A host is what ssh takes: an alias from ~/.ssh/config, user@host, or ssh://user@host:port.\n" +
	"ssh logs in with your usual config and keys and asks for a password on the terminal if it must.\n" +
	"An unknown host key is asked about as ssh does; a changed one stops everything.\n" +
	"The file is always ~/.ssh/authorized_keys in your home on the server, even if its sshd\n" +
	"reads keys from somewhere else (AuthorizedKeysFile); ferrybox does not read sshd_config."

func keysInstall(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("keys install", stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: ferrybox keys install key host")
		fmt.Fprintln(stderr, "Adds the key's public key to ~/.ssh/authorized_keys on host (like ssh-copy-id); nothing changes if it is there.")
		fmt.Fprintln(stderr, hostHelp)
		fs.PrintDefaults()
	}
	return keysOnHost(fs, args, stdout, stderr, "install", func(ctx context.Context, m *keys.Manager, k keys.Key, host string) (keys.InstallResult, error) {
		return m.Install(ctx, k, host, remoteFor(stderr))
	})
}

func keysUninstall(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("keys uninstall", stderr)
	force := fs.Bool("force", false, "remove the key even when it is the last one in authorized_keys (you may lock yourself out)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: ferrybox keys uninstall [-force] key host")
		fmt.Fprintln(stderr, "Removes exactly the key's line from ~/.ssh/authorized_keys on host, and nothing else.")
		fmt.Fprintln(stderr, hostHelp)
		fs.PrintDefaults()
	}
	return keysOnHost(fs, args, stdout, stderr, "uninstall", func(ctx context.Context, m *keys.Manager, k keys.Key, host string) (keys.InstallResult, error) {
		return m.Uninstall(ctx, k, host, *force, remoteFor(stderr))
	})
}

func remoteFor(stderr io.Writer) keys.Remote {
	r := keysRemote
	r.Stderr = stderr
	return r
}

// keysOnHost parses "key host", resolves the key and runs f, with Ctrl-C
// cancelling ssh.
func keysOnHost(fs *flag.FlagSet, args []string, stdout, stderr io.Writer, name string,
	f func(context.Context, *keys.Manager, keys.Key, string) (keys.InstallResult, error)) int {
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() != 2 {
		fs.Usage()
		return exitUsage
	}
	ref, host := fs.Arg(0), fs.Arg(1)
	return withKeys(stderr, name, func(m *keys.Manager) int {
		k, err := m.Resolve(ref)
		if err != nil {
			return keysFail(stderr, name, err)
		}
		ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
		defer stop()
		res, err := f(ctx, m, k, host)
		var hk *keys.HostKeyChangedError
		switch {
		case errors.As(err, &hk):
			fmt.Fprintf(stderr, "ferrybox keys %s: %v\n", name, hk)
			return exitError
		case err != nil:
			return keysFail(stderr, name, err)
		}
		switch res {
		case keys.Added:
			fmt.Fprintf(stdout, "Installed %q on %s.\n", k.Name, host)
		case keys.Present:
			fmt.Fprintf(stdout, "%q was already installed on %s; nothing changed.\n", k.Name, host)
		case keys.Removed:
			fmt.Fprintf(stdout, "Removed %q from %s.\n", k.Name, host)
		case keys.Absent:
			fmt.Fprintf(stdout, "%q was not installed on %s; nothing changed.\n", k.Name, host)
		}
		return exitOK
	})
}
