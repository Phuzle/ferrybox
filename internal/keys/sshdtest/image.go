package sshdtest

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// The server image is Alpine with OpenSSH, and Node and sqlite3 for the pull
// tests (internal/sync/pull), made once per recipe and kept, so
// only the first run needs the network. Its tag is a hash of the recipe: edit
// baseImage or installScript and the next run makes a new image. Users, keys
// and sshd's settings are not in it; start sets those up in each container.
//
// It is made with docker run, exec and commit rather than docker build: some
// test packages set a temporary HOME, where the docker CLI may not find its
// buildx plugin, and the old builder can't be given a file it won't keep.

const (
	baseImage = "alpine:3"
	// mirror has Docker's official images too, and needs no login. Docker Hub
	// refuses pulls without one when the address (a CI runner's) had too many.
	mirror    = "public.ecr.aws/docker/library/"
	imageRepo = "ferrybox-test-sshd"
	// packageHost is where baseImage's apk repositories are.
	packageHost = "dl-cdn.alpinelinux.org"
)

// installScript makes baseImage into the server image. HOST_CA, when set, is
// one more CA (PEM) to trust for this apk call only; it does not stay in the
// image. apk still checks the TLS certificate and the packages' signatures.
const installScript = `set -e
if [ -n "$HOST_CA" ]; then
	trap 'rm -f /tmp/host-ca.pem' EXIT
	{ cat /etc/ssl/certs/ca-certificates.crt; printf '%s\n' "$HOST_CA"; } > /tmp/host-ca.pem
	export SSL_CERT_FILE=/tmp/host-ca.pem
fi
apk add --no-cache openssh-server nodejs sqlite
`

// Image is the server image's name. FERRYBOX_TEST_SSHD_IMAGE names another
// one that is already there, to run the tests against another system's sshd
// and shell (it needs OpenSSH's server; Options.User works on Alpine only).
var Image = func() string {
	if i := os.Getenv("FERRYBOX_TEST_SSHD_IMAGE"); i != "" {
		return i
	}
	sum := sha256.Sum256([]byte(baseImage + "\n" + installScript))
	return imageRepo + ":" + hex.EncodeToString(sum[:6])
}()

const (
	installTries = 3 // the network may blip
	pullTries    = 3
	pullTimeout  = time.Minute // one pull
	buildTimeout = 4 * time.Minute
)

var (
	imageMu  sync.Mutex
	imageErr error // this test binary's failed build, so later tests fail at once
)

// needImage makes the server image if it isn't there, or fails the test with
// what docker and apk said.
func needImage(t *testing.T) {
	t.Helper()
	imageMu.Lock()
	defer imageMu.Unlock()
	if imageExists() {
		return
	}
	if os.Getenv("FERRYBOX_TEST_SSHD_IMAGE") != "" {
		t.Fatalf("sshdtest: there is no image %s (FERRYBOX_TEST_SSHD_IMAGE)", Image)
	}
	if imageErr == nil {
		imageErr = makeImage(t)
	}
	if imageErr != nil {
		t.Fatalf("sshdtest: can't make the image %s: %v", Image, imageErr)
	}
}

func imageExists() bool {
	return exec.Command("docker", "image", "inspect", Image).Run() == nil
}

// makeImage builds the image, one test binary at a time: go test runs
// packages at once. Without the lock (another TMPDIR, another user) two may
// build; that is only slower, as docker commit sets the tag in one step.
func makeImage(t *testing.T) error {
	ctx, cancel := context.WithTimeout(context.Background(), buildTimeout)
	defer cancel()
	lock := filepath.Join(os.TempDir(), strings.ReplaceAll(Image, ":", "-")+".lock")
	unlock, err := lockFile(ctx, lock)
	if err != nil {
		t.Logf("sshdtest: making the image without a lock: %v", err)
	} else {
		defer unlock()
		if imageExists() { // made while we waited
			return nil
		}
	}

	began := time.Now()
	base, err := pullBase(ctx, dockerPull, 5*time.Second)
	if err != nil {
		return err
	}
	name := newName("image-")
	defer exec.Command("docker", "rm", "-f", name).Run()
	args := append([]string{"run", "-d", "--name", name}, labels(t)...)
	args = append(args, base, "sleep", "600")
	if out, err := exec.CommandContext(ctx, "docker", args...).CombinedOutput(); err != nil {
		return fmt.Errorf("docker run %s: %v\n%s", base, err, bytes.TrimSpace(out))
	}
	if err := install(ctx, t, name); err != nil {
		return err
	}
	// The container's labels would come along; say what this one is.
	out, err := exec.CommandContext(ctx, "docker", "commit",
		"--change", "LABEL dev.phuzle.ferrybox.test=sshd-image dev.phuzle.ferrybox.test.run= dev.phuzle.ferrybox.test.name=",
		name, Image).CombinedOutput()
	if err != nil {
		return fmt.Errorf("docker commit: %v\n%s", err, bytes.TrimSpace(out))
	}
	t.Logf("sshdtest: made the image %s in %s", Image, time.Since(began).Round(100*time.Millisecond))
	return nil
}

