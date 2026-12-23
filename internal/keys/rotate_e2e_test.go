//go:build unix

package keys_test

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/keys"
	"github.com/Phuzle/ferrybox/internal/keys/sshdtest"
)

// The put-back guard over real ssh: however the removal is cut off, the old
// line comes back, unless the server was told to keep the change. Run it
// against another system with FERRYBOX_TEST_SSHD_IMAGE (see sshdtest).
func TestRotateRemoveOverSSH(t *testing.T) {
	if _, err := exec.LookPath("ssh"); err != nil {
		t.Skip("no ssh client")
	}
	gen := func(name string) (keys.Key, string) {
		g, err := keys.Generate(nil, keys.Ed25519, 0, name, nil)
		if err != nil {
			t.Fatal(err)
		}
		f := filepath.Join(t.TempDir(), name)
		if err := os.WriteFile(f, g.PEM, 0o600); err != nil {
			t.Fatal(err)
		}
		return keys.Key{Name: name, PublicKey: keys.AuthorizedLine(g.Pub, name)}, f
	}
	old, oldFile := gen("old")
	nk, newFile := gen("new")
	oldLine := `no-agent-forwarding ` + old.PublicKey
	before := "# mine\n" + oldLine + "\n" + nk.PublicKey + "\n"
	without := "# mine\n" + nk.PublicKey + "\n"

	for _, tc := range []struct {
		name string
		secs int
		// cut runs while the old line is out; its error is what the second
		// login says.
		cut  func(t *testing.T, srv *sshdtest.SSHD, pid int) error
		want error
	}{
		{"keep", 20, func(*testing.T, *sshdtest.SSHD, int) error { return nil }, nil},
		{"second login fails", 20, func(*testing.T, *sshdtest.SSHD, int) error { return errors.New("no") }, keys.ErrPutBack},
		{"ssh killed", 20, func(t *testing.T, _ *sshdtest.SSHD, pid int) error {
			return syscall.Kill(pid, syscall.SIGKILL)
		}, keys.ErrUnknownEnd},
		{"server's session killed", 20, func(t *testing.T, srv *sshdtest.SSHD, _ int) error {
			// every sshd but the listener, which is process 1
			srv.Exec(t, "sh", "-c", `for p in /proc/[0-9]*; do n=${p#/proc/}; [ "$n" = 1 ] && continue; case $(cat $p/comm 2>/dev/null) in sshd*) kill -9 $n ;; esac; done; true`)
			return nil
		}, keys.ErrUnknownEnd},
		{"connection frozen", 3, func(t *testing.T, srv *sshdtest.SSHD, pid int) error {
			syscall.Kill(pid, syscall.SIGSTOP)
			defer syscall.Kill(pid, syscall.SIGCONT)
			for range 50 {
				if strings.Contains(srv.AuthorizedKeys(t), oldLine) {
					return nil
				}
				time.Sleep(200 * time.Millisecond)
			}
			t.Error("the server did not put the line back by itself")
			return nil
		}, keys.ErrPutBack},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			srv := sshdtest.StartWith(t, sshdtest.Options{AuthorizedKeys: strings.TrimSuffix(before, "\n"), NoPenalties: true})
			known := srv.KnownHosts(t)
			args := func(file string) []string {
				return []string{"-F", "/dev/null", "-p", srv.Port, "-o", "UserKnownHostsFile=" + known, "-o", "GlobalKnownHostsFile=/dev/null",
					"-o", "BatchMode=yes", "-o", "IdentityAgent=none", "-o", "IdentitiesOnly=yes", "-i", file}
			}
			var pid atomic.Int64
			r := keys.Remote{Args: args(newFile), Started: func(p int) { pid.Store(int64(p)) }}
			res, err := r.RotateRemove(context.Background(), old, nk, "root@127.0.0.1", keys.Guard{
				Seconds: tc.secs,
				Proved:  func() bool { return true },
				Fresh: func(context.Context) error {
					if got := srv.AuthorizedKeys(t); got != without {
						t.Errorf("while waiting:\n%s", got)
					}
					return tc.cut(t, srv, int(pid.Load()))
				},
			})
			want := without
			if tc.want == nil {
				if err != nil || res != keys.Removed {
					t.Fatalf("%q, %v", res, err)
				}
			} else {
				if !errors.Is(err, tc.want) {
					t.Errorf("err %v, want %v", err, tc.want)
				}
				want = "# mine\n" + nk.PublicKey + "\n" + oldLine + "\n"
			}
			var got string
			for range 50 { // well before the server's own limit
				if got = srv.AuthorizedKeys(t); got == want {
					break
				}
				time.Sleep(100 * time.Millisecond)
			}
			if got != want {
				t.Errorf("authorized_keys\n%s\nwant\n%s", got, want)
			}
			worksOld := exec.Command("ssh", append(args(oldFile), "root@127.0.0.1", "true")...).Run() == nil
			if worksOld != (tc.want != nil) {
				t.Errorf("the old key works: %v", worksOld)
			}
			if err := exec.Command("ssh", append(args(newFile), "root@127.0.0.1", "true")...).Run(); err != nil {
				t.Errorf("the new key: %v", err)
			}
			// Nothing is left behind: no file, no waiting process.
			time.Sleep(1200 * time.Millisecond)
			if ls := srv.Exec(t, "ls", "-A", "/root/.ssh"); strings.TrimSpace(ls) != "authorized_keys" {
				t.Errorf("left in ~/.ssh: %s", ls)
			}
			if ps := srv.Exec(t, "sh", "-c", `for p in /proc/[0-9]*; do [ "$(cat $p/comm 2>/dev/null)" = sleep ] && echo $p; done; true`); ps != "" {
				t.Errorf("a sleep still runs: %s", ps)
			}
		})
	}
}
