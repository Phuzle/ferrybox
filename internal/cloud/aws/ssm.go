package aws

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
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
	env := os.Environ()
	path := os.Getenv("PATH")
	if len(dirs) == 0 {
		return env
	}
	env = slices.DeleteFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "PATH=") })
	full := strings.Join(dirs, string(os.PathListSeparator))
	if path != "" {
		full += string(os.PathListSeparator) + path
	}
	return append(env, "PATH="+full, "AWS_PAGER=")
}

// shellSafe matches a path that needs no quoting in a ProxyCommand (which
// ssh runs with the shell, after expanding % tokens).
var shellSafe = regexp.MustCompile(`^[A-Za-z0-9_./+-]+$`)

// SSMProxyCommand is the ProxyCommand that reaches a host's sshd through
// Session Manager (AWS-StartSSHSession); the host's HostName is the
// instance id (%h). awsPath and pluginPath are the tools' absolute paths
// ("" if not found): ssh run by the daemon has a bare PATH, so the command
// names aws by its path and puts the plugin's folder on PATH. profile may
// be empty (the default profile).
func SSMProxyCommand(awsPath, pluginPath, profile string) (string, error) {
	if profile != "" && !profileRE.MatchString(profile) {
		return "", errors.New("AWS profile " + profile + ": use letters, digits and - _ . @ +")
	}
	aws := "aws"
	if awsPath != "" && shellSafe.MatchString(awsPath) {
		aws = awsPath
	}
	var b strings.Builder
	if pluginPath != "" && shellSafe.MatchString(pluginPath) {
		dirs := []string{filepath.Dir(pluginPath)}
		if aws != "aws" && filepath.Dir(aws) != dirs[0] {
			dirs = append(dirs, filepath.Dir(aws))
		}
		b.WriteString("env PATH=" + strings.Join(append(dirs, "/usr/bin", "/bin"), ":") + " ")
	}
	b.WriteString(aws + " ssm start-session --target %h --document-name AWS-StartSSHSession --parameters portNumber=%p")
	if profile != "" {
		b.WriteString(" --profile " + profile)
	}
	return b.String(), nil
}

var profileRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@+-]*$`)