// pullBase gets baseImage from Docker Hub or else from the mirror, and returns
// the name it has here. pull does nothing for an image that is there.
func pullBase(ctx context.Context, pull func(context.Context, string) error, pause time.Duration) (string, error) {
	var errs []error
	for try := 1; ; try++ {
		for _, image := range []string{baseImage, mirror + baseImage} {
			err := pull(ctx, image)
			if err == nil {
				return image, nil
			}
			errs = append(errs, fmt.Errorf("pulling %s, try %d of %d: %w", image, try, pullTries, err))
		}
		if try == pullTries {
			return "", errors.Join(errs...)
		}
		select {
		case <-ctx.Done():
			return "", errors.Join(append(errs, ctx.Err())...)
		case <-time.After(time.Duration(try) * pause):
		}
	}
}

func dockerPull(ctx context.Context, image string) error {
	ctx, cancel := context.WithTimeout(ctx, pullTimeout)
	defer cancel()
	if exec.CommandContext(ctx, "docker", "image", "inspect", image).Run() == nil {
		return nil
	}
	if out, err := exec.CommandContext(ctx, "docker", "pull", "-q", image).CombinedOutput(); err != nil {
		return fmt.Errorf("%w\n%s", err, bytes.TrimSpace(out))
	}
	return nil
}

// install runs installScript in the container. When apk doesn't trust the
// package server's certificate, it tries again with the CA this computer
// trusts for it (see hostCA).
func install(ctx context.Context, t *testing.T, name string) error {
	var errs []error
	ca := ""
	for try := 1; try <= installTries; try++ {
		cmd := exec.CommandContext(ctx, "docker", "exec", "-e", "HOST_CA", name, "sh", "-c", installScript)
		cmd.Env = append(os.Environ(), "HOST_CA="+ca)
		out, err := cmd.CombinedOutput()
		if err == nil {
			return nil
		}
		errs = append(errs, fmt.Errorf("installing openssh-server, try %d of %d: %v\n%s", try, installTries, err, bytes.TrimSpace(out)))
		if ctx.Err() != nil {
			break
		}
		if ca == "" && certRefused(out) {
			root, subject, err := hostCA(ctx, packageHost)
			if err != nil {
				errs = append(errs, fmt.Errorf("the container doesn't trust %s's certificate, and this computer gave no CA for it: %w", packageHost, err))
				break
			}
			t.Logf("sshdtest: the container doesn't trust %s's certificate; trying with the CA this computer trusts for it: %s", packageHost, subject)
			ca = root
			continue
		}
		time.Sleep(2 * time.Second)
	}
	return errors.Join(errs...)
}

// certRefused reports whether apk's output says it didn't trust the server's
// certificate (without the package index it goes on to say "no such package").
func certRefused(out []byte) bool {
	return bytes.Contains(out, []byte("certificate not trusted")) || bytes.Contains(out, []byte("certificate verify failed"))
}

// hostCA is the root CA (PEM) that this computer itself trusts for host. On a
// network that inspects TLS (a company proxy), that is the company's CA, which
// the computer was set up to trust and containers know nothing about. The
// connection is checked in full: a CA the computer doesn't trust is an error.
func hostCA(ctx context.Context, host string) (root, subject string, err error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	conn, err := new(tls.Dialer).DialContext(ctx, "tcp", net.JoinHostPort(host, "443"))
	if err != nil {
		return "", "", err
	}
	defer conn.Close()
	chains := conn.(*tls.Conn).ConnectionState().VerifiedChains
	if len(chains) == 0 {
		return "", "", errors.New("no verified certificate chain")
	}
	ca := chains[0][len(chains[0])-1]
	return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw})), ca.Subject.String(), nil
}
