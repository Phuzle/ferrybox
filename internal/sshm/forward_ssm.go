package sshm

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// ViaSSM marks a forward run through AWS Systems Manager Session Manager:
// `aws ssm start-session` with AWS-StartPortForwardingSession (to a port of
// the instance itself) or AWS-StartPortForwardingSessionToRemoteHost (to a
// host the instance can reach, e.g. RDS). No SSH, no open port, no bastion.
// The aws CLI starts session-manager-plugin, which listens on the local
// port. Only -L forwards, on loopback.
const ViaSSM = "ssm"

// ssmRegionRE is an AWS region name (aws.ValidRegion's rule).
var ssmRegionRE = regexp.MustCompile(`^[a-z]{2}(-[a-z]+)+-[0-9]+$`)

// StateNeedsAWSSignIn: the forward's AWS profile has no valid sign-in (the
// SSO session expired). It keeps retrying with backoff; signing in again
// (fbx aws login) brings it back.
const StateNeedsAWSSignIn = "needs-aws-sign-in"

// ErrNeedsAWSSignIn is in the error of an SSM forward that failed because
// its AWS sign-in expired.
var ErrNeedsAWSSignIn = errors.New("needs AWS sign-in")

// StateNotAllowed: AWS refused the session (access denied): the forward's
// profile, or rather its role, may not start it. Retrying cannot help, so
// the forward is not started again until it is changed (another profile)
// or switched on again.
const StateNotAllowed = "not-allowed"

// ErrAWSNotAllowed is in the error of an SSM forward AWS refused to start
// (a *NotAllowedError).
var ErrAWSNotAllowed = errors.New("not allowed by AWS")

// StateNeedsTool: a program the forward needs is not installed
// (session-manager-plugin, for an SSM forward). Retrying cannot help, so
// the forward is not started again until it is switched on again (Try
// again), which looks for the program again: installing it needs no
// daemon restart.
const StateNeedsTool = "needs-tool"

// ErrNeedsTool is in the error of a forward that could not start because
// a program it needs is not installed (a *NeedsToolError).
var ErrNeedsTool = errors.New("a needed tool is not installed")

// SSMPlugin is the program aws runs for an SSM forward, and SSMPluginInstall
// the command that installs it: a Homebrew cask, not a formula.
const (
	SSMPlugin        = "session-manager-plugin"
	SSMPluginInstall = "brew install --cask session-manager-plugin"
)

// NeedsToolError says which program a forward needs and how to install it.
type NeedsToolError struct {
	Tool    string
	Install string
}

func (e *NeedsToolError) Error() string {
	return e.Tool + " is not installed. Install it with: " + e.Install + ", then press Try again"
}

// Is makes errors.Is(err, ErrNeedsTool) true.
func (e *NeedsToolError) Is(target error) bool { return target == ErrNeedsTool }

// pluginMissing is a *NeedsToolError for session-manager-plugin.
func pluginMissing() *NeedsToolError {
	return &NeedsToolError{Tool: SSMPlugin, Install: SSMPluginInstall}
}

// pluginMissingLines are what aws prints when it cannot find
// session-manager-plugin.
var pluginMissingLines = []string{"sessionmanagerplugin is not found", "session-manager-plugin-not-found"}

// preflight checks, before f starts, what it needs that ferrybox can look
// for: session-manager-plugin for an SSM forward (when s.SSMPluginPath is
// set). Looked up at every start.
func (s *Forwards) preflight(f Forward) error {
	if f.Via == ViaKubectl {
		if s.Kubectl != nil && s.Kubectl() == "" {
			return kubectlMissing()
		}
		return nil
	}
	if f.Via != ViaSSM || s.SSMPluginPath == nil {
		return nil
	}
	if s.SSMPluginPath() == "" {
		return pluginMissing()
	}
	return nil
}

