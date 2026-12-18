package keys

import (
	"context"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
)

// SecurityKeyRequest says how to make a key on a hardware security key.
type SecurityKeyRequest struct {
	Type    Type // Ed25519SK (the default) or ECDSASK
	Comment string
	// Resident asks the device to keep the key so `ssh-keygen -K` can get it
	// back on another machine.
	Resident bool
	// Stdin, Stdout and Stderr are given to ssh-keygen, which prompts the
	// user to touch the key (and for a PIN).
	Stdin          io.Reader
	Stdout, Stderr io.Writer
}

// SecurityKeyResult is what ssh-keygen wrote: the key handle (an OpenSSH
// private key file that only works with the device) and the public key.
type SecurityKeyResult struct {
	Handle  []byte
	Public  []byte
	Command []string // the ssh-keygen arguments run, for tests and logs
}

// SSHKeygen runs ssh-keygen; tests replace it.
var SSHKeygen = func(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer) error {
	cmd := exec.CommandContext(ctx, "ssh-keygen", args...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, stdout, stderr
	return cmd.Run()
}

// SecurityKeyArgs returns the ssh-keygen arguments for req writing to path.
// The handle is written without a passphrase (-N ""): ssh-keygen could only
// take one on its command line, where other processes can read it, and the
// handle is useless without the device. ferrybox keeps it in the store.
func SecurityKeyArgs(req SecurityKeyRequest, path string) ([]string, error) {
	t := req.Type
	if t == "" {
		t = Ed25519SK
	}
	if !t.SecurityKey() {
		return nil, fmt.Errorf("%w: %s is not a security key type", ErrUnsupported, t)
	}
	args := []string{"-q", "-t", string(t), "-C", oneLine(req.Comment), "-f", path, "-N", ""}
	if req.Resident {
		args = append(args, "-O", "resident")
	}
	return args, nil
}

// GenerateSecurityKey makes a key on a security key by running
// `ssh-keygen -t ed25519-sk` (or ecdsa-sk) into a private temporary folder,
// reads back what it wrote and removes the files.
func GenerateSecurityKey(ctx context.Context, req SecurityKeyRequest) (*SecurityKeyResult, error) {
	dir, err := os.MkdirTemp("", "ferrybox-sk-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	path := filepath.Join(dir, "key")
	args, err := SecurityKeyArgs(req, path)
	if err != nil {
		return nil, err
	}
	if err := SSHKeygen(ctx, args, req.Stdin, req.Stdout, req.Stderr); err != nil {
		return nil, fmt.Errorf("keys: ssh-keygen -t %s: %w", args[2], err)
	}
	handle, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("keys: ssh-keygen wrote no key: %w", err)
	}
	pub, err := os.ReadFile(path + ".pub")
	if err != nil {
		return nil, fmt.Errorf("keys: ssh-keygen wrote no public key: %w", err)
	}
	return &SecurityKeyResult{Handle: handle, Public: pub, Command: args}, nil
}
