package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/user"
	"path/filepath"
	"strings"
	"text/tabwriter"
	"time"

	"golang.org/x/crypto/ssh/terminal"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/ns"
)

// keysCommands are the subcommands of `ferrybox keys`, in help order.
var keysCommands = []command{
	{"new", "generate a key (Ed25519 by default)", keysNew},
	{"import", "import a private key or .pub file; the file stays where it is", keysImport},
	{"ls", "list ferrybox's keys and the keys found in ~/.ssh", keysList},
	{"show", "show one key's details", keysShow},
	{"pub", "print a key's public key (an authorized_keys line)", keysPub},
	{"export", "write a key's private key out (asks first)", keysExport},
	{"rm", "remove keys from ferrybox (asks first)", keysRemove},
	{"install", "add a key to a server's authorized_keys over ssh", keysInstall},
	{"uninstall", "remove a key from a server's authorized_keys over ssh", keysUninstall},
	{"rotate", "replace a key by a new one on every server that uses it", keysRotate},
	{"hide", "hide keys from lists (they still work)", keysHide},
	{"unhide", "show hidden keys in lists again", keysUnhide},
}

// Seams for tests: where prompts are read from, how passphrases are read
// without echo, and how the secret store is opened.
var (
	keysStdin    io.Reader = os.Stdin
	stdinIsTTY             = func() bool { return terminal.IsTerminal(int(os.Stdin.Fd())) }
	readPassword           = func() ([]byte, error) { return terminal.ReadPassword(int(os.Stdin.Fd())) }
	stdoutIsTTY            = func(w io.Writer) bool {
		f, ok := w.(*os.File)
		return ok && terminal.IsTerminal(int(f.Fd()))
	}
	openSecrets = keys.OpenStore
)

// keysWorkspace is the -workspace flag of `ferrybox keys`.
var keysWorkspace string

// openKeys opens the metadata database and the secret store and returns a
// Manager on them, with a func to close them.
func openKeys(ctx context.Context) (*keys.Manager, func(), error) {
	ws, err := daemon.ResolveWorkspace(keysWorkspace)
	if err != nil {
		return nil, nil, err
	}
	d, err := db.Open(ctx, ws.Dir)
	if err != nil {
		return nil, nil, err
	}
	st, err := openSecrets(ws.Dir)
	if err != nil {
		d.Close()
		return nil, nil, err
	}
	m, err := keys.OpenManager(st, d.DB)
	if err != nil {
		d.Close()
		return nil, nil, err
	}
	return m, func() { d.Close() }, nil
}

