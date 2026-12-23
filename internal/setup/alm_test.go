package setup

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// fakeAlm is testdata/fake-alm.sh, run for real as a program, with links
// (host source target per line).
func fakeAlm(t *testing.T, links ...string) (Alm, string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("FAKE_ALM", dir)
	if err := os.WriteFile(filepath.Join(dir, "links"), []byte(strings.Join(append(links, ""), "\n")), 0o600); err != nil {
		t.Fatal(err)
	}
	path, err := filepath.Abs("testdata/fake-alm.sh")
	if err != nil {
		t.Fatal(err)
	}
	return Alm{Path: path, Run: ExecRunner{}}, dir
}

func read(t *testing.T, dir, name string) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(dir, name))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

const almHost = "ferrybox.localhost"

func TestAlmLinkAndUnlink(t *testing.T) {
	ctx := context.Background()
	alm, dir := fakeAlm(t, "app.test port 5173")
	u, made, err := alm.Link(ctx, 7319, almHost)
	if err != nil || !made || u != "https://ferrybox.localhost" {
		t.Fatalf("Link: %q %v %v", u, made, err)
	}
	// Looked first, then linked, each argument on its own.
	calls := strings.Split(strings.TrimSpace(read(t, dir, "calls")), "\n")
	if len(calls) != 3 || calls[0] != "<proxy><ls><--json>" || calls[1] != "<proxy><--source=port><:7319><ferrybox.localhost>" {
		t.Errorf("calls %q", calls)
	}
	// Again: the same link is kept, and alm is only asked.
	os.Remove(filepath.Join(dir, "calls"))
	if u, made, err := alm.Link(ctx, 7319, almHost); err != nil || made || u != "https://ferrybox.localhost" {
		t.Errorf("Link again: %q %v %v", u, made, err)
	}
	if got := read(t, dir, "calls"); got != "<proxy><ls><--json>\n" {
		t.Errorf("calls %q", got)
	}
	if removed, err := alm.Unlink(ctx, 7319, almHost); err != nil || !removed {
		t.Errorf("Unlink: %v %v", removed, err)
	}
	if got := read(t, dir, "links"); got != "app.test port 5173\n" {
		t.Errorf("links after Unlink: %q", got)
	}
	if removed, err := alm.Unlink(ctx, 7319, almHost); err != nil || removed {
		t.Errorf("Unlink again: %v %v", removed, err)
	}
}

func TestAlmNeverReplacesALink(t *testing.T) {
	for _, link := range []string{"ferrybox.localhost serve other", "ferrybox.localhost port 5173", "ferrybox.localhost docker 7319"} {
		alm, dir := fakeAlm(t, link)
		if _, _, err := alm.Link(context.Background(), 7319, almHost); !errors.Is(err, ErrLinkTaken) {
			t.Errorf("%s: Link: %v", link, err)
		}
		if _, err := alm.Unlink(context.Background(), 7319, almHost); !errors.Is(err, ErrLinkTaken) {
			t.Errorf("%s: Unlink: %v", link, err)
		}
		if got := read(t, dir, "links"); got != link+"\n" {
			t.Errorf("links changed: %q", got)
		}
		if got := read(t, dir, "calls"); strings.Contains(got, "source") || strings.Contains(got, "<rm>") {
			t.Errorf("%s: calls %q", link, got)
		}
	}
}

// Links that share the name and port but behave differently are not ours.
func TestAlmLinkServes(t *testing.T) {
	ours := AlmLink{Source: "port", Target: "7319"}
	if !ours.serves(7319) || ours.serves(7320) {
		t.Error("the plain link")
	}
	for _, l := range []AlmLink{{Source: "port", Target: "7319", HTTP: true}, {Source: "port", Target: "7319", HostHeader: "target"}} {
		if l.serves(7319) {
			t.Errorf("%+v counts as ours", l)
		}
	}
}

func TestAlmFailures(t *testing.T) {
	ctx := context.Background()
	// Linking fails after alm saved the link: it goes again.
	alm, dir := fakeAlm(t, "app.test port 5173")
	os.WriteFile(filepath.Join(dir, "fail"), nil, 0o600)
	if _, made, err := alm.Link(ctx, 7319, almHost); err == nil || made || !strings.Contains(err.Error(), "couldn't trust the certificate") {
		t.Errorf("failing alm: made %v, %v", made, err)
	}
	if got := read(t, dir, "links"); got != "app.test port 5173\n" {
		t.Errorf("links after a failure: %q", got)
	}
	// An answer ferrybox cannot read is not "no link".
	alm, dir = fakeAlm(t)
	os.WriteFile(filepath.Join(dir, "garbage"), nil, 0o600)
	if _, _, err := alm.Link(ctx, 7319, almHost); err == nil {
		t.Error("linked without reading alm's links")
	}
	if got := read(t, dir, "calls"); got != "<proxy><ls><--json>\n" {
		t.Errorf("calls %q", got)
	}
}
