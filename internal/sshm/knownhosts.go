package sshm

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"
	"golang.org/x/crypto/ssh/knownhosts"
)

// KnownHost is one entry of a known_hosts file.
type KnownHost struct {
	File string `json:"file"`
	Line int    `json:"line"`
	// Marker is "", "@cert-authority" or "@revoked".
	Marker string `json:"marker,omitempty"`
	// Hosts are the entry's host patterns; for a hashed entry, the hash
	// (which only says whether it is a given host; see Matches).
	Hosts       []string `json:"hosts"`
	Hashed      bool     `json:"hashed,omitempty"`
	Type        string   `json:"type"`
	Fingerprint string   `json:"fingerprint"`
	Comment     string   `json:"comment,omitempty"`

	key ssh.PublicKey
}

// MaxKnownHostsSize caps a known_hosts file ferrybox reads.
const MaxKnownHostsSize = 16 << 20

// readSmallFile reads a regular file of at most max bytes (nil, nil if it
// does not exist).
func readSmallFile(path string, max int64) ([]byte, error) {
	f, err := os.Open(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !fi.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a plain file", path)
	}
	if fi.Size() > max {
		return nil, fmt.Errorf("%s is larger than %d bytes", path, max)
	}
	return os.ReadFile(path)
}

// ReadKnownHosts reads the entries of known_hosts files, in order. A file
// that does not exist has none; lines ferrybox cannot parse are skipped.
func ReadKnownHosts(files ...string) ([]KnownHost, error) {
	var out []KnownHost
	for _, file := range files {
		data, err := readSmallFile(file, MaxKnownHostsSize)
		if err != nil {
			return nil, err
		}
		for i, line := range bytes.Split(data, []byte("\n")) {
			if k, ok := parseKnownLine(file, i+1, line); ok {
				out = append(out, k)
			}
		}
	}
	return out, nil
}

func parseKnownLine(file string, n int, line []byte) (KnownHost, bool) {
	line = bytes.TrimRight(line, "\r")
	t := bytes.TrimSpace(line)
	if len(t) == 0 || t[0] == '#' {
		return KnownHost{}, false
	}
	marker, hosts, key, comment, _, err := ssh.ParseKnownHosts(line)
	if err != nil || key == nil {
		return KnownHost{}, false
	}
	k := KnownHost{File: file, Line: n, Hosts: hosts, Type: key.Type(), Fingerprint: ssh.FingerprintSHA256(key), Comment: comment, key: key}
	if marker != "" {
		k.Marker = "@" + marker
	}
	k.Hashed = len(hosts) == 1 && strings.HasPrefix(hosts[0], "|1|")
	return k, true
}

// knownAddress is how known_hosts names host on port: "host", or
// "[host]:port" when the port is not 22.
func knownAddress(host string, port int) string {
	return knownhosts.Normalize(net.JoinHostPort(host, strconv.Itoa(port)))
}

// hashMatches reports whether a hashed entry ("|1|salt|hash") is address.
func hashMatches(entry, address string) bool {
	parts := strings.Split(entry, "|")
	if len(parts) != 4 || parts[1] != "1" {
		return false
	}
	salt, err1 := base64.StdEncoding.DecodeString(parts[2])
	want, err2 := base64.StdEncoding.DecodeString(parts[3])
	if err1 != nil || err2 != nil {
		return false
	}
	m := hmac.New(sha1.New, salt)
	m.Write([]byte(address))
	return hmac.Equal(m.Sum(nil), want)
}

// Names reports whether the entry names host on port exactly: one of its
// patterns is that address (no wildcards), or its hash is.
func (k KnownHost) Names(host string, port int) bool {
	addr := knownAddress(host, port)
	if k.Hashed {
		return hashMatches(k.Hosts[0], addr)
	}
	return slices.Contains(k.Hosts, addr) ||
		(port == 22 && slices.Contains(k.Hosts, host)) // ssh-keygen writes plain names for 22
}

// RemoveKnownHost removes from file the plain entries (not @cert-authority
// or @revoked lines) that name host on port, hashed or not, and returns how
// many. A line naming other hosts too is removed whole, as ssh-keygen -R
// does. The file keeps its mode (a symlink stays one: its target is
// written), is replaced in one rename, and a copy of the old one goes to
// backupDir first. If the file changes while this runs, nothing is written
// and the error is ErrChanged.
func RemoveKnownHost(file, host string, port int, backupDir string, now time.Time) (removed int, backup string, err error) {
	real, err := filepath.EvalSymlinks(file)
	if errors.Is(err, fs.ErrNotExist) {
		return 0, "", nil
	}
	if err != nil {
		return 0, "", err
	}
	data, err := readSmallFile(real, MaxKnownHostsSize)
	if err != nil {
		return 0, "", err
	}
	fi, err := os.Stat(real)
	if err != nil {
		return 0, "", err
	}
	lines := bytes.SplitAfter(data, []byte("\n"))
	var keep [][]byte
	for i, line := range lines {
		k, ok := parseKnownLine(file, i+1, bytes.TrimRight(line, "\n"))
		if ok && k.Marker == "" && k.Names(host, port) {
			removed++
			continue
		}
		keep = append(keep, line)
	}
	if removed == 0 {
		return 0, "", nil
	}
	if err := os.MkdirAll(backupDir, 0o700); err != nil {
		return 0, "", err
	}
	bf, err := os.CreateTemp(backupDir, filepath.Base(real)+".ferrybox-backup-"+now.UTC().Format("20060102T150405Z")+"-*")
	if err != nil {
		return 0, "", err
	}
	_, err = bf.Write(data)
	if cerr := bf.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		os.Remove(bf.Name())
		return 0, "", err
	}
	// Still what we read? (ssh may have appended a key meanwhile.)
	if again, err := readSmallFile(real, MaxKnownHostsSize); err != nil || !bytes.Equal(again, data) {
		os.Remove(bf.Name())
		return 0, "", fmt.Errorf("%s: %w", file, ErrChanged)
	}
	if err := writeAtomic(real, bytes.Join(keep, nil), fi.Mode().Perm()); err != nil {
		return 0, "", err
	}
	return removed, bf.Name(), nil
}

