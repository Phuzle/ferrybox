package proxy

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/remotesh"
)

// Runner runs a POSIX sh script on a host as root. Input that may hold a
// secret (a site file with a password hash) goes on stdin, never into the
// script, which other users of the host could read in the process list.
type Runner interface {
	// Run runs script on host with stdin as its input and gives what it
	// wrote to stdout (at most MaxOutput) and its exit status. An error
	// means the host did not answer, or the answer did not end: what the
	// script did is then not known.
	Run(ctx context.Context, host, script string, stdin []byte) (out string, status int, err error)
}

// MaxOutput is the most a script's output may be.
const MaxOutput = 4 << 20

// SSH runs scripts with the system ssh and the user's own configuration
// (keys.Remote), as root: directly when ssh logs in as root, else through
// sudo that asks for nothing.
type SSH struct {
	Remote keys.Remote
	// Wait is the longest a script may take; 0 is 10 minutes.
	Wait time.Duration
}

// ErrNoRoot is a login that is not root and whose sudo asks for a password.
var ErrNoRoot = errors.New("the login on this host is not root and sudo asks for a password; ferrybox needs root there (or sudo without a password)")

func (s SSH) Run(ctx context.Context, host, script string, stdin []byte) (string, int, error) {
	wait := s.Wait
	if wait <= 0 {
		wait = 10 * time.Minute
	}
	ctx, cancel := context.WithTimeout(ctx, wait)
	defer cancel()
	b := make([]byte, 9)
	rand.Read(b)
	word := "ferrybox-" + hex.EncodeToString(b)
	wrapped := "LC_ALL=C; export LC_ALL\nS=" + remotesh.Quote(script) + `
if [ "$(id -u)" = 0 ]; then sh -c "$S" ferrybox
elif sudo -n true </dev/null >/dev/null 2>&1; then sudo -n sh -c "$S" ferrybox
else printf '\n%s noroot\n' ` + word + `; exit 0
fi
printf '\n%s exit %d\n' ` + word + ` "$?"
`
	ses, err := s.Remote.Open(ctx, host, wrapped)
	if err != nil {
		return "", 0, err
	}
	defer ses.Close()
	go func() {
		ses.In.Write(stdin)
		ses.In.Close()
	}()
	out, err := io.ReadAll(io.LimitReader(ses.Out, MaxOutput+256))
	if err != nil {
		return "", 0, err
	}
	if len(out) > MaxOutput+128 {
		return "", 0, errors.New("the host's answer is too long")
	}
	text := string(out)
	if i := strings.LastIndex(text, "\n"+word+" noroot\n"); i >= 0 {
		return "", 0, ErrNoRoot
	}
	i := strings.LastIndex(text, "\n"+word+" exit ")
	if i < 0 {
		if f := ses.Failure(); f != nil {
			return "", 0, f
		}
		return "", 0, errors.New("the host's answer ended in the middle")
	}
	code, err := strconv.Atoi(strings.TrimSpace(text[i+len(word)+7:]))
	if err != nil {
		return "", 0, errors.New("the host's answer makes no sense")
	}
	return text[:i], code, nil
}

// packFiles makes a tar of files (name → content) for a script to unpack.
// Names are plain file names, checked by the caller.
func packFiles(files map[string][]byte) ([]byte, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, name := range slices.Sorted(maps.Keys(files)) {
		c := files[name]
		if strings.ContainsAny(name, "/\x00") || name == "" || name[0] == '.' && name != ".remove" {
			return nil, fmt.Errorf("proxy: bad file name %q", name)
		}
		if err := tw.WriteHeader(&tar.Header{Name: name, Mode: 0o600, Size: int64(len(c)), Typeflag: tar.TypeReg, ModTime: time.Unix(0, 0)}); err != nil {
			return nil, err
		}
		if _, err := tw.Write(c); err != nil {
			return nil, err
		}
	}
	if err := tw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