// NotAllowedError says, in plain words, that AWS refused an SSM forward's
// profile and what the profile's role needs instead.
type NotAllowedError struct {
	Profile  string
	Role     string // the role (an SSO permission set's name), if aws said
	Account  string
	Action   string // e.g. ssm:StartSession, if aws said
	Resource string // what the action was refused on, if aws said
	Instance string
	Document string // the Session Manager document of the forward
}

func (e *NotAllowedError) Error() string {
	who := "profile " + e.Profile
	switch {
	case e.Role != "" && e.Account != "":
		who += " (role " + e.Role + " in account " + e.Account + ")"
	case e.Role != "":
		who += " (role " + e.Role + ")"
	}
	msg := "AWS did not allow " + who + " to start this tunnel"
	if e.Action != "" {
		msg += ": it may not use " + e.Action
		if e.Resource != "" {
			msg += " on " + e.Resource
		}
	}
	return msg + ". A tunnel needs ssm:StartSession on instance " + e.Instance + " and on the document " + e.Document +
		". Pick a profile whose role allows that."
}

// Is makes errors.Is(err, ErrAWSNotAllowed) true.
func (e *NotAllowedError) Is(target error) bool { return target == ErrAWSNotAllowed }

var (
	// deniedRE matches aws's ways of saying the caller lacks a permission.
	deniedRE      = regexp.MustCompile(`(?i)AccessDenied|not authorized to perform|UnauthorizedOperation|is not authorized to`)
	deniedActRE   = regexp.MustCompile(`not authorized to perform:? ([A-Za-z0-9-]+:[A-Za-z0-9*]+)`)
	deniedResRE   = regexp.MustCompile(`on resource:? (arn:[^\s;]+)`)
	deniedUserRE  = regexp.MustCompile(`arn:aws[a-z-]*:(?:sts|iam)::([0-9]{12}):(assumed-role|role|user)/([^/\s;]+)`)
	ssoRoleNameRE = regexp.MustCompile(`^AWSReservedSSO_(.+)_[0-9a-f]{16}$`)
)

// notAllowed reads aws's output for f: a *NotAllowedError when it says the
// profile lacks a permission, else nil.
func notAllowed(f Forward, out string) *NotAllowedError {
	if !deniedRE.MatchString(out) {
		return nil
	}
	doc, _ := f.ssmDocument()
	e := &NotAllowedError{Profile: f.Host, Instance: f.Instance, Document: doc}
	if m := deniedActRE.FindStringSubmatch(out); m != nil {
		e.Action = m[1]
	}
	if m := deniedResRE.FindStringSubmatch(out); m != nil {
		e.Resource = resourceName(m[1])
	}
	if m := deniedUserRE.FindStringSubmatch(out); m != nil {
		e.Account = m[1]
		if m[2] != "user" {
			e.Role = m[3]
			if r := ssoRoleNameRE.FindStringSubmatch(m[3]); r != nil {
				e.Role = r[1]
			}
		}
	}
	return e
}

// resourceName shortens an ARN to what it names: "instance i-…",
// "document AWS-…"; other ARNs as they are.
func resourceName(arn string) string {
	parts := strings.SplitN(arn, ":", 6)
	if len(parts) == 6 {
		kind, id, ok := strings.Cut(parts[5], "/")
		if ok && (kind == "instance" || kind == "document" || kind == "managed-instance") {
			return kind + " " + id
		}
	}
	return arn
}

