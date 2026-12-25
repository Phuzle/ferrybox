package daemon

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"net"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/ns"
)

// DefaultHTTPAddr is where the dashboard and its API listen unless
// config.json says otherwise: 127.0.0.1:7319 for the ferrybox namespace,
// 127.0.0.1:7419 for ferrybox-dev (ns.PortsFor).
var DefaultHTTPAddr = "127.0.0.1:" + strconv.Itoa(httpPort)

// DefaultPushAddr is where the Sync push API listens unless config.json says
// otherwise (internal/sync/api): 127.0.0.1:7320, or 7420 for ferrybox-dev.
var DefaultPushAddr = "127.0.0.1:" + strconv.Itoa(pushPort)

var httpPort, pushPort = ns.PortsFor(ns.Name())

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
	// DashboardURL is where the dashboard is reached through a local HTTPS
	// proxy: https://<a name under .localhost>, with a port if not 443. The
	// dashboard answers to that name too, and desktop alerts link there.
	// ferrybox setup --https sets it, --remove-https clears it; "" means
	// http://<http_addr>, which works either way.
	DashboardURL string `json:"dashboard_url,omitempty"`
	// LogLevel is debug, info, warn or error.
	LogLevel string `json:"log_level"`
	// PushAddr is where the Sync push API listens: its own listener, with
	// per-tenant tokens, separate from the dashboard. Unlike http_addr it may
	// be a non-loopback address, for a daemon that apps push to over the
	// network (clients still require HTTPS there, e.g. through a tunnel).
	PushAddr string `json:"push_addr"`
	// Terminal is the app SSH connections open in (ferrybox ssh -open, the
	// dashboard, the menu bar): one of Terminals ("" is "terminal").
	Terminal string `json:"terminal"`
	// HoldFor is how long an ssh the daemon runs waits for the user to
	// answer a password or other prompt before it is skipped: a Go
	// duration such as "12h" ("" is 12h).
	HoldFor string `json:"hold_for"`
}

// Terminals are the values of the terminal setting: macOS Terminal,
// iTerm2, Ghostty, Warp, or print (print the command instead).
var Terminals = []string{"terminal", "iterm2", "ghostty", "warp", "print"}

// DefaultConfig is written to config.json the first time the daemon runs.
func DefaultConfig() Config {
	return Config{HTTPAddr: DefaultHTTPAddr, AllowedHosts: []string{}, LogLevel: "info", PushAddr: DefaultPushAddr, Terminal: "terminal", HoldFor: "12h"}
}

