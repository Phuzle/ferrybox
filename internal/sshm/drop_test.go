package sshm

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/remotesh"
)

func TestValidDropFolder(t *testing.T) {
	for _, ok := range []string{"~", "~/uploads", "~/a/b-c_d.e@f+g/", "/srv/drop", "uploads", "a/b"} {
		if err := ValidDropFolder(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", "~user/x", "a b", "$HOME/x", "`x`", "a;b", "~/../etc", "/srv/..", "-rf", "a\nb", "x:y", "~/a'b", "*"} {
		if ValidDropFolder(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestDropArgs(t *testing.T) {
	dir := t.TempDir()
	f1 := filepath.Join(dir, "report: final.pdf")
	os.WriteFile(f1, []byte("x"), 0o600)
	sub := filepath.Join(dir, "photos")
	os.Mkdir(sub, 0o700)
	t.Chdir(dir)

	d := Drop{Host: "web", Files: []string{"report: final.pdf"}}
	args, err := d.SCPArgs()
	if err != nil {
		t.Fatal(err)
	}
	// Relative names become absolute, so "report: final.pdf" is never
	// read as host "report"; ~/uploads is relative to home on the host.
	if want := []string{"--", f1, "web:uploads/"}; !slices.Equal(args, want) {
		t.Errorf("SCPArgs %q, want %q", args, want)
	}
	if d.Where() != "web:~/uploads" {
		t.Errorf("Where %s", d.Where())
	}
	mk, err := d.MkdirArgs()
	if err != nil {
		t.Fatal(err)
	}
	if len(mk) != 5 || mk[3] != "web" || mk[2] != "--" {
		t.Fatalf("MkdirArgs %q", mk)
	}
	enc := mk[4][strings.LastIndex(mk[4], " ")+1:]
	if script, err := remotesh.Decode(enc); err != nil || script != "mkdir -p -- uploads\n" {
		t.Errorf("mkdir script %q %v", script, err)
	}

	for _, c := range []struct {
		d    Drop
		want []string
	}{
		{Drop{Host: "web", Folder: "/srv/in", Files: []string{f1, "photos"}}, []string{"-r", "--", f1, sub, "web:/srv/in/"}},
		{Drop{Host: "web", Folder: "~", Files: []string{f1}}, []string{"--", f1, "web:./"}},
		{Drop{Host: "me@fe80::1", Folder: "~/in/", Files: []string{f1}}, []string{"--", f1, "me@[fe80::1]:in/"}},
		{Drop{Host: "::1", Files: []string{f1}}, []string{"--", f1, "[::1]:uploads/"}},
	} {
		if got, err := c.d.SCPArgs(); err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%+v: %q %v, want %q", c.d, got, err, c.want)
		}
	}
	for _, bad := range []Drop{
		{Host: "web"},
		{Host: "-oProxyCommand=x", Files: []string{f1}},
		{Host: "web", Folder: "a b", Files: []string{f1}},
		{Host: "web", Files: []string{"missing"}},
		{Host: "web", Files: []string{"/dev/null"}},
	} {
		if _, err := bad.SCPArgs(); err == nil {
			t.Errorf("%+v accepted", bad)
		}
	}
}

func TestDropFolderStore(t *testing.T) {
	ctx := context.Background()
	r := db.NewRegistry()
	RegisterDropMigrations(r)
	d, err := db.OpenFile(ctx, filepath.Join(t.TempDir(), "m.db"), r)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	if f, _ := DropFolder(ctx, d.DB, "web"); f != DefaultDropFolder {
		t.Errorf("default %q", f)
	}
	if err := SetDropFolder(ctx, d.DB, "web", "/srv/in"); err != nil {
		t.Fatal(err)
	}
	SetDropFolder(ctx, d.DB, "web", "~/x")
	if f, _ := DropFolder(ctx, d.DB, "web"); f != "~/x" {
		t.Errorf("saved %q", f)
	}
	if SetDropFolder(ctx, d.DB, "web", "a b") == nil || SetDropFolder(ctx, d.DB, "-x", "~/x") == nil {
		t.Error("bad folder or host accepted")
	}
	SetDropFolder(ctx, d.DB, "web", "")
	if f, _ := DropFolder(ctx, d.DB, "web"); f != DefaultDropFolder {
		t.Errorf("after reset %q", f)
	}
}