var (
	instanceRE   = regexp.MustCompile(`^(i|mi)-[0-9a-f]{8,17}$`)
	awsProfileRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.@+-]*$`)
)

// ValidInstanceID checks an EC2 (i-…) or managed (mi-…) instance id.
func ValidInstanceID(id string) error {
	if !instanceRE.MatchString(id) {
		return fmt.Errorf("instance %q: want i-0123456789abcdef0", id)
	}
	return nil
}

// ValidAWSProfile checks an AWS profile name as ferrybox passes it on.
func ValidAWSProfile(name string) error {
	if !awsProfileRE.MatchString(name) {
		return fmt.Errorf("AWS profile %q: use letters, digits and - _ . @ +", name)
	}
	return nil
}

// ParseSSMForward reads an SSM forward: profile is the AWS profile, instance
// the instance the session goes through, spec -L's [bind:]port:host:hostport.
// A target of localhost (or the instance id) reaches the instance itself.
func ParseSSMForward(profile, instance, spec string) (Forward, error) {
	f, err := ParseForward(profile, "L", spec)
	if err != nil {
		return f, err
	}
	f.Via, f.Instance = ViaSSM, instance
	return f, f.validate()
}

func (f Forward) validateVia() error {
	switch f.Via {
	case "":
		if f.Instance != "" || f.Region != "" {
			return errors.New("an instance and a region are only for SSM forwards")
		}
		if f.Namespace != "" || f.Resource != "" {
			return errors.New("a namespace and a resource are only for kubectl forwards")
		}
		return nil
	case ViaKubectl:
		return f.validateKubectl()
	case ViaSSM:
		if f.Namespace != "" || f.Resource != "" {
			return errors.New("a namespace and a resource are only for kubectl forwards")
		}
	default:
		return fmt.Errorf("forward via %q: ssh, ssm or kubectl", f.Via)
	}
	if err := ValidAWSProfile(f.Host); err != nil {
		return err
	}
	if err := ValidInstanceID(f.Instance); err != nil {
		return err
	}
	if f.Region != "" && !ssmRegionRE.MatchString(f.Region) {
		return fmt.Errorf("AWS region %q: want e.g. eu-west-1", f.Region)
	}
	if f.Kind != "L" {
		return fmt.Errorf("SSM forwards are -L only (not -%s)", f.Kind)
	}
	// session-manager-plugin listens on localhost whatever is asked: take
	// only the addresses that mean that, never one it would quietly ignore.
	if b := strings.ToLower(f.BindAddr); b != "" && b != "localhost" && b != "127.0.0.1" {
		return fmt.Errorf("SSM forwards listen on localhost only (leave out %s)", f.BindAddr)
	}
	return nil
}

// ssmDocument is the Session Manager document and parameters for f.
func (f Forward) ssmDocument() (string, string) {
	params := map[string][]string{
		"portNumber":      {strconv.Itoa(f.TargetPort)},
		"localPortNumber": {strconv.Itoa(f.BindPort)},
	}
	doc := "AWS-StartPortForwardingSession"
	if t := strings.ToLower(f.TargetHost); t != "localhost" && t != "127.0.0.1" && t != f.Instance {
		doc = "AWS-StartPortForwardingSessionToRemoteHost"
		params["host"] = []string{f.TargetHost}
	}
	b, _ := json.Marshal(params) // keys sorted: a stable command line
	return doc, string(b)
}

// ssmArgs are the arguments of the aws command that runs an SSM forward.
func ssmArgs(f Forward) []string {
	doc, params := f.ssmDocument()
	args := []string{"ssm", "start-session", "--profile", f.Host}
	if f.Region != "" {
		args = append(args, "--region", f.Region)
	}
	return append(args,
		"--target", f.Instance,
		"--document-name", doc,
		"--parameters", params,
	)
}

// command is the process that runs f: ssh, or aws for an SSM forward.
func (s *Forwards) command(f Forward, fork bool) *exec.Cmd {
	if f.Via == ViaKubectl {
		cmd := exec.Command(s.kubectl(), kubectlArgs(f)...)
		if s.KubeEnv != nil {
			cmd.Env = s.KubeEnv()
		}
		return cmd
	}
	if f.Via != ViaSSM {
		return exec.Command(s.SSH, s.sshArgsFor(f, fork)...)
	}
	cmd := exec.Command(s.AWS(), ssmArgs(f)...)
	if s.AWSEnv != nil {
		cmd.Env = s.AWSEnv()
	}
	return cmd
}

// interpreterRE matches the programs that run scripts, in any case:
// Homebrew's aws is a Python script, and its Python shows in ps as
// "…/Python.app/Contents/MacOS/Python /opt/homebrew/bin/aws ssm …"
// (elsewhere "…/python3.12 …").
var interpreterRE = regexp.MustCompile(`(?i)^(python[0-9.]*|sh|bash|dash|zsh|ksh|perl[0-9.]*|ruby[0-9.]*|node)$`)

// sameCommand reports whether ps's command line for a process is the
// command recorded when it was started: the same, or the same run by an
// interpreter (a script): an interpreter, maybe its options, then the
// script (the recorded program, by path if it was recorded with one, else
// by name) and the very same arguments.
func sameCommand(ps, recorded string) bool {
	if ps == "" || recorded == "" {
		return false
	}
	if ps == recorded {
		return true
	}
	prog, args, _ := strings.Cut(recorded, " ")
	head := ps
	if args != "" {
		if !strings.HasSuffix(ps, " "+args) {
			return false
		}
		head = strings.TrimSuffix(ps, " "+args)
	}
	words := strings.Fields(head)
	if len(words) < 2 || !interpreterRE.MatchString(filepath.Base(words[0])) {
		return false
	}
	script := words[len(words)-1]
	if strings.Contains(prog, "/") {
		return script == prog
	}
	return filepath.Base(script) == prog
}

// ssmChatter reports whether a line is aws's or the plugin's progress
// report, not an error: kept out of lastError.
func ssmChatter(l string) bool {
	if strings.HasPrefix(l, "Port ") && strings.Contains(l, " opened for sessionId ") {
		return true
	}
	for _, p := range []string{"Starting session with SessionId", "Waiting for connections", "Connection accepted for session", "Exiting session with sessionId"} {
		if strings.HasPrefix(l, p) {
			return true
		}
	}
	return false
}

// awsSignInLines are what the aws CLI prints when a profile's SSO sign-in
// is missing or expired.
var awsSignInLines = []string{
	"token has expired",
	"sso session associated with this profile has expired",
	"error loading sso token",
	"error when retrieving token from sso",
	"the sso session associated with this profile",
	"unable to locate credentials",
	"expiredtoken",
}

// ssmError turns err into a *NeedsToolError when aws says it cannot find
// session-manager-plugin, marks it with ErrNeedsAWSSignIn when aws's output
// says the profile's sign-in is gone, and turns it into a *NotAllowedError
// when aws says the profile lacks a permission.
func ssmError(f Forward, err error) error {
	if err == nil {
		return nil
	}
	low := strings.ToLower(err.Error())
	for _, l := range pluginMissingLines {
		if strings.Contains(low, l) {
			return pluginMissing()
		}
	}
	for _, l := range awsSignInLines {
		if strings.Contains(low, l) {
			return fmt.Errorf("%w: %v", ErrNeedsAWSSignIn, err)
		}
	}
	if e := notAllowed(f, err.Error()); e != nil {
		return e
	}
	return err
}

// AWSSignedIn starts again now the SSM forwards of these AWS profiles (and
// the kubectl forwards whose context gets its credentials from one) that
// are waiting in StateNeedsAWSSignIn (instead of at their next retry).
// aws.Sessions calls it when a profile's sign-in comes back.
func (s *Forwards) AWSSignedIn(profiles []string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, r := range s.runners {
		profile := r.f.Host
		switch r.f.Via {
		case ViaSSM:
		case ViaKubectl:
			profile = r.status().AWSProfile // looked up when it last started
		default:
			continue
		}
		if profile == "" || !slices.Contains(profiles, profile) {
			continue
		}
		if r.status().State == StateNeedsAWSSignIn {
			r.kick("the AWS sign-in came back")
		}
	}
}
