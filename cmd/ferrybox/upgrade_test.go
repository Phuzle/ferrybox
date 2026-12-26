package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/selfupdate"
)

// fakeBrew makes <dir>/Cellar/ferrybox/{1.0.0,1.1.0}/bin/ferrybox and the
// opt link to 1.0.0, and returns a function that moves it to 1.1.0.
func fakeBrew(t *testing.T) (opt string, upgrade func()) {
	t.Helper()
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	for _, v := range []string{"1.0.0", "1.1.0"} {
		bin := filepath.Join(dir, "Cellar", "ferrybox", v, "bin")
		os.MkdirAll(bin, 0o755)
		os.WriteFile(filepath.Join(bin, "ferrybox"), []byte("#!/bin/sh\n"), 0o755)
	}
	os.MkdirAll(filepath.Join(dir, "opt"), 0o755)
	link := func(v string) {
		tmp := filepath.Join(dir, "opt", "ferrybox.new")
		os.Symlink(filepath.Join("..", "Cellar", "ferrybox", v), tmp)
		os.Rename(tmp, filepath.Join(dir, "opt", "ferrybox"))
	}
	link("1.0.0")
	return filepath.Join(dir, "opt", "ferrybox", "bin", "ferrybox"), func() { link("1.1.0") }
}

func releaseServer(t *testing.T, tag string) *httptest.Server {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]string{"tag_name": tag, "html_url": "https://example.test/" + tag})
	}))
	t.Cleanup(srv.Close)
	return srv
}

func asRelease(t *testing.T) {
	old := upgradeRelease
	upgradeRelease = func() bool { return true }
	t.Cleanup(func() { upgradeRelease = old })
}

func TestUpgradeDevBuild(t *testing.T) {
	code, _, errOut := runCLI("upgrade", "-workspace", shortTempDir(t))
	if code != exitError || !strings.Contains(errOut, "development build") {
		t.Errorf("code %d, stderr %q", code, errOut)
	}
}

func TestUpgradeThroughDaemon(t *testing.T) {
	asRelease(t)
	opt, moveOpt := fakeBrew(t)
	srv := releaseServer(t, "v1.1.0")
	var ran []string
	restarts := make(chan struct{}, 1)
	u := &selfupdate.Updater{
		Version: "1.0.0", Enabled: true, Managed: true, Argv0: opt,
		Restart:    func() { restarts <- struct{}{} },
		Executable: func() (string, error) { return opt, nil },
		BinaryVersion: func(_ context.Context, p string) (string, error) {
			return filepath.Base(filepath.Dir(filepath.Dir(p))), nil
		},
		Checker:  &selfupdate.Checker{URL: srv.URL},
		FindBrew: func(string) string { return "/fake/brew" },
		RunBrew: func(_ context.Context, name string, args, env []string, out io.Writer) error {
			if strings.HasPrefix(args[0], "--") {
				return errors.New("no such folder")
			}
			ran = append(ran, strings.Join(args, " "))
			io.WriteString(out, "==> "+args[0]+" done\n")
			if args[0] == "upgrade" {
				moveOpt()
			}
			return nil
		},
		Interval: time.Hour, CheckDelay: time.Hour,
	}
	dir := shortTempDir(t)
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: daemon.Workspace{Dir: dir}, HTTPAddr: "127.0.0.1:0",
		Version: "1.0.0", Services: []daemon.Service{u}, Update: u.Status})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	oldPoll := upgradePoll
	upgradePoll = 10 * time.Millisecond
	t.Cleanup(func() { upgradePoll = oldPoll })

	code, out, errOut := runCLI("upgrade", "--check", "-workspace", dir)
	if code != exitOK || !strings.Contains(out, "latest     v1.1.0") || !strings.Contains(out, "v1.1.0 available (run: ") || !strings.Contains(out, " upgrade)") {
		t.Fatalf("--check: code %d, stdout %q, stderr %q", code, out, errOut)
	}
	if len(ran) != 0 {
		t.Fatal("--check ran brew")
	}

	code, out, errOut = runCLI("upgrade", "-y", "-workspace", dir)
	if code != exitOK {
		t.Fatalf("code %d, stdout %q, stderr %q", code, out, errOut)
	}
	for _, want := range []string{"pull --ff-only", "brew upgrade phuzle/tap/ferrybox", "Saved tunnels", "Keychain",
		"$ brew upgrade phuzle/tap/ferrybox", "==> upgrade done", "Installed 1.1.0"} {
		if !strings.Contains(out, want) {
			t.Errorf("stdout missing %q:\n%s", want, out)
		}
	}
	if strings.Join(ran, ";") != "update --quiet;upgrade phuzle/tap/ferrybox" {
		t.Errorf("brew ran %q", ran)
	}
	select {
	case <-restarts:
	case <-time.After(5 * time.Second):
		t.Fatal("the daemon did not restart after the upgrade")
	}
	// ferrybox status shows the update line.
	code, out, _ = runCLI("status", "-workspace", dir)
	if code != exitOK || !strings.Contains(out, "  update     ") {
		t.Errorf("status: code %d\n%s", code, out)
	}
}

func TestUpgradeNoDaemon(t *testing.T) {
	asRelease(t)
	srv := releaseServer(t, "v9.0.0")
	oldC, oldE := upgradeChecker, upgradeExecutable
	upgradeChecker = func() *selfupdate.Checker { return &selfupdate.Checker{URL: srv.URL} }
	upgradeExecutable = func() (string, error) { return "/usr/local/libexec/ferrybox", nil } // not Homebrew's
	t.Cleanup(func() { upgradeChecker, upgradeExecutable = oldC, oldE })
	oldVersion := version
	version = "1.0.0"
	t.Cleanup(func() { version = oldVersion })

	dir := shortTempDir(t)
	code, out, _ := runCLI("upgrade", "--check", "-workspace", dir)
	if code != exitOK || !strings.Contains(out, "daemon     not running") || !strings.Contains(out, "v9.0.0 available") {
		t.Errorf("--check: code %d\n%s", code, out)
	}
	code, out, _ = runCLI("upgrade", "-y", "-workspace", dir)
	if code != exitOK || !strings.Contains(out, "not installed with Homebrew") || !strings.Contains(out, "https://example.test/v9.0.0") {
		t.Errorf("upgrade: code %d\n%s", code, out)
	}
}
