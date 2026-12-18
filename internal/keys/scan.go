package keys

import (
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Found is a key found in a folder such as ~/.ssh. Scanning reads files and
// never moves or changes them.
type Found struct {
	PublicInfo
	Comment string
	// Path is the private key file, or the .pub file when there is no private
	// key next to it.
	Path       string
	PubPath    string // "" when there is no .pub file
	HasPrivate bool
	Encrypted  bool
}

// files in ~/.ssh that are never keys
var notKeys = map[string]bool{
	"config": true, "known_hosts": true, "known_hosts.old": true,
	"authorized_keys": true, "authorized_keys2": true, "environment": true, "rc": true,
}

// maxKeyFile bounds what a scan reads: a 16384-bit RSA key in PEM is about
// 13 KiB, so anything far larger is not a key.
const maxKeyFile = 64 << 10

// Scan lists the SSH keys directly inside dir: private keys (with or without
// a .pub next to them) and .pub files on their own. Unreadable files and
// files that are not keys are skipped. A missing dir is not an error.
func Scan(dir string) ([]Found, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	names := map[string]bool{}
	for _, e := range entries {
		if fileLike(e) {
			names[e.Name()] = true
		}
	}
	var out []Found
	seen := map[string]bool{} // .pub files already paired with a private key
	for _, e := range entries {
		name := e.Name()
		if !fileLike(e) || notKeys[name] || strings.HasSuffix(name, ".pub") || strings.HasPrefix(name, ".") {
			continue
		}
		path := filepath.Join(dir, name)
		data, ok := readSmall(path)
		if !ok || !LooksPrivate(data) {
			continue
		}
		f := Found{Path: path, HasPrivate: true, Encrypted: isEncrypted(data)}
		pub := PublicFromPrivate(data)
		if names[name+".pub"] {
			pubPath := filepath.Join(dir, name+".pub")
			if pdata, ok := readSmall(pubPath); ok {
				if p, comment, err := ParsePublic(pdata); err == nil && (pub == nil || string(p.Marshal()) == string(pub.Marshal())) {
					pub, f.Comment, f.PubPath = p, comment, pubPath
					seen[name+".pub"] = true
				}
			}
		}
		if pub == nil {
			// An encrypted PEM key without a .pub: nothing to show without
			// the passphrase.
			continue
		}
		info, err := Describe(pub)
		if err != nil {
			continue
		}
		f.PublicInfo = info
		out = append(out, f)
	}
	for _, e := range entries {
		name := e.Name()
		if !fileLike(e) || !strings.HasSuffix(name, ".pub") || seen[name] {
			continue
		}
		path := filepath.Join(dir, name)
		data, ok := readSmall(path)
		if !ok {
			continue
		}
		pub, comment, err := ParsePublic(data)
		if err != nil {
			continue
		}
		info, err := Describe(pub)
		if err != nil {
			continue
		}
		out = append(out, Found{PublicInfo: info, Comment: comment, Path: path, PubPath: path})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out, nil
}

// fileLike: a regular file or a symlink (people link keys into ~/.ssh);
// readSmall checks what a link points at.
func fileLike(e fs.DirEntry) bool { return e.Type().IsRegular() || e.Type()&fs.ModeSymlink != 0 }

func readSmall(path string) ([]byte, bool) {
	st, err := os.Stat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > maxKeyFile {
		return nil, false
	}
	data, err := os.ReadFile(path)
	return data, err == nil
}
