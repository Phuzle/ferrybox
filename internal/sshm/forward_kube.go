package sshm

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"github.com/Phuzle/ferrybox/internal/kube"
)

// ViaKubectl marks a forward run as `kubectl port-forward` (T-43): Host is
// the kubeconfig context, Resource the service or pod (svc/name, pod/name)
// in Namespace ("" = the context's), BindPort the local port and
// TargetPort the resource's. kubectl listens on localhost. When the
// context's credentials come from an AWS profile (EKS), an expired sign-in
// puts it in StateNeedsAWSSignIn, and signing in again starts it.
const ViaKubectl = "kubectl"

// Kubectl is the program a kubectl forward runs, and KubectlInstall the
// command that installs it.
const (
	Kubectl        = "kubectl"
	KubectlInstall = kube.Install
)

// KubeInfo is what a kubectl forward's context says about AWS: the profile
// its credentials come from and the EKS cluster (and region) it reaches.
type KubeInfo struct {
	Profile string
	Cluster string
	Region  string
}

var (
	// kubeNameRE is a Kubernetes object name (DNS subdomain).
	kubeNameRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9.]{0,251}[a-z0-9])?$`)
	// namespaceRE is a namespace name (DNS label).
	namespaceRE = regexp.MustCompile(`^[a-z0-9]([-a-z0-9]{0,61}[a-z0-9])?$`)
)

// ValidResource checks what a kubectl forward goes to: svc/<name> or
// pod/<name>.
func ValidResource(r string) error {
	kind, name, ok := strings.Cut(r, "/")
	if !ok || (kind != "svc" && kind != "pod") || !kubeNameRE.MatchString(name) {
		return fmt.Errorf("resource %q: want svc/<name> or pod/<name>", r)
	}
	return nil
}

// ValidNamespace checks a namespace ("" = the context's).
func ValidNamespace(ns string) error {
	if ns != "" && !namespaceRE.MatchString(ns) {
		return fmt.Errorf("namespace %q: lower-case letters, digits and -", ns)
	}
	return nil
}

// normalResource writes service/x and pods/x as svc/x and pod/x.
func normalResource(r string) string {
	kind, name, ok := strings.Cut(strings.TrimSpace(r), "/")
	if !ok {
		return r
	}
	switch strings.ToLower(kind) {
	case "svc", "service", "services":
		kind = "svc"
	case "pod", "pods", "po":
		kind = "pod"
	}
	return kind + "/" + name
}

// ParseKubectlForward reads a kubectl forward: spec is
// [bind_address:]local:remote.
func ParseKubectlForward(context, namespace, resource, spec string) (Forward, error) {
	f := Forward{Host: context, Kind: "L", Via: ViaKubectl, Namespace: namespace, Resource: normalResource(resource), Enabled: true}
	parts, err := splitSpec(spec)
	if err != nil {
		return f, fmt.Errorf("ports %q: %w", spec, err)
	}
	if len(parts) == 3 {
		f.BindAddr, parts = parts[0], parts[1:]
	}
	if len(parts) != 2 {
		return f, fmt.Errorf("ports %q: want LOCAL:REMOTE, e.g. 8080:80", spec)
	}
	if f.BindPort, err = parsePort(parts[0], false); err != nil {
		return f, fmt.Errorf("ports %q: %w", spec, err)
	}
	if f.TargetPort, err = parsePort(parts[1], false); err != nil {
		return f, fmt.Errorf("ports %q: %w", spec, err)
	}
	return f, f.validate()
}

// validateKubectl checks a kubectl forward's own fields.
func (f Forward) validateKubectl() error {
	if err := kube.ValidContext(f.Host); err != nil {
		return err
	}
	if err := ValidResource(f.Resource); err != nil {
		return err
	}
	if err := ValidNamespace(f.Namespace); err != nil {
		return err
	}
	if f.Kind != "L" {
		return fmt.Errorf("kubectl forwards are -L only (not -%s)", f.Kind)
	}
	if f.Instance != "" || f.Region != "" || f.TargetHost != "" {
		return errors.New("a kubectl forward has no instance, region or target host")
	}
	switch strings.ToLower(f.BindAddr) {
	case "", "localhost", "127.0.0.1", "::1":
	default:
		return fmt.Errorf("kubectl forwards listen on localhost only (leave out %s)", f.BindAddr)
	}
	return nil
}

// kubectlArgs are kubectl's arguments for f.
func kubectlArgs(f Forward) []string {
	args := []string{"port-forward", "--context=" + f.Host}
	if f.Namespace != "" {
		args = append(args, "--namespace="+f.Namespace)
	}
	if f.BindAddr != "" {
		args = append(args, "--address="+f.BindAddr)
	}
	return append(args, f.Resource, strconv.Itoa(f.BindPort)+":"+strconv.Itoa(f.TargetPort))
}

// kubectlChatter reports whether a line is kubectl's progress report.
func kubectlChatter(l string) bool {
	return strings.HasPrefix(l, "Forwarding from ") || strings.HasPrefix(l, "Handling connection for ")
}

// kubectlMissing is a *NeedsToolError for kubectl.
func kubectlMissing() *NeedsToolError {
	return &NeedsToolError{Tool: Kubectl, Install: KubectlInstall}
}

// kubectlError marks err with ErrNeedsAWSSignIn when kubectl's output (or
// that of the aws its context runs) says the AWS sign-in is gone.
func kubectlError(err error) error {
	if err == nil {
		return nil
	}
	if kube.SignedOut(err.Error()) {
		return fmt.Errorf("%w: %v", ErrNeedsAWSSignIn, err)
	}
	return err
}

// kubeInfo is what f's context says about AWS (nothing for other forwards,
// or without KubeContext).
func (s *Forwards) kubeInfo(f Forward) KubeInfo {
	if f.Via != ViaKubectl || s.KubeContext == nil {
		return KubeInfo{}
	}
	info, _ := s.KubeContext(f.Host)
	return info
}

// kubeLink is a kubectl forward's dashboard page: its EKS cluster's, with
// the profile, when the context says which; else the Clusters page.
func kubeLink(info KubeInfo) string {
	if info.Cluster == "" || info.Profile == "" {
		return "/aws/clusters"
	}
	q := url.Values{"profile": {info.Profile}}
	return "/aws/clusters/" + url.PathEscape(info.Cluster) + "?" + q.Encode()
}

// shortContext is a context's name for people: an EKS ARN's cluster name.
func shortContext(name string) string {
	if strings.HasPrefix(name, "arn:") {
		if _, after, ok := strings.Cut(name, ":cluster/"); ok {
			return after
		}
	}
	return name
}

// kubectl is the kubectl program to run.
func (s *Forwards) kubectl() string {
	if s.Kubectl != nil {
		if p := s.Kubectl(); p != "" {
			return p
		}
	}
	return Kubectl
}
