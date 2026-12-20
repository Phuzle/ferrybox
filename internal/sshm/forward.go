package sshm

import (
	"errors"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// A Forward is a saved port forward of one host, run as
// `ssh -N -o ExitOnForwardFailure=yes -L|-R|-D <spec> <host>`.
type Forward struct {
	ID int64 `json:"id"`
	// Host is the ssh host it runs through, as `ssh <host>` resolves it.
	Host string `json:"host"`
	// Kind is "L" (a local port to a remote address), "R" (a remote port to
	// a local address) or "D" (a local SOCKS proxy).
	Kind string `json:"kind"`
	// BindAddr and BindPort are where the forward listens: on this machine
	// for L and D, on the server for R. An empty BindAddr is ssh's default
	// (loopback, unless GatewayPorts says otherwise).
	BindAddr string `json:"bindAddr,omitempty"`
	BindPort int    `json:"bindPort"`
	// TargetHost and TargetPort are where connections go (L and R only),
	// as seen from the server for L and from this machine for R.
	TargetHost string `json:"targetHost,omitempty"`
	TargetPort int    `json:"targetPort,omitempty"`
	// Public says the forward listens where other machines can reach it
	// (Exposed), which the user agreed to with -public: saving such a
	// forward without it is refused. Read back, it is always Exposed().
	Public bool `json:"public,omitempty"`
	// Via is how the forward runs: "" for ssh, ViaSSM for AWS Session
	// Manager (Host is then the AWS profile and Instance the EC2 instance
	// the session goes through; see forward_ssm.go).
	Via      string `json:"via,omitempty"`
	Instance string `json:"instance,omitempty"`
	// Region is the AWS region of an SSM forward; "" is the profile's.
	Region string `json:"region,omitempty"`
	// Namespace and Resource are a kubectl forward's (ViaKubectl): Host
	// is then the kubeconfig context and Resource svc/<name> or
	// pod/<name>, in Namespace ("" = the context's).
	Namespace string `json:"namespace,omitempty"`
	Resource  string `json:"resource,omitempty"`
	Enabled   bool   `json:"enabled"`
	Created   string `json:"created"`
}

// Exposed reports whether the forward listens where other machines can
// connect: a bind address that is not loopback (for L and D on this
// machine; for R on the server).
func (f Forward) Exposed() bool { return !loopbackBind(f.BindAddr) }

// ErrNotPublic: a forward binds where other machines can reach it, and the
// user did not say -public.
var ErrNotPublic = errors.New("listens where other machines can connect")

// checkPublic refuses an exposed forward not marked Public.
func (f Forward) checkPublic() error {
	if f.Exposed() && !f.Public {
		where := "this machine's network"
		if f.Kind == "R" {
			where = "the server's network"
		}
		return fmt.Errorf("%s %w (bind address %s, open to %s); add -public if that is what you want", f, ErrNotPublic, f.BindAddr, where)
	}
	return nil
}

// Spec is the forward in ssh's syntax, the argument of -L, -R or -D.
func (f Forward) Spec() string {
	var b strings.Builder
	if f.BindAddr != "" {
		b.WriteString(bracket(f.BindAddr))
		b.WriteByte(':')
	}
	b.WriteString(strconv.Itoa(f.BindPort))
	if f.Via == ViaKubectl {
		fmt.Fprintf(&b, ":%d", f.TargetPort)
		return b.String()
	}
	if f.Kind != "D" {
		fmt.Fprintf(&b, ":%s:%d", bracket(f.TargetHost), f.TargetPort)
	}
	return b.String()
}

// String is the forward as an ssh flag: "-L 8080:localhost:80", with
// "via SSM <instance>" for an SSM forward.
func (f Forward) String() string {
	if f.Via == ViaSSM {
		return "-" + f.Kind + " " + f.Spec() + " via SSM " + f.Instance
	}
	if f.Via == ViaKubectl {
		s := "-L " + f.Spec() + " to " + f.Resource
		if f.Namespace != "" {
			s += " in " + f.Namespace
		}
		return s + " via kubectl"
	}
	return "-" + f.Kind + " " + f.Spec()
}

// Local reports whether the forward listens on this machine.
func (f Forward) Local() bool { return f.Kind == "L" || f.Kind == "D" }

func bracket(h string) string {
	if strings.Contains(h, ":") {
		return "[" + h + "]"
	}
	return h
}

// ParseForward reads a forward in ssh's syntax: kind is L, R or D, and spec
// is [bind_address:]port:host:hostport (L, R) or [bind_address:]port (D).
// IPv6 addresses go in brackets. Unix socket forwards are not supported.
func ParseForward(host, kind, spec string) (Forward, error) {
	f := Forward{Host: host, Kind: strings.ToUpper(strings.TrimPrefix(kind, "-")), Enabled: true}
	if err := validName(host); err != nil {
		return f, err
	}
	if f.Kind != "L" && f.Kind != "R" && f.Kind != "D" {
		return f, fmt.Errorf("forward kind %q: use L, R or D", kind)
	}
	parts, err := splitSpec(spec)
	if err != nil {
		return f, fmt.Errorf("forward %q: %w", spec, err)
	}
	want := map[string][]int{"L": {3, 4}, "R": {3, 4}, "D": {1, 2}}[f.Kind]
	if len(parts) != want[0] && len(parts) != want[1] {
		if f.Kind == "D" {
			return f, fmt.Errorf("forward %q: -D takes [bind_address:]port", spec)
		}
		return f, fmt.Errorf("forward %q: -%s takes [bind_address:]port:host:hostport", spec, f.Kind)
	}
	if len(parts) == want[1] {
		f.BindAddr, parts = parts[0], parts[1:]
	}
	if f.BindPort, err = parsePort(parts[0], f.Kind == "R"); err != nil {
		return f, fmt.Errorf("forward %q: %w", spec, err)
	}
	if f.Kind != "D" {
		f.TargetHost = parts[1]
		if f.TargetPort, err = parsePort(parts[2], false); err != nil {
			return f, fmt.Errorf("forward %q: %w", spec, err)
		}
	}
	return f, f.validate()
}

// splitSpec splits on colons outside brackets and drops the brackets.
func splitSpec(s string) ([]string, error) {
	var parts []string
	for s != "" {
		var p string
		if strings.HasPrefix(s, "[") {
			end := strings.IndexByte(s, ']')
			if end < 0 {
				return nil, errors.New("unclosed [")
			}
			p, s = s[1:end], s[end+1:]
			if s != "" && !strings.HasPrefix(s, ":") {
				return nil, errors.New("] must be followed by :")
			}
		} else if i := strings.IndexByte(s, ':'); i >= 0 {
			p, s = s[:i], s[i:]
		} else {
			p, s = s, ""
		}
		parts = append(parts, p)
		if strings.HasPrefix(s, ":") {
			s = s[1:]
			if s == "" {
				parts = append(parts, "")
			}
		}
	}
	return parts, nil
}

// parsePort reads 1..65535 (0 too for -R, where the server picks).
func parsePort(s string, zeroOK bool) (int, error) {
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 || n > 65535 || (n == 0 && !zeroOK) || strings.HasPrefix(s, "+") {
		return 0, fmt.Errorf("port %q: want 1 to 65535", s)
	}
	return n, nil
}

// validate checks the fields of a forward from any source.
func (f Forward) validate() error {
	if f.Via != ViaKubectl {
		if err := validName(f.Host); err != nil {
			return err
		}
	}
	if f.Kind != "L" && f.Kind != "R" && f.Kind != "D" {
		return fmt.Errorf("forward kind %q: use L, R or D", f.Kind)
	}
	if err := f.validateVia(); err != nil {
		return err
	}
	if f.Via == ViaKubectl {
		if f.BindPort < 1 || f.BindPort > 65535 {
			return fmt.Errorf("port %d: want 1 to 65535", f.BindPort)
		}
		if f.TargetPort < 1 || f.TargetPort > 65535 {
			return fmt.Errorf("target port %d: want 1 to 65535", f.TargetPort)
		}
		return nil
	}
	if err := validAddr(f.BindAddr, true); err != nil {
		return fmt.Errorf("bind address: %w", err)
	}
	if f.BindPort < 0 || f.BindPort > 65535 || (f.BindPort == 0 && f.Kind != "R") {
		return fmt.Errorf("port %d: want 1 to 65535", f.BindPort)
	}
	if f.Kind == "D" {
		if f.TargetHost != "" || f.TargetPort != 0 {
			return errors.New("-D has no target")
		}
		return nil
	}
	if err := validAddr(f.TargetHost, false); err != nil {
		return fmt.Errorf("target: %w", err)
	}
	if f.TargetPort < 1 || f.TargetPort > 65535 {
		return fmt.Errorf("target port %d: want 1 to 65535", f.TargetPort)
	}
	return nil
}

// validAddr accepts a host name or an IP address; "*" and "" only for a
// bind address.
func validAddr(s string, bind bool) error {
	switch {
	case s == "":
		if bind {
			return nil
		}
		return errors.New("empty host")
	case s == "*" && bind:
		return nil
	case net.ParseIP(s) != nil:
		return nil
	case strings.HasPrefix(s, "/"):
		return fmt.Errorf("%q: unix socket forwards are not supported", s)
	case len(s) > 253 || strings.HasPrefix(s, "-") || strings.HasPrefix(s, "."):
		return fmt.Errorf("%q is not a host name", s)
	}
	for _, r := range s {
		if !(r == '-' || r == '.' || r == '_' || r >= '0' && r <= '9' || r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return fmt.Errorf("%q is not a host name", s)
		}
	}
	return nil
}

// wildcardBind reports whether a local bind address listens on every
// interface.
func wildcardBind(a string) bool { return a == "*" || a == "0.0.0.0" || a == "::" }

// loopbackBind reports whether a local bind address is a loopback one;
// "" and localhost are, as ssh binds them by default.
func loopbackBind(a string) bool {
	if a == "" || strings.EqualFold(a, "localhost") {
		return true
	}
	ip := net.ParseIP(a)
	return ip != nil && ip.IsLoopback()
}

// overlap reports whether two local forwards would want the same socket.
func overlap(a, b Forward) bool {
	if !a.Local() || !b.Local() || a.BindPort != b.BindPort {
		return false
	}
	if wildcardBind(a.BindAddr) || wildcardBind(b.BindAddr) {
		return true
	}
	if loopbackBind(a.BindAddr) && loopbackBind(b.BindAddr) {
		return true
	}
	return strings.EqualFold(a.BindAddr, b.BindAddr)
}

// listenAddrs are the addresses to try in a port check for a local forward.
func (f Forward) listenAddrs() []string {
	port := strconv.Itoa(f.BindPort)
	switch {
	case wildcardBind(f.BindAddr):
		return []string{net.JoinHostPort("", port)}
	case loopbackBind(f.BindAddr) && net.ParseIP(f.BindAddr) == nil:
		return []string{net.JoinHostPort("127.0.0.1", port), net.JoinHostPort("::1", port)}
	}
	return []string{net.JoinHostPort(f.BindAddr, port)}
}
