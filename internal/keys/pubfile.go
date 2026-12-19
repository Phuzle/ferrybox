package keys

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/crypto/ssh"

	"github.com/Phuzle/ferrybox/internal/fsperm"
	"github.com/Phuzle/ferrybox/internal/ns"
)

// PublicDir is where ferrybox writes keys' public halves for ssh to name in
// IdentityFile: ~/.ssh/<namespace>/pubkeys (~/.ssh/ferrybox/pubkeys), one <id>.pub per key, where id is
// the key's ID (from the key itself, lower-case hex). Every workspace shares
// it, and a file's name can only ever mean one key, so two keys can never
// share a file, even on a case-insensitive disk. It is apart from FileDir
// (~/.ssh/ferrybox/keys), where file keys keep <name> and <name>.pub.
func PublicDir(home string) string { return filepath.Join(SSHDir(home), "pubkeys") }

// SSHDir is ferrybox's folder in ~/.ssh: ~/.ssh/<namespace>, so
// ~/.ssh/ferrybox, or ~/.ssh/ferrybox-dev for a development build.
func SSHDir(home string) string { return filepath.Join(home, ".ssh", ns.Name()) }

// LegacyPublicDir is where T-14 wrote <name>.pub (shared with FileDir);
// see MigratePublicRef.
func LegacyPublicDir(home string) string { return filepath.Join(SSHDir(home), "keys") }

// ErrNoPrivate means ferrybox has only the public half of a key, so ssh
// cannot sign with it through ferrybox.
var ErrNoPrivate = errors.New("ferrybox has only the public half of this key")

// ErrPublicFileMismatch means a public key file holds another key than its
// name says; ferrybox leaves it alone.
var ErrPublicFileMismatch = errors.New("holds a different key")

// keyIDOf is the ID of the key in an authorized_keys line.
func keyIDOf(line string) (string, ssh.PublicKey, error) {
	pub, _, _, _, err := ssh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		return "", nil, err
	}
	sum := sha256.Sum256(pub.Marshal())
	return hex.EncodeToString(sum[:6]), pub, nil
}

// IdentityFile returns the file for ssh's IdentityFile that picks k, writing
// it if needed. For keys the ferrybox agent signs with (in the secret store
// or a private key file), that is k's public key in
// ~/.ssh/ferrybox/pubkeys/<id>.pub: with IdentitiesOnly, ssh offers only the
// agent key that matches it. A security key is used through its handle file
// (ssh talks to the key itself).
//
// The folders are made private (0700) and must stay so; the file is 0600
// and is rewritten only when its contents differ. A file there that holds
// another key is never replaced (ErrPublicFileMismatch).
func IdentityFile(home string, k Key) (string, error) {
	switch k.Location {
	case PublicOnly:
		return "", fmt.Errorf("%s: %w", k.Name, ErrNoPrivate)
	case OnSecurityKey:
		if k.Path == "" {
			return "", fmt.Errorf("%s: the security key's handle file is not known", k.Name)
		}
		return k.Path, nil
	}
	id, pub, err := keyIDOf(k.PublicKey)
	if err != nil {
		return "", fmt.Errorf("keys: %s: %w", k.Name, err)
	}
	if k.ID != "" && k.ID != id {
		return "", fmt.Errorf("keys: %s: its ID %s does not match its public key (%s)", k.Name, k.ID, id)
	}
	dir := PublicDir(home)
	for _, d := range []string{filepath.Dir(filepath.Dir(dir)), filepath.Dir(dir), dir} {
		if err := os.Mkdir(d, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
			return "", fmt.Errorf("keys: %w", err)
		}
	}
	for _, d := range []string{filepath.Dir(dir), dir} {
		if _, err := fsperm.PrivateDir(d); err != nil {
			return "", fmt.Errorf("keys: %w", err)
		}
	}
	path := filepath.Join(dir, id+".pub")
	want := []byte(k.PublicKey + "\n")
	fi, err := os.Lstat(path)
	switch {
	case err == nil && !fi.Mode().IsRegular():
		return "", fmt.Errorf("keys: %s is not a plain file; ferrybox will not replace it", path)
	case err == nil:
		have, err := os.ReadFile(path)
		if err != nil {
			return "", fmt.Errorf("keys: %w", err)
		}
		if bytes.Equal(have, want) {
			return path, nil
		}
		if _, old, err := keyIDOf(string(have)); err != nil || !bytes.Equal(old.Marshal(), pub.Marshal()) {
			return "", fmt.Errorf("keys: %s %w than %s; move it away and try again", path, ErrPublicFileMismatch, k.Name)
		}
		// Same key, another comment: rewrite.
	case !errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("keys: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "."+id+".pub.tmp-*")
	if err != nil {
		return "", fmt.Errorf("keys: %w", err)
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.Write(want); err != nil {
		tmp.Close()
		return "", fmt.Errorf("keys: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return "", fmt.Errorf("keys: %w", err)
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return "", fmt.Errorf("keys: %w", err)
	}
	return path, nil
}

// IsLegacyPublicRef reports whether an IdentityFile value is one T-14 wrote:
// <LegacyPublicDir>/<name>.pub, and returns name. Such a file is shared by
// every workspace and may by now hold another key with that name (or that
// name in another case).
func IsLegacyPublicRef(home, identityFile string) (name string, ok bool) {
	dir, file := filepath.Split(identityFile)
	if filepath.Clean(dir) != LegacyPublicDir(home) || filepath.Ext(file) != ".pub" {
		return "", false
	}
	name = file[:len(file)-len(".pub")]
	return name, ValidName(name)
}
