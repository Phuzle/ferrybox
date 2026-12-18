package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/sshm"
)

// askpassMode reports whether ferrybox was started by ssh as SSH_ASKPASS
// for an ssh the daemon runs.
func askpassMode() bool { return os.Getenv(sshm.AskpassEnv) == "1" }

// runAskpass is ferrybox as ssh's askpass helper: args is the prompt.
func runAskpass(args []string, stdout, stderr io.Writer) int {
	return sshm.RunAskpassHelper(args, os.Getenv, stdout, stderr)
}

// readSecretLine reads one line without echo from the terminal, or from
// stdin when it is not a terminal (a pipe). The caller wipes it.
func readSecretLine(stderr io.Writer, prompt string) ([]byte, error) {
	if stdinIsTTY() {
		fmt.Fprint(stderr, prompt)
		s, err := readPassword()
		fmt.Fprintln(stderr)
		if err != nil {
			store.Wipe(s)
			return nil, err
		}
		return s, nil
	}
	r := bufio.NewReaderSize(keysStdin, maxPassphrase+2)
	line, err := r.ReadSlice('\n')
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("reading stdin: %w", err)
	}
	out := append([]byte(nil), strings.TrimRight(string(line), "\r\n")...)
	for i := range line {
		line[i] = 0
	}
	if len(out) > maxPassphrase {
		store.Wipe(out)
		return nil, fmt.Errorf("longer than %d bytes", maxPassphrase)
	}
	return out, nil
}

var promptsCommands = []command{
	{"ls", "list the questions ssh runs of the daemon are waiting on", promptsList},
	{"answer", "answer one (a password is read from the terminal, never the command line)", promptsAnswer},
	{"dismiss", "skip one: that ssh fails, and the same question for the host is not asked again for hold_for", promptsDismiss},
}

var promptsWorkspace string

func runPrompts(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("prompts", stderr)
	fs.StringVar(&promptsWorkspace, "workspace", "", "workspace `dir` (default $"+daemon.WorkspaceEnv+", else "+daemon.DefaultWorkspace+")")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: ferrybox prompts [-workspace dir] [ls | answer | dismiss] ...")
		fmt.Fprintln(stderr, "When an ssh that ferrybox serve runs (a forward, an install...) asks for a password,")
		fmt.Fprintln(stderr, "a passphrase or whether to trust a new host key, ferrybox holds it, shows a")
		fmt.Fprintln(stderr, "notification and waits for an answer here (or from the dashboard).")
		for _, c := range promptsCommands {
			fmt.Fprintf(stderr, "  %-8s %s\n", c.name, c.summary)
		}
	}
	promptsWorkspace = ""
	if code, ok := parse(fs, args); !ok {
		return code
	}
	args = fs.Args()
	if len(args) == 0 {
		return promptsList(nil, stdout, stderr)
	}
	for _, c := range promptsCommands {
		if c.name == args[0] {
			return c.run(args[1:], stdout, stderr)
		}
	}
	fmt.Fprintf(stderr, "ferrybox prompts: unknown command %q\n", args[0])
	return exitUsage
}

func promptsClient() (*api.Client, error) {
	ws, err := daemon.ResolveWorkspace(promptsWorkspace)
	if err != nil {
		return nil, err
	}
	return api.NewSocketClient(ws.SocketPath()), nil
}

func promptsFail(stderr io.Writer, name string, err error) int {
	fmt.Fprintf(stderr, "ferrybox prompts %s: %v\n", name, err)
	return exitError
}

