package setup

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestSelfPathResolvesLinks(t *testing.T) {
	eval := func(p string) (string, error) {
		if p == "/usr/local/bin/fbx" {
			return "/usr/local/Cellar/ferrybox/1.2.0/bin/ferrybox", nil
		}
		return p, nil
	}
	exists := func(p string) bool { return p == "/usr/local/opt/ferrybox/bin/ferrybox" }
	paths := Paths{Eval: eval, Exists: exists}
	for in, want := range map[string]string{
		"/usr/local/bin/fbx":           "/usr/local/opt/ferrybox/bin/ferrybox", // fbx link, then off the Cellar
		"/opt/fb/ferrybox":             "/opt/fb/ferrybox",
		"/usr/local/bin/ferrybox-gone": "/usr/local/bin/ferrybox-gone",
	} {
		if got := selfPath(in, paths); got != want {
			t.Errorf("selfPath(%s) = %s, want %s", in, got, want)
		}
	}
	// A path that cannot be resolved is kept as it is.
	fail := func(string) (string, error) { return "", errors.New("no") }
	if got := selfPath("/x/ferrybox", Paths{Eval: fail, Exists: exists}); got != "/x/ferrybox" {
		t.Errorf("selfPath with a failing eval = %s", got)
	}
}

func TestPlanShortLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlinks")
	}
	notFound := func(string) (string, error) { return "", errors.New("not found") }
	newBin := func(t *testing.T) string {
		dir := t.TempDir()
		bin := filepath.Join(dir, "ferrybox")
		if err := os.WriteFile(bin, []byte("#!/bin/sh\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		return bin
	}

	t.Run("creates a relative link", func(t *testing.T) {
		bin := newBin(t)
		l, err := PlanShortLink(bin, notFound)
		if err != nil || l.Done || l.Taken != "" {
			t.Fatalf("plan = %+v, %v", l, err)
		}
		if err := l.Create(); err != nil {
			t.Fatal(err)
		}
		if got, _ := os.Readlink(filepath.Join(filepath.Dir(bin), "fbx")); got != "ferrybox" {
			t.Fatalf("link target = %q, want ferrybox", got)
		}
		again, err := PlanShortLink(bin, notFound)
		if err != nil || !again.Done {
			t.Fatalf("second plan = %+v, %v; want Done", again, err)
		}
	})

	t.Run("never replaces a file", func(t *testing.T) {
		bin := newBin(t)
		other := filepath.Join(filepath.Dir(bin), "fbx")
		if err := os.WriteFile(other, []byte("mine"), 0o755); err != nil {
			t.Fatal(err)
		}
		l, err := PlanShortLink(bin, notFound)
		if err != nil || l.Taken == "" {
			t.Fatalf("plan = %+v, %v; want Taken", l, err)
		}
		if err := l.Create(); err != nil {
			t.Fatal(err)
		}
		if b, _ := os.ReadFile(other); string(b) != "mine" {
			t.Fatalf("fbx was changed: %q", b)
		}
	})

	t.Run("skips when another fbx is on PATH", func(t *testing.T) {
		bin := newBin(t)
		elsewhere := newBin(t)
		l, err := PlanShortLink(bin, func(string) (string, error) { return elsewhere, nil })
		if err != nil || l.Taken == "" {
			t.Fatalf("plan = %+v, %v; want Taken", l, err)
		}
		if err := l.Create(); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Lstat(l.Path); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("a link was made: %v", err)
		}
	})

	t.Run("done when fbx on PATH is this ferrybox", func(t *testing.T) {
		bin := newBin(t)
		link := filepath.Join(t.TempDir(), "fbx")
		if err := os.Symlink(bin, link); err != nil {
			t.Fatal(err)
		}
		l, err := PlanShortLink(bin, func(string) (string, error) { return link, nil })
		if err != nil || !l.Done {
			t.Fatalf("plan = %+v, %v; want Done", l, err)
		}
	})

	if _, err := PlanShortLink("ferrybox", notFound); err == nil {
		t.Error("a relative binary path was accepted")
	}
}
