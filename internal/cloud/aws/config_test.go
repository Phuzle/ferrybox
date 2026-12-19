package aws

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
)

// fakeHome is a temp home with the testdata files as ~/.aws/config and
// ~/.aws/credentials.
func fakeHome(t *testing.T) Paths {
	t.Helper()
	t.Setenv(ConfigFileEnv, "")
	t.Setenv(CredentialsFileEnv, "")
	home := t.TempDir()
	p := Paths{Home: home}
	os.Mkdir(filepath.Join(home, ".aws"), 0o700)
	for src, dst := range map[string]string{"config.in": p.ConfigPath(), "credentials.in": p.CredentialsPath()} {
		data, err := os.ReadFile(filepath.Join("testdata", src))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(dst, withMarker(data), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return p
}

func TestDefaultPaths(t *testing.T) {
	t.Setenv("HOME", "/h")
	t.Setenv(ConfigFileEnv, "~/elsewhere/cfg")
	t.Setenv(CredentialsFileEnv, "")
	p, err := DefaultPaths()
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && (p.ConfigPath() != filepath.Join("/h", "elsewhere", "cfg") || p.CredentialsPath() != filepath.Join("/h", ".aws", "credentials")) {
		t.Errorf("paths: %s %s", p.ConfigPath(), p.CredentialsPath())
	}
}

func TestProfiles(t *testing.T) {
	c, err := Load(fakeHome(t))
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, p := range c.Profiles() {
		got = append(got, p.Name+"/"+p.Kind+"/"+string(p.Owner)+"/"+p.Region)
	}
	want := []string{"default/keys/yours/eu-west-1", "dev/sso/yours/us-east-1", "ops/role/yours/ap-south-1", "old/other/ferrybox/us-west-2", "legacy/keys/yours/"}
	if !slices.Equal(got, want) {
		t.Errorf("profiles:\n%q\nwant\n%q", got, want)
	}
	dev, ok := c.Profile("dev")
	if !ok || dev.SSOSession != "corp" || dev.AccountID != "111111111111" || dev.RoleName != "Developer" {
		t.Errorf("dev: %+v", dev)
	}
	legacy, _ := c.Profile("legacy")
	for _, st := range legacy.Settings() {
		if strings.Contains(st.Value, "fake-token") || strings.Contains(st.Value, "also-fake") {
			t.Errorf("secret shown: %+v", st)
		}
	}
	if _, ok := c.Profile("nope"); ok {
		t.Error("missing profile found")
	}

	// No files at all: empty, not an error.
	empty, err := Load(Paths{Home: t.TempDir()})
	if err != nil || len(empty.Profiles()) != 0 || !empty.Config.Empty() {
		t.Errorf("no files: %v %v", err, empty.Profiles())
	}
}

func TestSave(t *testing.T) {
	p := fakeHome(t)
	c, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	before, _ := os.ReadFile(p.ConfigPath())
	f := c.Config.Clone()
	f.Set("profile dev", "region", "eu-central-1")
	now := time.Date(2026, 12, 18, 10, 0, 0, 0, time.UTC)
	backup, err := c.Save(f, now)
	if err != nil {
		t.Fatal(err)
	}
	if backup != filepath.Join(p.BackupDir(), "config-20261218T100000Z") {
		t.Errorf("backup %s", backup)
	}
	if b, _ := os.ReadFile(backup); string(b) != string(before) {
		t.Error("backup is not the old file")
	}
	after, _ := os.ReadFile(p.ConfigPath())
	if string(after) != string(f.Bytes()) {
		t.Error("file is not the edited text")
	}
	if runtime.GOOS != "windows" {
		for path, want := range map[string]os.FileMode{p.ConfigPath(): 0o600, backup: 0o600, p.BackupDir(): 0o700, p.FerryboxDir(): 0o700} {
			if fi, err := os.Stat(path); err != nil || fi.Mode().Perm() != want {
				t.Errorf("%s: %v %v, want %v", path, err, fi.Mode().Perm(), want)
			}
		}
	}
	if dev, _ := c.Profile("dev"); dev.Region != "eu-central-1" {
		t.Errorf("not reloaded: %+v", dev)
	}

	// The same second again: a second backup name.
	f = c.Config.Clone()
	f.Set("profile dev", "region", "eu-west-3")
	if b2, err := c.Save(f, now); err != nil || b2 != backup+"-2" {
		t.Errorf("second backup %s %v", b2, err)
	}

	// Edited meanwhile: nothing written.
	f = c.Config.Clone()
	f.Set("default", "region", "x")
	os.WriteFile(p.ConfigPath(), []byte("# someone else\n"), 0o600)
	if _, err := c.Save(f, now); !errors.Is(err, ErrChanged) {
		t.Errorf("edited meanwhile: %v", err)
	}
	if b, _ := os.ReadFile(p.ConfigPath()); string(b) != "# someone else\n" {
		t.Error("overwrote the user's edit")
	}

	// A file Save was not given by c.
	if _, err := c.Save(Parse("/elsewhere", ConfigKind, nil), now); err == nil {
		t.Error("saved a foreign file")
	}
}

func TestSaveNewFileAndSymlink(t *testing.T) {
	home := t.TempDir()
	p := Paths{Home: home}
	c, _ := Load(p)
	f := c.Credentials.Clone()
	f.Set(f.ProfileHeader("ci"), "aws_access_key_id", "fake")
	backup, err := c.Save(f, time.Now())
	if err != nil || backup != "" {
		t.Fatalf("new file: %q %v", backup, err)
	}
	if fi, err := os.Stat(filepath.Join(home, ".aws")); err != nil || runtime.GOOS != "windows" && fi.Mode().Perm() != 0o700 {
		t.Errorf("~/.aws: %v", err)
	}
	if runtime.GOOS == "windows" {
		return
	}

	// A dotfiles symlink stays a link; its target is written.
	dots := filepath.Join(home, "dotfiles-config")
	os.WriteFile(dots, []byte("[default]\nregion = a\n"), 0o644)
	os.Symlink(dots, p.ConfigPath())
	c, _ = Load(p)
	f = c.Config.Clone()
	f.Set("default", "region", "b")
	if _, err := c.Save(f, time.Now()); err != nil {
		t.Fatal(err)
	}
	if li, _ := os.Lstat(p.ConfigPath()); li.Mode()&os.ModeSymlink == 0 {
		t.Error("symlink replaced")
	}
	if b, _ := os.ReadFile(dots); string(b) != "[default]\nregion = b\n" {
		t.Errorf("target: %q", b)
	}
}

func TestDiffHidesSecrets(t *testing.T) {
	p := fakeHome(t)
	c, _ := Load(p)
	f := c.Credentials.Clone()
	f.Set("legacy", "aws_secret_access_key", "new-fake-secret")
	d := Diff(c.Credentials, f)
	if strings.Contains(d, "also-fake") || strings.Contains(d, "new-fake-secret") || !strings.Contains(d, "aws_secret_access_key = "+Hidden) {
		t.Errorf("diff:\n%s", d)
	}
}

func TestReadRefusesOddFiles(t *testing.T) {
	p := Paths{Home: t.TempDir()}
	os.MkdirAll(p.ConfigPath(), 0o700) // a folder where the file should be
	if _, err := Load(p); err == nil {
		t.Error("folder read as config")
	}
	os.Remove(p.ConfigPath())
	os.WriteFile(p.ConfigPath(), make([]byte, maxFileSize+1), 0o600)
	if _, err := Load(p); err == nil {
		t.Error("huge file read")
	}
}

type fakeHost struct{}

func (fakeHost) Workspace() daemon.Workspace { return daemon.Workspace{} }
func (fakeHost) DB() *db.DB                  { return nil }
func (fakeHost) Logger() *slog.Logger        { return slog.New(slog.NewTextHandler(io.Discard, nil)) }

func TestWatcher(t *testing.T) {
	p := fakeHome(t)
	changed := make(chan *Config, 10)
	w := &Watcher{Paths: p, Interval: 10 * time.Millisecond, OnChange: func(c *Config) { changed <- c }}
	stop, err := w.Start(context.Background(), fakeHost{})
	if err != nil {
		t.Fatal(err)
	}
	defer stop(context.Background())
	c, err := w.Config()
	if err != nil || len(c.Profiles()) != 5 {
		t.Fatalf("first read: %v", err)
	}
	<-changed
	// An edit (bigger, so the size changes even within one mtime tick).
	os.WriteFile(p.ConfigPath(), []byte("[profile only]\nregion = x\n"), 0o600)
	select {
	case c := <-changed:
		if _, ok := c.Profile("only"); !ok {
			t.Errorf("reloaded: %v", c.Profiles())
		}
	case <-time.After(5 * time.Second):
		t.Fatal("edit not noticed")
	}
	if c, _ := w.Config(); c == nil {
		t.Error("Config nil")
	}
}