func promptsList(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("prompts ls", stderr)
	asJSON := fs.Bool("json", false, "print JSON")
	if code, ok := parse(fs, args); !ok {
		return code
	}
	c, err := promptsClient()
	if err != nil {
		return promptsFail(stderr, "ls", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp sshm.PromptsResponse
	if err := c.Get(ctx, "/v1/prompts", &resp); err != nil {
		return promptsFail(stderr, "ls", err)
	}
	if *asJSON {
		return printJSON(stdout, stderr, resp)
	}
	if len(resp.Prompts) == 0 {
		fmt.Fprintln(stdout, "Nothing is waiting for you.")
		return exitOK
	}
	tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(tw, "ID\tHOST\tKIND\tJOB\tWAITING\tQUESTION")
	for _, p := range resp.Prompts {
		q := strings.Join(strings.Fields(p.Text), " ")
		if p.Note != "" {
			q += " (" + p.Note + ")"
		}
		fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%s\n", p.ID, dash(p.Host), p.Kind, dash(p.Job), time.Since(p.Created).Round(time.Second), q)
	}
	tw.Flush()
	return exitOK
}

func promptsAnswer(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("prompts answer", stderr)
	save := fs.Bool("save", false, "also save the password for the host (secret store), so it is not asked again")
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: ferrybox prompts answer [-save] id [yes | no | SHA256:fingerprint]")
		fmt.Fprintln(stderr, "A host key or yes/no question takes its answer as an argument. A password,")
		fmt.Fprintln(stderr, "passphrase or code is read from the terminal without echo (or from a pipe).")
		fs.PrintDefaults()
	}
	pos, code, ok := parseAnyOrder(fs, args)
	if !ok {
		return code
	}
	if len(pos) < 1 || len(pos) > 2 {
		fs.Usage()
		return exitUsage
	}
	c, err := promptsClient()
	if err != nil {
		return promptsFail(stderr, "answer", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var resp sshm.PromptsResponse
	if err := c.Get(ctx, "/v1/prompts", &resp); err != nil {
		return promptsFail(stderr, "answer", err)
	}
	var p *sshm.PromptView
	for i := range resp.Prompts {
		if resp.Prompts[i].ID == pos[0] {
			p = &resp.Prompts[i]
		}
	}
	if p == nil {
		return promptsFail(stderr, "answer", fmt.Errorf("no prompt %q is waiting (see ferrybox prompts ls)", pos[0]))
	}
	var answer []byte
	switch p.Kind {
	case sshm.KindHostKey, sshm.KindConfirm:
		if len(pos) != 2 {
			fmt.Fprintf(stderr, "%s asks: %s\n", dash(p.Host), strings.TrimSpace(p.Text))
			return promptsFail(stderr, "answer", errors.New("give the answer: yes or no (or, for a host key, its SHA256: fingerprint)"))
		}
		answer = []byte(pos[1])
	default:
		if len(pos) == 2 {
			return promptsFail(stderr, "answer", errors.New("a password is never given on the command line; it is read from the terminal"))
		}
		answer, err = readSecretLine(stderr, strings.TrimSpace(p.Text)+" ")
		if err != nil {
			return promptsFail(stderr, "answer", err)
		}
	}
	req := sshm.AnswerRequest{Answer: string(answer), Save: *save}
	store.Wipe(answer)
	err = c.Do(ctx, http.MethodPost, "/v1/prompts/"+p.ID+"/answer", req, nil)
	req.Answer = ""
	if err != nil {
		return promptsFail(stderr, "answer", err)
	}
	fmt.Fprintf(stdout, "Answered %s\n", p.ID)
	return exitOK
}

func promptsDismiss(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("prompts dismiss", stderr)
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() != 1 {
		fmt.Fprintln(stderr, "Usage: ferrybox prompts dismiss id")
		return exitUsage
	}
	c, err := promptsClient()
	if err != nil {
		return promptsFail(stderr, "dismiss", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := c.Do(ctx, http.MethodPost, "/v1/prompts/"+fs.Arg(0)+"/dismiss", nil, nil); err != nil {
		return promptsFail(stderr, "dismiss", err)
	}
	fmt.Fprintf(stdout, "Dismissed %s\n", fs.Arg(0))
	return exitOK
}

// hostsPassword is `ferrybox hosts password set|rm|ls [host]`: a host's
// password in the secret store, for the ssh runs of the daemon.
func hostsPassword(args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("hosts password", stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: ferrybox hosts password (set | rm) host | ls")
		fmt.Fprintln(stderr, "Saves a host's login password in the secret store (the Keychain on macOS). ssh runs")
		fmt.Fprintln(stderr, "that ferrybox serve makes (forwards, installs...) answer that host's password")
		fmt.Fprintln(stderr, "question with it, once per ssh. set reads it from the terminal, never the command line.")
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	pos := fs.Args()
	if len(pos) == 0 || (pos[0] == "ls") != (len(pos) == 1) || len(pos) > 2 {
		fs.Usage()
		return exitUsage
	}
	ws, err := daemon.ResolveWorkspace(hostsWorkspace)
	if err != nil {
		return hostsFail(stderr, "password", err)
	}
	st, err := openSecrets(ws.Dir)
	if err != nil {
		return hostsFail(stderr, "password", err)
	}
	switch pos[0] {
	case "ls":
		hosts, err := sshm.PasswordHosts(st)
		if err != nil {
			return hostsFail(stderr, "password", err)
		}
		for _, h := range hosts {
			fmt.Fprintln(stdout, h)
		}
		return exitOK
	case "set":
		pw, err := readSecretLine(stderr, "Password for "+pos[1]+": ")
		if err != nil {
			return hostsFail(stderr, "password", err)
		}
		err = sshm.SavePassword(st, pos[1], pw)
		store.Wipe(pw)
		if err != nil {
			return hostsFail(stderr, "password", err)
		}
		fmt.Fprintf(stdout, "Saved the password for %s\n", pos[1])
		if w := store.Warning(st); w != "" {
			fmt.Fprintln(stderr, "ferrybox: "+w)
		}
		return exitOK
	case "rm":
		if err := sshm.DeletePassword(st, pos[1]); err != nil {
			if errors.Is(err, store.ErrNotFound) {
				return hostsFail(stderr, "password", fmt.Errorf("no saved password for %s", pos[1]))
			}
			return hostsFail(stderr, "password", err)
		}
		fmt.Fprintf(stdout, "Removed the password for %s\n", pos[1])
		return exitOK
	}
	fs.Usage()
	return exitUsage
}