// hostRE is a DNS name: dot-separated labels of letters, digits and inner
// hyphens.
var hostRE = regexp.MustCompile(`^(?i)[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)

// HTTPHosts are the Host names, beyond the API's defaults, that the HTTP
// listener at addr answers to.
func (c Config) HTTPHosts(addr string) []string {
	hosts := append([]string(nil), c.AllowedHosts...)
	if u, err := url.Parse(c.DashboardURL); err == nil && u.Hostname() != "" {
		hosts = append(hosts, u.Hostname())
	}
	if h, _, err := net.SplitHostPort(addr); err == nil {
		hosts = append(hosts, h)
	}
	return hosts
}

// LoadConfig reads path, writing DefaultConfig there (0600) if it does not
// exist. Fields missing from the file keep their defaults.
func LoadConfig(path string) (Config, error) {
	if _, err := os.Stat(path); errors.Is(err, fs.ErrNotExist) {
		cfg := DefaultConfig()
		out, _ := json.MarshalIndent(cfg, "", "  ")
		if err := os.WriteFile(path, append(out, '\n'), 0o600); err != nil {
			return cfg, fmt.Errorf("config: %w", err)
		}
		return cfg, nil
	}
	return ReadConfig(path)
}

// ReadConfig is LoadConfig without creating anything: a missing file reads
// as DefaultConfig.
func ReadConfig(path string) (Config, error) {
	cfg := DefaultConfig()
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, fmt.Errorf("config: %w", err)
	}
	return parseConfig(path, data)
}

// parseConfig reads data, the content of path, with every check there is.
func parseConfig(path string, data []byte) (Config, error) {
	cfg := DefaultConfig()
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

// ErrConfigChanged is EditConfig's error when config.json is not what it read
// any more: an editor or another ferrybox saved it.
var ErrConfigChanged = errors.New("the file changed while saving, so nothing was written: try again")

// EditConfig changes the workspace's config.json with edit (creating the
// workspace, and the file with the defaults, if missing), and writes it back
// whole or not at all. It writes nothing when edit changes nothing, when the
// file or the result would not load (a field nobody knows included: it is
// yours to look at), or when someone else saved the file meanwhile
// (ErrConfigChanged). The daemon reads config.json when it starts, so it
// needs a restart to see the change, except for what its settings routes
// change (settings.go).
func (w Workspace) EditConfig(edit func(*Config)) error {
	if _, err := w.ensure(); err != nil {
		return err
	}
	path := w.ConfigPath()
	if _, err := LoadConfig(path); err != nil { // makes it if missing
		return err
	}
	was, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	cfg, err := parseConfig(path, was)
	if err != nil {
		return err
	}
	before, _ := json.Marshal(cfg)
	edit(&cfg)
	if after, _ := json.Marshal(cfg); bytes.Equal(before, after) {
		return nil
	}
	if err := cfg.Validate(); err != nil {
		return fmt.Errorf("config %s: %w", path, err)
	}
	// Through a symlink (a dotfiles folder), keep the link.
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	tmp, err := os.CreateTemp(filepath.Dir(real), ".config.json.*") // 0600
	if err != nil {
		return fmt.Errorf("config: %w", err)
	}
	defer os.Remove(tmp.Name())
	out, _ := json.MarshalIndent(cfg, "", "  ")
	_, err = tmp.Write(append(out, '\n'))
	if err = errors.Join(err, tmp.Sync(), tmp.Close()); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if now, err := os.ReadFile(real); err != nil || !bytes.Equal(now, was) {
		return errors.Join(err, fmt.Errorf("config %s: %w", path, ErrConfigChanged))
	}
	if err := os.Rename(tmp.Name(), real); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	return nil
}

// checkDashboardURL accepts https://<name>.localhost, with an optional port.
func checkDashboardURL(s string) error {
	u, err := url.Parse(s)
	if err != nil || u.Scheme != "https" || !hostRE.MatchString(u.Hostname()) || !strings.HasSuffix(u.Hostname(), ".localhost") ||
		u.Hostname() != strings.ToLower(u.Hostname()) || s != "https://"+u.Host || !validPort(u) {
		return fmt.Errorf("dashboard_url: %q must be https:// and a lowercase name under .localhost, such as https://ferrybox.localhost", s)
	}
	return nil
}

// validPort accepts a URL without a port, or with one from 1 to 65535.
func validPort(u *url.URL) bool {
	if u.Host == u.Hostname() {
		return true
	}
	n, err := strconv.Atoi(u.Port())
	return err == nil && n > 0 && n <= 65535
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
	if c.DashboardURL != "" {
		if err := checkDashboardURL(c.DashboardURL); err != nil {
			return err
		}
	}
	if _, err := c.slogLevel(); err != nil {
		return err
	}
	if _, port, err := net.SplitHostPort(c.PushAddr); err != nil || port == "" {
		return fmt.Errorf("push_addr: %q is not host:port", c.PushAddr)
	}
	if c.HoldFor != "" {
		if d, err := time.ParseDuration(c.HoldFor); err != nil || d < time.Minute || d > 30*24*time.Hour {
			return fmt.Errorf("hold_for: %q: use a duration from 1m to 720h, such as \"12h\"", c.HoldFor)
		}
	}
	if c.Terminal != "" && !slices.Contains(Terminals, c.Terminal) {
		return fmt.Errorf("terminal: %q is not one of %s", c.Terminal, strings.Join(Terminals, ", "))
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
