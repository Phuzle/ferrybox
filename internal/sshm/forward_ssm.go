package sshm

import (
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"regexp"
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

// StateNeedsAWSSignIn: the forward's AWS profile has no valid sign-in (the
// SSO session expired). It keeps retrying with backoff; signing in again
// (fbx aws login) brings it back.
const StateNeedsAWSSignIn = "needs-aws-sign-in"

// ErrNeedsAWSSignIn is in the error of an SSM forward that failed because
// its AWS sign-in expired.
var ErrNeedsAWSSignIn = errors.New("needs AWS sign-in")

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
		if f.Instance != "" {
			return errors.New("an instance is only for SSM forwards")
		}
		return nil
	case ViaSSM:
	default:
		return fmt.Errorf("forward via %q: ssh or ssm", f.Via)
	}
	if err := ValidAWSProfile(f.Host); err != nil {
		return err
	}
	if err := ValidInstanceID(f.Instance); err != nil {
		return err
	}
	if f.Kind != "L" {
		return fmt.Errorf("SSM forwards are -L only (not -%s)", f.Kind)
	}
	if !loopbackBind(f.BindAddr) {
		return fmt.Errorf("SSM forwards listen on loopback only (not %s)", f.BindAddr)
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
	return []string{"ssm", "start-session",
		"--profile", f.Host,
		"--target", f.Instance,
		"--document-name", doc,
		"--parameters", params,
	}
}

// command is the process that runs f: ssh, or aws for an SSM forward.
func (s *Forwards) command(f Forward, fork bool) *exec.Cmd {
	if f.Via != ViaSSM {
		return exec.Command(s.SSH, s.sshArgsFor(f, fork)...)
	}
	cmd := exec.Command(s.AWS(), ssmArgs(f)...)
	if s.AWSEnv != nil {
		cmd.Env = s.AWSEnv()
	}
	return cmd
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

// ssmError marks err with ErrNeedsAWSSignIn when aws's output says the
// profile's sign-in is gone.
func ssmError(err error) error {
	if err == nil {
		return nil
	}
	low := strings.ToLower(err.Error())
	for _, l := range awsSignInLines {
		if strings.Contains(low, l) {
			return fmt.Errorf("%w: %v", ErrNeedsAWSSignIn, err)
		}
	}
	return err
}
