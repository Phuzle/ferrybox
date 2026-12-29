package main

import (
	"os"
	"slices"
	"strings"

	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/sshm"
	"github.com/Phuzle/ferrybox/internal/webterm"
)

// newTerminals is the terminal in the dashboard: `ferrybox ssh -- <host>`,
// for the hosts of the user's ssh config.
func newTerminals() *webterm.Service {
	return &webterm.Service{
		HasHost: func(host string) (bool, error) {
			home, err := os.UserHomeDir()
			if err != nil {
				return false, err
			}
			// Read now, so that a host added a moment ago is there.
			c, err := sshm.Load(sshm.Paths{Home: home})
			if err != nil {
				return false, err
			}
			_, ok := c.Host(host, sshm.LocalUser())
			return ok, nil
		},
		SSH: func(ws daemon.Workspace, host string) (webterm.Command, error) {
			exe, err := sshExecutable()
			if err != nil {
				return webterm.Command{}, err
			}
			return webterm.Command{Argv: sshm.LoginArgv(exe, ws.Dir, host), Env: terminalEnv(aws.ToolEnv())}, nil
		},
		// A command in an app's container (apps part 8): plain ssh (no host
		// container or login commands), with a terminal.
		SSHRemote: func(ws daemon.Workspace, host, remote string) (webterm.Command, error) {
			exe, err := sshExecutable()
			if err != nil {
				return webterm.Command{}, err
			}
			return webterm.Command{Argv: []string{exe, "ssh", "-workspace", ws.Dir, "-plain", "-t", "--", host, "--", remote}, Env: terminalEnv(aws.ToolEnv())}, nil
		},
	}
}

// terminalEnv is env for an ssh with a terminal of its own: it asks there, not
// in the dashboard's prompts, and the terminal is xterm.js, whatever the
// daemon was started from.
func terminalEnv(env []string) []string {
	env = slices.DeleteFunc(slices.Clone(env), func(kv string) bool {
		name, _, _ := strings.Cut(kv, "=")
		return name == "TERM" || name == "COLORTERM" || name == ns.Env ||
			strings.HasPrefix(name, "SSH_ASKPASS") || strings.HasPrefix(name, "TERM_PROGRAM")
	})
	env = append(env, "TERM=xterm-256color", "COLORTERM=truecolor")
	if ns.Overridden() {
		env = append(env, ns.Env+"="+ns.Name())
	}
	return env
}