// SSHSettings is what `ssh -G host` says ssh will use: keywords in lower
// case, the first value of each.
func SSHSettings(ctx context.Context, sshBin, host string) (map[string]string, error) {
	if err := validHost(host); err != nil {
		return nil, err
	}
	if sshBin == "" {
		sshBin = "ssh"
	}
	out, err := exec.CommandContext(ctx, sshBin, "-G", "--", host).Output()
	if err != nil {
		return nil, fmt.Errorf("ssh -G %s: %w", host, err)
	}
	cfg := map[string]string{}
	for _, l := range strings.Split(string(out), "\n") {
		if key, val, ok := strings.Cut(strings.TrimSpace(l), " "); ok {
			if _, seen := cfg[key]; !seen {
				cfg[key] = val
			}
		}
	}
	return cfg, nil
}

// KnownHostsFiles splits ssh -G's userknownhostsfile and
// globalknownhostsfile values into paths, ~ expanded.
func KnownHostsFiles(cfg map[string]string, home string) (user, global []string) {
	split := func(v string) []string {
		var out []string
		for _, f := range strings.Fields(v) {
			if f == "none" {
				continue
			}
			if strings.HasPrefix(f, "~/") {
				f = filepath.Join(home, f[2:])
			}
			out = append(out, f)
		}
		return out
	}
	return split(cfg["userknownhostsfile"]), split(cfg["globalknownhostsfile"])
}

// HostKeyCheck is what CheckHostKey found.
type HostKeyCheck struct {
	// Address is how known_hosts names the host ("name" or "[name]:port").
	Address string `json:"address"`
	// Status is known (the key is in known_hosts), unknown (no key for the
	// host), changed (known_hosts has other keys for it: never accepted)
	// or revoked.
	Status string `json:"status"`
	// Now is the key the server shows.
	Now     string `json:"now"`
	NowType string `json:"now_type"`
	// Known are the fingerprints known_hosts has for the host.
	Known []string `json:"known,omitempty"`
}

// CheckHostKey connects to address (host:port; no ProxyJump or
// ProxyCommand) just far enough to see its host key, and compares it with
// known_hosts files. It asks for a key type known_hosts already has for
// the host, as ssh does, so a server with several keys is not reported as
// changed. It never logs in and never writes known_hosts.
func CheckHostKey(ctx context.Context, address, name string, port int, files []string) (HostKeyCheck, error) {
	res := HostKeyCheck{Address: knownAddress(name, port)}
	entries, err := ReadKnownHosts(files...)
	if err != nil {
		return res, err
	}
	var algos []string
	for _, e := range entries {
		if e.Marker == "" && e.Names(name, port) {
			res.Known = append(res.Known, e.Fingerprint)
			algos = append(algos, keyAlgorithms(e.Type)...)
		}
	}
	var existing []string
	for _, f := range files {
		if _, err := os.Stat(f); err == nil {
			existing = append(existing, f)
		}
	}
	var cb ssh.HostKeyCallback
	if len(existing) > 0 {
		if cb, err = knownhosts.New(existing...); err != nil {
			return res, err
		}
	}
	errSeen := errors.New("seen")
	var verdict error
	cfg := &ssh.ClientConfig{
		User:              "ferrybox-hostkey-check",
		HostKeyAlgorithms: algos,
		Timeout:           10 * time.Second,
		HostKeyCallback: func(hostname string, remote net.Addr, key ssh.PublicKey) error {
			res.Now, res.NowType = ssh.FingerprintSHA256(key), key.Type()
			if cb == nil {
				verdict = &knownhosts.KeyError{}
			} else {
				verdict = cb(net.JoinHostPort(name, strconv.Itoa(port)), remote, key)
			}
			return errSeen // never go on to log in
		},
	}
	d := net.Dialer{Timeout: 10 * time.Second}
	conn, err := d.DialContext(ctx, "tcp", address)
	if err != nil {
		return res, err
	}
	defer conn.Close()
	if dl, ok := ctx.Deadline(); ok {
		conn.SetDeadline(dl)
	}
	_, _, _, err = ssh.NewClientConn(conn, address, cfg)
	if res.Now == "" {
		return res, fmt.Errorf("no host key from %s: %w", address, err)
	}
	var kerr *knownhosts.KeyError
	var rerr *knownhosts.RevokedError
	switch {
	case verdict == nil:
		res.Status = "known"
	case errors.As(verdict, &rerr):
		res.Status = "revoked"
	case errors.As(verdict, &kerr) && len(kerr.Want) > 0:
		res.Status = "changed"
	case errors.As(verdict, &kerr):
		res.Status = "unknown"
	default:
		return res, verdict
	}
	return res, nil
}

// keyAlgorithms are the host key algorithms that present a key of type t.
func keyAlgorithms(t string) []string {
	if t == ssh.KeyAlgoRSA {
		return []string{ssh.KeyAlgoRSASHA512, ssh.KeyAlgoRSASHA256, ssh.KeyAlgoRSA}
	}
	return []string{t}
}
