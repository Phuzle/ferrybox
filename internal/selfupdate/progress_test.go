package selfupdate

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/api"
)

var testArchive = Asset{Name: "ferrybox_1.1.0_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz", URL: "https://example.test/ferrybox.tar.gz", Size: 10 << 20}

// cacheFile is where brew would download testArchive to.
func cacheFile(t *testing.T, cache string) string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(cache, "downloads"), 0o755); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(testArchive.URL))
	return filepath.Join(cache, "downloads", hex.EncodeToString(sum[:]))
}

func write(t *testing.T, path string, n int) {
	t.Helper()
	if err := os.WriteFile(path, make([]byte, n), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestReleaseArchive(t *testing.T) {
	r := Release{Assets: []Asset{{Name: "checksums.txt"}, {Name: "ferrybox_1.1.0_linux_arm64.tar.gz", Size: 1}, {Name: "ferrybox_1.1.0_darwin_arm64.tar.gz", Size: 2}}}
	if a := r.archive("darwin", "arm64"); a.Size != 2 {
		t.Errorf("archive = %+v", a)
	}
	if a := r.archive("darwin", "amd64"); a != (Asset{}) {
		t.Errorf("no archive for this computer, got %+v", a)
	}
}

func TestProgress(t *testing.T) {
	now := time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC)
	cache := t.TempDir()
	file := cacheFile(t, cache)
	p := newProgress(now, testArchive)
	p.cache = cache
	if r := p.report(now); r.Step != api.UpdateStepFormula || !r.Cancellable {
		t.Fatalf("at the start: %+v", r)
	}
	p.start(api.UpdateStepDownload, now)
	p.sample(now)
	if r := p.report(now); r.Total != 0 || r.Cancellable {
		t.Fatalf("before brew downloads: %+v", r)
	}
	for i := 1; i <= 10; i++ {
		now = now.Add(time.Second)
		write(t, file+".incomplete", i<<18)
		p.sample(now)
	}
	r := p.report(now)
	if r.Done != 10<<18 || r.Total != testArchive.Size || r.Rate != 1<<18 || r.IdleSeconds != 0 || !r.Cancellable {
		t.Fatalf("downloading: %+v", r)
	}
	if got := ProgressText(r); got != "Downloading 2.5 of 10.0 MB (25%), 256 KB/s, about 30 s left" {
		t.Errorf("text %q", got)
	}
	// The connection dies: no speed, no guess of the time left.
	for range 40 {
		now = now.Add(time.Second)
		p.sample(now)
	}
	r = p.report(now)
	if r.Rate != 0 || r.IdleSeconds != 40 {
		t.Fatalf("stalled: %+v", r)
	}
	if got := ProgressText(r); got != "Downloading 2.5 of 10.0 MB (25%), nothing has arrived for 40 s" {
		t.Errorf("text %q", got)
	}
	// Whole: Homebrew installs, and that is not to be cut off.
	if err := os.Rename(file+".incomplete", file+"--"+testArchive.Name); err != nil {
		t.Fatal(err)
	}
	p.sample(now)
	if r := p.report(now); r.Step != api.UpdateStepInstall || r.Cancellable {
		t.Fatalf("installing: %+v", r)
	}
}

// GitHub's download server does not answer: nothing is there to read, and
// the upgrade must still say so and be cancellable.
func TestProgressNeverConnects(t *testing.T) {
	now := time.Date(2026, 12, 26, 20, 0, 0, 0, time.UTC)
	p := newProgress(now, testArchive)
	p.cache = t.TempDir()
	p.formula = filepath.Join(t.TempDir(), "ferrybox.rb")
	if err := os.WriteFile(p.formula, []byte(`url "`+testArchive.URL+`"`), 0o644); err != nil {
		t.Fatal(err)
	}
	p.start(api.UpdateStepDownload, now)
	now = now.Add(30 * time.Second)
	p.sample(now)
	r := p.report(now)
	if r.Done != 0 || r.Total != testArchive.Size || r.IdleSeconds != 30 || !r.Cancellable {
		t.Fatalf("%+v", r)
	}
	if got := ProgressText(r); got != "Connecting to GitHub, no answer for 30 s" {
		t.Errorf("text %q", got)
	}
	// Another version than the release check found: what brew does cannot be
	// seen, so it is not cut off.
	p = newProgress(now, Asset{URL: "https://example.test/other.tar.gz", Size: 1})
	p.cache, p.formula = t.TempDir(), filepath.Join(t.TempDir(), "none.rb")
	p.start(api.UpdateStepDownload, now)
	p.sample(now)
	if r := p.report(now.Add(time.Minute)); r.Cancellable || r.Total != 0 || r.IdleSeconds != 0 {
		t.Errorf("unknown download: %+v", r)
	}
}

func TestProgressUnknownSize(t *testing.T) {
	now := time.Now()
	p := newProgress(now, Asset{}) // GitHub was not reached
	p.cache = t.TempDir()
	p.start(api.UpdateStepDownload, now)
	p.sample(now)
	if got := ProgressText(p.report(now)); got != "Connecting to GitHub" {
		t.Errorf("text %q", got)
	}
}

// Only the tap is pulled; all of Homebrew is updated when that fails.
func TestRunBrewUpdatesTheTapAlone(t *testing.T) {
	for _, c := range []struct {
		name  string
		clone bool
		fails bool
		want  []string
	}{
		{"clone", true, false, []string{"git", "brew upgrade"}},
		{"pull fails", true, true, []string{"git", "brew update", "brew upgrade"}},
		{"no clone", false, false, []string{"brew update", "brew upgrade"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			tap := t.TempDir()
			if c.clone {
				os.Mkdir(filepath.Join(tap, ".git"), 0o755)
			}
			var ran, steps []string
			err := RunBrew(context.Background(), func(_ context.Context, name string, args, env []string, out io.Writer) error {
				if !slices.Contains(env, "GIT_TERMINAL_PROMPT=0") {
					t.Error("git may ask for a password")
				}
				switch {
				case args[0] == "--repository":
					io.WriteString(out, tap+"\n")
				case args[0] == "--cache":
					return errors.New("no cache")
				case name == "git":
					ran = append(ran, "git")
					if args[1] != tap || !slices.Contains(args, "--ff-only") {
						t.Errorf("git %q", args)
					}
					if c.fails {
						return errors.New("exit status 1")
					}
				default:
					ran = append(ran, filepath.Base(name)+" "+args[0])
				}
				return nil
			}, "/fake/brew", io.Discard, func(s string) { steps = append(steps, s) })
			if err != nil || !slices.Equal(ran, c.want) || !slices.Equal(steps, []string{api.UpdateStepFormula, api.UpdateStepDownload}) {
				t.Errorf("ran %q, steps %q, %v", ran, steps, err)
			}
		})
	}
}

// A stalled download can be stopped, and the upgrade started again; once
// Homebrew installs it cannot.
func TestCancelUpgrade(t *testing.T) {
	cache := t.TempDir()
	file := cacheFile(t, cache)
	finish := make(chan struct{})
	r := newRig(t, func(u *Updater) {
		u.FindBrew = func(string) string { return "/fake/brew" }
		u.RunBrew = func(ctx context.Context, _ string, args, _ []string, out io.Writer) error {
			switch args[0] {
			case "--cache":
				io.WriteString(out, cache+"\n")
			case "--repository":
				return errors.New("no such folder")
			case "upgrade":
				select {
				case <-ctx.Done():
					return ctx.Err()
				case <-finish:
				}
			}
			return nil
		}
	})
	r.u.archive = testArchive
	if err := r.u.Cancel(); !errors.Is(err, ErrNoUpgrade) {
		t.Fatalf("Cancel with no upgrade = %v", err)
	}
	job := func() *api.UpdateJob { return r.u.snapshot().Job }
	start := func() {
		t.Helper()
		if err := r.u.Upgrade(); err != nil {
			t.Fatal(err)
		}
		waitFor(t, func() bool {
			r.u.mu.Lock()
			defer r.u.mu.Unlock()
			return r.u.progress.step != api.UpdateStepFormula && r.u.progress.cache != ""
		})
	}
	write(t, file+".incomplete", 1<<20)
	start()
	waitFor(t, func() bool { p := r.u.Status().Progress; return p != nil && p.Done == 1<<20 })
	if it := r.u.Activity()[0]; !slices.Equal(it.Actions, []string{activity.Cancel}) || !strings.HasPrefix(it.Detail, "Downloading 1.0 of 10.0 MB (10%)") {
		t.Errorf("activity %+v", it)
	}
	if err := r.u.Act(context.Background(), activityUpgrade, activity.Cancel); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { return !job().Running })
	if j := job(); !j.Cancelled || j.Error != "" || j.Installed != "" {
		t.Errorf("cancelled job %+v", j)
	}
	if n := len(r.posts.titles()); n != 0 {
		t.Errorf("%d notifications for a cancelled upgrade", n)
	}

	start()
	if err := os.Rename(file+".incomplete", file+"--"+testArchive.Name); err != nil {
		t.Fatal(err)
	}
	if err := r.u.Cancel(); !errors.Is(err, ErrInstalling) {
		t.Errorf("Cancel while installing = %v", err)
	}
	close(finish)
	waitFor(t, func() bool { return !job().Running })
	if j := job(); j.Cancelled || j.Error != "" {
		t.Errorf("finished job %+v", j)
	}
}

// What brew started stops with it, even what ignores an interrupt (sh
// starts its background commands that way).
func TestRunExecGroupStopsChildren(t *testing.T) {
	old := cancelGrace
	cancelGrace = 200 * time.Millisecond
	defer func() { cancelGrace = old }()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	pidFile := filepath.Join(t.TempDir(), "pid")
	done := make(chan error, 1)
	var out bytes.Buffer
	go func() {
		done <- RunExecGroup(ctx, "/bin/sh", []string{"-c", `sleep 60 & echo $! > "$0.new"; mv "$0.new" "$0"; wait`, pidFile}, os.Environ(), &out)
	}()
	waitFor(t, func() bool { return exists(pidFile) })
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Error("no error for a stopped command")
		}
	case <-time.After(20 * time.Second):
		t.Fatal("the command did not stop")
	}
	pid, _ := os.ReadFile(pidFile)
	waitFor(t, func() bool { // gone, or not yet reaped by init
		b, err := exec.Command("ps", "-o", "stat=", "-p", strings.TrimSpace(string(pid))).Output()
		return err != nil || strings.HasPrefix(strings.TrimSpace(string(b)), "Z")
	})
}