func runKeys(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("keys", stderr)
	fs.StringVar(&keysWorkspace, "workspace", "", "workspace `dir` (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	help := func(w io.Writer) {
		fmt.Fprintln(w, "Usage: "+prog+" keys [-workspace dir] <command> [flags]")
		fmt.Fprintln(w)
		fmt.Fprintln(w, "Commands:")
		writeCommands(w, keysCommands)
		fmt.Fprintln(w)
		fmt.Fprintln(w, "  -workspace dir  the workspace (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
		fmt.Fprintln(w)
		fmt.Fprintln(w, `Run "`+prog+` keys <command> -h" for a command's flags.`)
	}
	fs.Usage = func() { help(stderr) }
	keysWorkspace = ""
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
	for _, c := range keysCommands {
		if c.name == args[0] {
			return c.run(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintf(stderr, prog+" keys: unknown command %q\n", args[0])
	return exitUsage
}

// keysFail prints err for subcommand name and returns the exit code.
func keysFail(stderr io.Writer, name string, err error) int {
	fmt.Fprintf(stderr, prog+" keys %s: %v\n", name, err)
	return exitError
}

// withKeys opens the Manager, runs f and closes it.
func withKeys(stderr io.Writer, name string, f func(*keys.Manager) int) int {
	m, closeFn, err := openKeys(context.Background())
	if err != nil {
		return keysFail(stderr, name, err)
	}
	defer closeFn()
	return f(m)
}

// passphraseFlags are -p and -passphrase-file.
type passphraseFlags struct {
	prompt bool
	file   string
}

func (p *passphraseFlags) add(fs *flag.FlagSet, promptHelp string) {
	fs.BoolVar(&p.prompt, "p", false, promptHelp)
	fs.StringVar(&p.file, "passphrase-file", "", "read the passphrase from the first line of `file` (- for stdin)")
}

// get returns the passphrase asked for, or nil. confirm asks twice on a
// terminal (for new keys).
func (p *passphraseFlags) get(stderr io.Writer, confirm bool) ([]byte, error) {
	switch {
	case p.file != "":
		return readPassphraseFile(p.file)
	case p.prompt:
		return promptPassphrase(stderr, "Passphrase: ", confirm)
	}
	return nil, nil
}

// maxPassphrase bounds a passphrase read from a file or stdin.
const maxPassphrase = 1024

// readPassphraseFile returns the first line of path ("-" for stdin). It reads
// byte by byte, so no buffer keeps a copy, and wipes what it read.
func readPassphraseFile(path string) ([]byte, error) {
	var r io.Reader
	if path == "-" {
		r = keysStdin
	} else {
		f, err := os.Open(path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		r = f
	}
	buf := make([]byte, 0, maxPassphrase)
	one := make([]byte, 1)
	for {
		n, err := r.Read(one)
		if n == 1 {
			if one[0] == '\n' {
				break
			}
			if len(buf) == maxPassphrase {
				store.Wipe(buf[:cap(buf)])
				return nil, fmt.Errorf("the passphrase is longer than %d bytes", maxPassphrase)
			}
			buf = append(buf, one[0])
		}
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			store.Wipe(buf[:cap(buf)])
			return nil, err
		}
	}
	one[0] = 0
	buf = bytes.TrimSuffix(buf, []byte("\r"))
	if len(buf) == 0 {
		return nil, errors.New("the passphrase file is empty")
	}
	return buf, nil
}

func promptPassphrase(stderr io.Writer, prompt string, confirm bool) ([]byte, error) {
	if !stdinIsTTY() {
		return nil, errors.New("no terminal to ask for a passphrase: use -passphrase-file")
	}
	fmt.Fprint(stderr, prompt)
	pass, err := readPassword()
	fmt.Fprintln(stderr)
	if err != nil {
		store.Wipe(pass)
		return nil, err
	}
	if len(pass) == 0 {
		return nil, errors.New("empty passphrase (leave out -p for none)")
	}
	if confirm {
		fmt.Fprint(stderr, "Same passphrase again: ")
		again, err := readPassword()
		fmt.Fprintln(stderr)
		same := err == nil && bytes.Equal(again, pass)
		store.Wipe(again)
		if !same {
			store.Wipe(pass)
			if err != nil {
				return nil, err
			}
			return nil, errors.New("the passphrases do not match")
		}
	}
	return pass, nil
}

// confirm asks a yes/no question on stderr and reads the answer from stdin.
func confirm(stderr io.Writer, question string) bool {
	fmt.Fprintf(stderr, "%s [y/N] ", question)
	line, _ := bufio.NewReader(keysStdin).ReadString('\n')
	switch strings.ToLower(strings.TrimSpace(line)) {
	case "y", "yes":
		return true
	}
	return false
}

func defaultComment() string {
	name := "ferrybox"
	if u, err := user.Current(); err == nil && u.Username != "" {
		name = u.Username
	}
	if h, err := os.Hostname(); err == nil && h != "" {
		return name + "@" + h
	}
	return name
}

func keysNew(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("keys new", stderr)
	typ := fs.String("t", "ed25519", "key `type`: ed25519, rsa, ecdsa, ed25519-sk or ecdsa-sk (on a security key)")
	bits := fs.Int("b", 0, "key size: rsa 3072 (default) or 4096; ecdsa 256 (default), 384 or 521")
	comment := fs.String("C", "", "comment (default user@host)")
	file := fs.Bool("file", false, "keep the private key as a 0600 file in ~/.ssh/"+ns.Name()+"/keys (for other tools) instead of the store")
	resident := fs.Bool("resident", false, "security keys: keep the key on the device (ssh-keygen -O resident)")
	var pf passphraseFlags
	pf.add(fs, "ask for a passphrase to encrypt the private key (kept in the store)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" keys new [flags] [name]")
		fs.PrintDefaults()
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 1 {
		fmt.Fprintf(stderr, prog+" keys new: one name at most, got %q\n", fs.Args())
		return exitUsage
	}
	t := keys.Type(strings.ToLower(*typ))
	if _, err := keys.CheckBits(t, *bits); err != nil {
		fmt.Fprintf(stderr, prog+" keys new: %v\n", err)
		return exitUsage
	}
	pass, err := pf.get(stderr, true)
	if err != nil {
		return keysFail(stderr, "new", err)
	}
	defer store.Wipe(pass)
	c := *comment
	if c == "" {
		c = defaultComment()
	}
	return withKeys(stderr, "new", func(m *keys.Manager) int {
		if t.SecurityKey() {
			fmt.Fprintln(stderr, "Touch your security key when it blinks.")
		}
		k, err := m.New(context.Background(), keys.NewRequest{
			Name: fs.Arg(0), Type: t, Bits: *bits, Comment: c, Passphrase: pass, File: *file,
			Resident: *resident, Stdin: keysStdin, Stdout: stderr, Stderr: stderr,
		})
		if err != nil {
			return keysFail(stderr, "new", err)
		}
		fmt.Fprintf(stderr, "Created %s key %q, %s.\n", describeType(k), k.Name, where(m, k))
		warnKey(stderr, m, k)
		fmt.Fprintln(stdout, k.Fingerprint)
		fmt.Fprintln(stdout, k.PublicKey)
		return exitOK
	})
}

func keysImport(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("keys import", stderr)
	name := fs.String("name", "", "name for the key (default: the file's name); only with one file")
	comment := fs.String("C", "", "comment (default: the key's, or the .pub file's next to it)")
	var pf passphraseFlags
	pf.add(fs, "ask for the passphrase of an encrypted private key (asked anyway on a terminal)")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" keys import [flags] file...")
		fmt.Fprintln(stderr, "Imports private keys (OpenSSH or PEM) and .pub files. The files are read and left where they are.")
		fs.PrintDefaults()
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return exitUsage
	}
	if *name != "" && fs.NArg() > 1 {
		fmt.Fprintln(stderr, prog+" keys import: -name needs exactly one file")
		return exitUsage
	}
	pass, err := pf.get(stderr, false)
	if err != nil {
		return keysFail(stderr, "import", err)
	}
	defer store.Wipe(pass)
	return withKeys(stderr, "import", func(m *keys.Manager) int {
		code := exitOK
		for _, path := range fs.Args() {
			req := keys.ImportRequest{Path: path, Name: *name, Comment: *comment, Passphrase: pass}
			k, err := m.Import(context.Background(), req)
			if errors.Is(err, keys.ErrPassphraseNeeded) && len(pass) == 0 && stdinIsTTY() {
				var p []byte
				if p, err = promptPassphrase(stderr, "Passphrase for "+path+": ", false); err == nil {
					req.Passphrase = p
					k, err = m.Import(context.Background(), req)
					store.Wipe(p)
				}
			}
			if err != nil {
				if errors.Is(err, keys.ErrPassphraseNeeded) {
					err = fmt.Errorf("%s: %w (give it with -p or -passphrase-file)", path, err)
				} else if !strings.Contains(err.Error(), path) {
					err = fmt.Errorf("%s: %w", path, err)
				}
				keysFail(stderr, "import", err)
				code = exitError
				continue
			}
			fmt.Fprintf(stderr, "Imported %s as %q, %s. %s is unchanged.\n", describeType(k), k.Name, where(m, k), path)
			warnKey(stderr, m, k)
			fmt.Fprintln(stdout, k.Fingerprint, k.Name)
		}
		return code
	})
}

// warnKey prints what the user should know about a key just added: a weak
// RSA size, and a secret store that is not encrypted at rest.
func warnKey(stderr io.Writer, m *keys.Manager, k keys.Key) {
	if k.Type == keys.RSA && k.Bits < keys.RSAWarnBits {
		fmt.Fprintf(stderr, "warning: %q is RSA %d; use %d bits or more, or Ed25519, for new keys.\n", k.Name, k.Bits, keys.RSAWarnBits)
	}
	if k.Location == keys.PublicOnly {
		return
	}
	if w := store.Warning(m.Store); w != "" {
		fmt.Fprintln(stderr, "warning: "+w)
	}
}

func describeType(k keys.Key) string {
	if k.Type == keys.RSA || k.Type == keys.ECDSA {
		return fmt.Sprintf("%s %d", k.Type, k.Bits)
	}
	return string(k.Type)
}

// where says where a key's private half is, for people.
func where(m *keys.Manager, k keys.Key) string {
	switch k.Location {
	case keys.InFile:
		return "private key in " + tildePath(k.Path)
	case keys.OnSecurityKey:
		return "on a security key (handle in the " + m.Store.Backend() + " store)"
	case keys.PublicOnly:
		return "public key only (" + tildePath(k.Path) + ")"
	}
	s := "private key in the " + m.Store.Backend()
	if m.Store.Backend() != "keychain" {
		s += " store"
	}
	return s
}

func tildePath(p string) string {
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		if rel, err := filepath.Rel(home, p); err == nil && !strings.HasPrefix(rel, "..") {
			return filepath.Join("~", rel)
		}
	}
	return p
}

func locationLabel(m *keys.Manager, k keys.Key) string {
	switch k.Location {
	case keys.InStore:
		if b := m.Store.Backend(); b != "keychain" {
			return b + " store"
		}
		return "keychain"
	case keys.InFile:
		return "key file"
	case keys.OnSecurityKey:
		return "security key"
	case keys.PublicOnly:
		return "public only"
	}
	return string(k.Location)
}

func keysList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("keys ls", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	sshDir := fs.Bool("ssh", true, "also list keys found in ~/.ssh that are not imported")
	all := fs.Bool("all", false, "also list hidden keys ("+prog+" keys hide)")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(stderr, prog+" keys ls: unexpected argument %q\n", fs.Arg(0))
		return exitUsage
	}
	return withKeys(stderr, "ls", func(m *keys.Manager) int {
		list, err := m.List()
		if err != nil {
			return keysFail(stderr, "ls", err)
		}
		var found []keys.FoundKey
		if *sshDir {
			if found, err = m.Found(); err != nil {
				return keysFail(stderr, "ls", err)
			}
		}
		var outside []keys.FoundKey
		for _, f := range found {
			if f.Imported == "" {
				outside = append(outside, f)
			}
		}
		hiddenCount := 0
		if !*all {
			list, outside, hiddenCount = withoutHidden(list, outside)
		}
		if *asJSON {
			if outside == nil {
				outside = []keys.FoundKey{}
			}
			if list == nil {
				list = []keys.Key{}
			}
			out := map[string]any{"keys": list, "ssh_dir": outside}
			if *all {
				hidden, err := m.HiddenKeys()
				if err != nil {
					return keysFail(stderr, "ls", err)
				}
				out["hidden"] = hidden
			}
			return writeJSON(stdout, stderr, out)
		}
		if len(list) == 0 && hiddenCount > 0 {
			fmt.Fprintln(stdout, "No keys to show.")
		} else if len(list) == 0 {
			fmt.Fprintln(stdout, `No keys in ferrybox yet. Make one with "`+prog+` keys new" or import one with "`+prog+` keys import".`)
		} else {
			tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "NAME\tTYPE\tFINGERPRINT\tWHERE\tCREATED\tHOSTS")
			for _, k := range list {
				name := k.Name
				if k.Hidden {
					name += " (hidden)"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\n", name, describeType(k), k.Fingerprint,
					locationLabel(m, k), k.Created.Local().Format("2006-01-02"), len(k.Hosts))
			}
			tw.Flush()
		}
		if len(outside) > 0 {
			fmt.Fprintf(stdout, "\nIn %s, not imported (left where they are):\n", tildePath(m.SSHDir))
			tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "FILE\tTYPE\tFINGERPRINT\tCOMMENT")
			for _, f := range outside {
				typ := string(f.Type)
				if f.Type == keys.RSA || f.Type == keys.ECDSA {
					typ = fmt.Sprintf("%s %d", f.Type, f.Bits)
				}
				file := tildePath(f.Path)
				switch {
				case !f.HasPrivate:
					file += " (public only)"
				case f.Encrypted:
					file += " (passphrase)"
				}
				if f.Hidden {
					file += " (hidden)"
				}
				fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", file, typ, f.Fingerprint, f.Comment)
			}
			tw.Flush()
		}
		if *all {
			return listHiddenElsewhere(m, list, found, stdout, stderr)
		}
		if hiddenCount > 0 {
			fmt.Fprintf(stdout, "\n%s hidden: %s keys ls -all shows them.\n", countKeys(hiddenCount), prog)
		}
		return exitOK
	})
}

