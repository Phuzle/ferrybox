package aws

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"github.com/Phuzle/ferrybox/internal/cli"
)

// toolDirs are where aws and session-manager-plugin usually live, for a
// process (the daemon under launchd) whose PATH has none of them.
var toolDirs = []string{"/opt/homebrew/bin", "/usr/local/bin", "/usr/local/sessionmanagerplugin/bin"}

// ToolPath finds a tool on $PATH, then in toolDirs. "" if not found.
func ToolPath(name string) string {
	if p, err := exec.LookPath(name); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			return abs
		}
		return p
	}
	for _, d := range toolDirs {
		p := filepath.Join(d, name)
		if fi, err := os.Stat(p); err == nil && !fi.IsDir() && fi.Mode()&0o111 != 0 {
			return p
		}
	}
	return ""
}

// LookTool is ToolPath as a lookPath for DetectTools: an error when the
// tool is not found.
func LookTool(name string) (string, error) {
	if p := ToolPath(name); p != "" {
		return p, nil
	}
	return "", fmt.Errorf("%s: %w", name, exec.ErrNotFound)
}

// AWSPath is ToolPath("aws"), or "aws" when it is not found (the error
// then names it).
func AWSPath() string {
	if p := ToolPath("aws"); p != "" {
		return p
	}
	return "aws"
}

// ToolEnv is this process's environment with the folders of aws and
// session-manager-plugin put first on PATH, for running aws: it starts the
// plugin by name.
func ToolEnv() []string {
	var dirs []string
	for _, name := range []string{"aws", "session-manager-plugin"} {
		if p := ToolPath(name); p != "" && !slices.Contains(dirs, filepath.Dir(p)) {
			dirs = append(dirs, filepath.Dir(p))
		}
	}
	env := slices.DeleteFunc(os.Environ(), func(kv string) bool { return strings.HasPrefix(kv, "AWS_PAGER=") })
	env = append(env, "AWS_PAGER=") // never a pager: there is no terminal
	path := os.Getenv("PATH")
	if len(dirs) == 0 {
		return env
	}
	env = slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "PATH=") })
	full := strings.Join(dirs, string(os.PathListSeparator))
	if path != "" {
		full += string(os.PathListSeparator) + path
	}
	return append(env, "PATH="+full)
}

// shellSafe matches a path that needs no quoting in a ProxyCommand (which
// ssh runs with the shell, after expanding % tokens).
var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_./+-]+$`)

// SSMProxyCommand is the ProxyCommand that reaches a host's sshd through
// Session Manager (AWS-StartSSHSession); the host's HostName is the
// instance id (%h). ssh run by the daemon has a bare PATH, so the command
// names aws by its absolute path and puts the plugin's folder (and aws's)
// on PATH: both paths must be absolute and need no shell quoting, or it
// refuses. profile may be empty (the default profile).
func SSMProxyCommand(awsPath, pluginPath, profile string) (string, error) {
	if profile != "" {
		if err := ValidProfileName(profile); err != nil {
			return "", err
		}
	}
	for _, t := range []struct{ name, path string }{{"aws", awsPath}, {"session-manager-plugin", pluginPath}} {
		switch {
		case t.path == "":
			return "", errors.New(t.name + " is not installed (" + cli.Command("aws", "tools", "-install") + ")")
		case !filepath.IsAbs(t.path) || !shellSafe.MatchString(t.path):
			return "", fmt.Errorf("%s is at %q: ferrybox writes only an absolute path of letters, digits and _ . / + - into a ProxyCommand", t.name, t.path)
		}
	}
	dirs := []string{filepath.Dir(pluginPath)}
	if d := filepath.Dir(awsPath); d != dirs[0] {
		dirs = append(dirs, d)
	}
	pc := "env PATH=" + strings.Join(append(dirs, "/usr/bin", "/bin"), ":") + " " + awsPath +
		" ssm start-session --target %h --document-name AWS-StartSSHSession --parameters portNumber=%p"
	if profile != "" {
		pc += " --profile " + profile
	}
	return pc, nil
}
