package keys

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"github.com/Phuzle/ferrybox/internal/fsperm"
)

// PublicDir is where ferrybox writes keys' public halves for ssh to name in
// IdentityFile: ~/.ssh/ferrybox/keys.
func PublicDir(home string) string { return filepath.Join(home, ".ssh", "ferrybox", "keys") }

// ErrNoPrivate means ferrybox has only the public half of a key, so ssh
// cannot sign with it through ferrybox.
var ErrNoPrivate = errors.New("ferrybox has only the public half of this key")

// IdentityFile returns the file for ssh's IdentityFile that picks k, writing
// it if needed. For keys the ferrybox agent signs with (in the secret store
// or a private key file), that is k's public key in
// ~/.ssh/ferrybox/keys/<name>.pub: with IdentitiesOnly, ssh offers only the
// agent key that matches it. A security key is used through its handle file
// (ssh talks to the key itself).
//
// The folders are made private (0700) and must stay so; the file is
// 0600 and is rewritten only when its contents differ.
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
	if !ValidName(k.Name) {
		return "", fmt.Errorf("key name %q cannot be a file name", k.Name)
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
	path := filepath.Join(dir, k.Name+".pub")
	want := []byte(k.PublicKey + "\n")
	fi, err := os.Lstat(path)
	switch {
	case err == nil && !fi.Mode().IsRegular():
		return "", fmt.Errorf("keys: %s is not a plain file; ferrybox will not replace it", path)
	case err == nil:
		if have, err := os.ReadFile(path); err == nil && bytes.Equal(have, want) {
			return path, nil
		}
	case !errors.Is(err, fs.ErrNotExist):
		return "", fmt.Errorf("keys: %w", err)
	}
	tmp, err := os.CreateTemp(dir, "."+k.Name+".pub.tmp-*")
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