func writeJSON(stdout, stderr io.Writer, v any) int {
	enc := json.NewEncoder(stdout)
	enc.SetIndent("", "  ")
	if err := enc.Encode(v); err != nil {
		fmt.Fprintf(stderr, prog+" keys: %v\n", err)
		return exitError
	}
	return exitOK
}

// oneKeyArg parses flags and a single key reference.
func oneKeyArg(fs *flag.FlagSet, args []string, stderr io.Writer) (string, int, bool) {
	if code, ok := parse(fs, args); !ok {
		return "", code, false
	}
	if fs.NArg() != 1 {
		fs.Usage()
		return "", exitUsage, false
	}
	return fs.Arg(0), exitOK, true
}

func usageFor(fs *flag.FlagSet, stderr io.Writer, line string) {
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" keys "+line)
		fmt.Fprintln(stderr, "A key is named by its name, ID (or a prefix of 4+ characters) or SHA256 fingerprint.")
		fs.PrintDefaults()
	}
}

func keysShow(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("keys show", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	usageFor(fs, stderr, "show [-json] key")
	ref, code, ok := oneKeyArg(fs, args, stderr)
	if !ok {
		return code
	}
	return withKeys(stderr, "show", func(m *keys.Manager) int {
		k, err := m.Resolve(ref)
		if err != nil {
			return keysFail(stderr, "show", err)
		}
		if *asJSON {
			return writeJSON(stdout, stderr, k)
		}
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		row := func(label, value string) { fmt.Fprintf(tw, "%s\t%s\n", label, value) }
		row("Name:", k.Name)
		row("ID:", k.ID)
		row("Type:", describeType(k))
		row("Fingerprint:", k.Fingerprint)
		row("Comment:", k.Comment)
		row("Created:", k.Created.Local().Format(time.RFC1123))
		row("Where:", where(m, k))
		if k.Path != "" && k.Location != keys.InFile && k.Location != keys.PublicOnly {
			row("Imported from:", tildePath(k.Path))
		}
		if k.Location != keys.PublicOnly && k.Location != keys.OnSecurityKey {
			if k.Encrypted {
				row("Passphrase:", "yes (kept in the store)")
			} else {
				row("Passphrase:", "none")
			}
		}
		hosts := "none yet"
		if len(k.Hosts) > 0 {
			hosts = strings.Join(k.Hosts, ", ")
			if len(k.Hosts) > 1 {
				hosts += fmt.Sprintf(" (used on %d hosts)", len(k.Hosts))
			}
		}
		row("Hosts:", hosts)
		if k.Hidden {
			row("Hidden:", "yes, from lists only: it still works ("+prog+" keys unhide "+k.Name+")")
		}
		tw.Flush()
		fmt.Fprintln(stdout)
		fmt.Fprintln(stdout, k.PublicKey)
		return exitOK
	})
}

func keysPub(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("keys pub", stderr)
	usageFor(fs, stderr, "pub key")
	ref, code, ok := oneKeyArg(fs, args, stderr)
	if !ok {
		return code
	}
	return withKeys(stderr, "pub", func(m *keys.Manager) int {
		k, err := m.Resolve(ref)
		if err != nil {
			return keysFail(stderr, "pub", err)
		}
		fmt.Fprintln(stdout, k.PublicKey)
		return exitOK
	})
}

func keysExport(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("keys export", stderr)
	yes := fs.Bool("y", false, "do not ask for confirmation")
	out := fs.String("o", "", "write to `file` (created 0600, never replaced) instead of stdout")
	decrypt := fs.Bool("decrypt", false, "write an encrypted key out without its passphrase")
	usageFor(fs, stderr, "export [-y] [-o file] [-decrypt] key")
	ref, code, ok := oneKeyArg(fs, args, stderr)
	if !ok {
		return code
	}
	return withKeys(stderr, "export", func(m *keys.Manager) int {
		k, err := m.Resolve(ref)
		if err != nil {
			return keysFail(stderr, "export", err)
		}
		if *out == "" && stdoutIsTTY(stdout) {
			return keysFail(stderr, "export", errors.New("refusing to print a private key on the terminal: use -o file, or redirect the output"))
		}
		dest := "standard output"
		if *out != "" {
			dest = *out
		}
		state := "unencrypted"
		switch {
		case k.Location == keys.OnSecurityKey:
			state = "a security key handle, useless without the device"
		case k.Encrypted && !*decrypt:
			state = "still passphrase protected"
		}
		if !*yes && !confirm(stderr, fmt.Sprintf("Write the private key of %q to %s (%s)?", k.Name, dest, state)) {
			fmt.Fprintln(stderr, "Nothing exported.")
			return exitError
		}
		pem, err := m.Export(k, *decrypt)
		if err != nil {
			return keysFail(stderr, "export", err)
		}
		defer store.Wipe(pem)
		if *out == "" {
			if _, err := stdout.Write(pem); err != nil {
				return keysFail(stderr, "export", err)
			}
			return exitOK
		}
		f, err := os.OpenFile(*out, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if err != nil {
			return keysFail(stderr, "export", err)
		}
		_, werr := f.Write(pem)
		if cerr := f.Close(); werr == nil {
			werr = cerr
		}
		if werr != nil {
			os.Remove(*out)
			return keysFail(stderr, "export", werr)
		}
		fmt.Fprintf(stderr, "Wrote the private key of %q to %s (0600).\n", k.Name, *out)
		return exitOK
	})
}

func keysRemove(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("keys rm", stderr)
	yes := fs.Bool("y", false, "do not ask for confirmation")
	usageFor(fs, stderr, "rm [-y] key...")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return exitUsage
	}
	return withKeys(stderr, "rm", func(m *keys.Manager) int {
		var targets []keys.Key
		for _, ref := range fs.Args() {
			k, err := m.Resolve(ref)
			if err != nil {
				return keysFail(stderr, "rm", err)
			}
			targets = append(targets, k)
		}
		if !*yes {
			for _, k := range targets {
				fmt.Fprintf(stderr, "  %s  %s  %s\n", k.Name, k.Fingerprint, where(m, k))
				if len(k.Hosts) > 0 {
					fmt.Fprintf(stderr, "    used on %d hosts: %s\n", len(k.Hosts), strings.Join(k.Hosts, ", "))
				}
			}
			q := fmt.Sprintf("Remove these %d keys from ferrybox? ferrybox deletes their private keys, which cannot be recovered; files they were imported from are not touched.", len(targets))
			if len(targets) == 1 {
				q = fmt.Sprintf("Remove %q from ferrybox? ferrybox deletes its private key, which cannot be recovered; a file it was imported from is not touched.", targets[0].Name)
			}
			if !confirm(stderr, q) {
				fmt.Fprintln(stderr, "Nothing removed.")
				return exitError
			}
		}
		for _, k := range targets {
			if err := m.Remove(k); err != nil {
				return keysFail(stderr, "rm", err)
			}
			fmt.Fprintf(stdout, "Removed %s\n", k.Name)
		}
		return exitOK
	})
}
