package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"os"
	"regexp"
	"strings"
)

// DefaultHTTPAddr is where the dashboard and its API listen unless
// config.json says otherwise.
const DefaultHTTPAddr = "127.0.0.1:7319"

// Config is config.json in the workspace. Fields are added as tasks need
// them; unknown fields are an error so typos do not pass silently.
type Config struct {
	// HTTPAddr is the dashboard's listen address. It must be a loopback
	// address: the dashboard is local only.
	HTTPAddr string `json:"http_addr"`
	// AllowedHosts are extra Host names the dashboard answers to, besides
	// localhost, 127.0.0.1, ::1 and http_addr's host: names under .localhost
	// (e.g. "ferrybox.localhost" behind a local proxy) or loopback IPs. Exact
	// names, no wildcards.
	AllowedHosts []string `json:"allowed_hosts"`
	// LogLevel is debug, info, warn or error.
	LogLevel string `json:"log_level"`
}

// DefaultConfig is written to config.json the first time the daemon runs.
func DefaultConfig() Config {
	return Config{HTTPAddr: DefaultHTTPAddr, AllowedHosts: []string{}, LogLevel: "info"}
}

// hostRE is a DNS name: dot-separated labels of letters, digits and inner
// hyphens.
var hostRE = regexp.MustCompile(`^(?i)[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)

// HTTPHosts are the Host names, beyond the API's defaults, that the HTTP
// listener at addr answers to.
func (c Config) HTTPHosts(addr string) []string {
	hosts := append([]string(nil), c.AllowedHosts...)
	if h, _, err := net.SplitHostPort(addr); err == nil {
		hosts = append(hosts, h)
	}
	return hosts
}

// LoadConfig reads path, writing DefaultConfig there (0600) if it does not
// exist. Fields missing from the file keep their defaults.
func LoadConfig(path string) (Config, error) {
	cfg := DefaultConfig()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		out, _ := json.MarshalIndent(cfg, "", "  ")
		if err := os.WriteFile(path, append(out, '\n'), 0o600); err != nil {
			return cfg, fmt.Errorf("config: %w", err)
		}
		return cfg, nil
	}
	if err != nil {
		return cfg, fmt.Errorf("config: %w", err)
	}
	dec := json.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&cfg); err != nil {
		return cfg, fmt.Errorf("config %s: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return cfg, fmt.Errorf("config %s: %w", path, err)
	}
	return cfg, nil
}

// Validate checks the values.
func (c Config) Validate() error {
	if err := checkLoopback(c.HTTPAddr); err != nil {
		return fmt.Errorf("http_addr: %w", err)
	}
	for _, h := range c.AllowedHosts {
		if ip := net.ParseIP(h); ip != nil {
			if !ip.IsLoopback() {
				return fmt.Errorf("allowed_hosts: %q is not a loopback address", h)
			}
			continue
		}
		lh := strings.ToLower(strings.TrimSuffix(h, "."))
		if !hostRE.MatchString(lh) || (lh != "localhost" && !strings.HasSuffix(lh, ".localhost")) {
			return fmt.Errorf("allowed_hosts: %q must be a name under .localhost or a loopback IP (no ports, schemes or wildcards)", h)
		}
	}
	if _, err := c.slogLevel(); err != nil {
		return err
	}
	return nil
}

func (c Config) slogLevel() (slog.Level, error) {
	var l slog.Level
	if err := l.UnmarshalText([]byte(c.LogLevel)); err != nil {
		return 0, fmt.Errorf("log_level: %q is not debug, info, warn or error", c.LogLevel)
	}
	return l, nil
}

// checkLoopback accepts host:port where host is a loopback IP or localhost.
func checkLoopback(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%q: %w", addr, err)
	}
	if host == "localhost" {
		return nil
	}
	if ip := net.ParseIP(host); ip != nil && ip.IsLoopback() {
		return nil
	}
	return fmt.Errorf("%q is not a loopback address; the dashboard listens on this machine only", addr)
}
