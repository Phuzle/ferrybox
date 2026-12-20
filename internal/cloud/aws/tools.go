package aws

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"time"
)

// Tool is one command-line tool the AWS features drive.
type Tool struct {
	Name string `json:"name"`
	// Formula is what `brew install` takes for it (with --cask when Cask).
	Formula string `json:"formula"`
	// Cask: Homebrew has it as a cask (session-manager-plugin), not a
	// formula.
	Cask bool `json:"cask,omitempty"`
	// Install is the whole command that installs it.
	Install string `json:"install"`
	// NeededFor says which features use it.
	NeededFor string `json:"needed_for"`
	Path      string `json:"path,omitempty"`
	Version   string `json:"version,omitempty"`
	// Problem is empty when the tool is there and usable: else "not
	// installed", or what is wrong with it.
	Problem string `json:"problem,omitempty"`
}

// Installed reports whether the tool was found.
func (t Tool) Installed() bool { return t.Path != "" }

// Brew is the brew command that does verb (install, upgrade) to the tool:
// brew <verb> [--cask] <formula>.
func (t Tool) Brew(verb string) []string {
	cmd := []string{"brew", verb}
	if t.Cask {
		cmd = append(cmd, "--cask")
	}
	return append(cmd, t.Formula)
}

type toolSpec struct {
	name, formula, neededFor string
	cask                     bool
	args                     []string
	version                  func(out string) string
}

var (
	awsVersionRE  = regexp.MustCompile(`aws-cli/(\S+)`)
	dottedRE      = regexp.MustCompile(`\d+(\.\d+)+`)
	kubectlTextRE = regexp.MustCompile(`Client Version:\s*v?(\S+)`)
)

var toolSpecs = []toolSpec{
	{"aws", "awscli", "everything AWS", false, []string{"--version"}, func(out string) string {
		if m := awsVersionRE.FindStringSubmatch(out); m != nil {
			return m[1]
		}
		return ""
	}},
	{"session-manager-plugin", "session-manager-plugin", "SSM sessions and tunnels", true, []string{"--version"}, func(out string) string {
		return dottedRE.FindString(out)
	}},
	{"kubectl", "kubectl", "EKS clusters", false, []string{"version", "--client", "--output=json"}, func(out string) string {
		var v struct {
			ClientVersion struct {
				GitVersion string `json:"gitVersion"`
			} `json:"clientVersion"`
		}
		if json.Unmarshal([]byte(out), &v) == nil && v.ClientVersion.GitVersion != "" {
			return strings.TrimPrefix(v.ClientVersion.GitVersion, "v")
		}
		if m := kubectlTextRE.FindStringSubmatch(out); m != nil {
			return m[1]
		}
		return ""
	}},
}

// toolTimeout bounds one version command.
var toolTimeout = 5 * time.Second

// DetectTools finds aws, session-manager-plugin and kubectl with lookPath
// (nil: LookTool, i.e. $PATH and then toolDirs) and asks each for its
// version. It only runs the version commands, never an install.
func DetectTools(ctx context.Context, lookPath func(string) (string, error)) []Tool {
	if lookPath == nil {
		lookPath = LookTool
	}
	out := make([]Tool, 0, len(toolSpecs))
	for _, s := range toolSpecs {
		t := Tool{Name: s.name, Formula: s.formula, Cask: s.cask, NeededFor: s.neededFor}
		t.Install = strings.Join(t.Brew("install"), " ")
		path, err := lookPath(s.name)
		if err != nil {
			t.Problem = "not installed"
			out = append(out, t)
			continue
		}
		t.Path = path
		cctx, cancel := context.WithTimeout(ctx, toolTimeout)
		b, err := exec.CommandContext(cctx, path, s.args...).CombinedOutput()
		cancel()
		text := string(b)
		t.Version = s.version(text)
		switch {
		case err != nil && t.Version == "":
			t.Problem = fmt.Sprintf("%s %s failed: %v", s.name, strings.Join(s.args, " "), err)
		case t.Version == "":
			t.Problem = "cannot read its version"
		case s.name == "aws" && strings.HasPrefix(t.Version, "1."):
			t.Problem = "AWS CLI v1; ferrybox needs v2 (SSO sessions)"
		}
		out = append(out, t)
	}
	return out
}

// InstallCommands are the brew commands that install the tools not found:
// one for the formulas (brew install awscli kubectl) and one for the casks
// (brew install --cask session-manager-plugin), each only when needed; nil
// when none is missing. ferrybox prints them and asks before running them.
func InstallCommands(tools []Tool) [][]string {
	var formulas, casks []string
	for _, t := range tools {
		switch {
		case t.Installed():
		case t.Cask:
			casks = append(casks, t.Formula)
		default:
			formulas = append(formulas, t.Formula)
		}
	}
	var cmds [][]string
	if formulas != nil {
		cmds = append(cmds, append([]string{"brew", "install"}, formulas...))
	}
	if casks != nil {
		cmds = append(cmds, append([]string{"brew", "install", "--cask"}, casks...))
	}
	return cmds
}
