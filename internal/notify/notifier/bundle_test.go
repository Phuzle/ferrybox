package notifier

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/xml"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
)

func TestNames(t *testing.T) {
	for _, c := range []struct{ ns, name, id string }{
		{"ferrybox", "ferrybox", "dev.phuzle.ferrybox.notifier"},
		{"ferrybox-dev", "ferrybox (dev)", "dev.phuzle.ferrybox-dev.notifier"},
		{"ferrybox-a-b", "ferrybox (a-b)", "dev.phuzle.ferrybox-a-b.notifier"},
	} {
		b := For("/Users/u/"+c.ns, c.ns, "v0.1.1", "http://127.0.0.1:7319")
		if b.Name() != c.name || b.ID() != c.id {
			t.Errorf("%s: name %q, id %q", c.ns, b.Name(), b.ID())
		}
		if want := "/Users/u/" + c.ns + "/Notifier/" + c.name + ".app"; b.Path() != want {
			t.Errorf("%s: path %q, want %q", c.ns, b.Path(), want)
		}
		if want := b.Path() + "/Contents/MacOS/ferrybox"; b.Executable() != want {
			t.Errorf("%s: executable %q", c.ns, b.Executable())
		}
		if !InBundle(b.Executable()) {
			t.Errorf("%s: InBundle(%q) = false", c.ns, b.Executable())
		}
	}
}

func TestInBundle(t *testing.T) {
	for _, p := range []string{
		"/opt/homebrew/bin/ferrybox",
		"/opt/homebrew/Cellar/ferrybox/0.1.1/bin/ferrybox",
		"/Applications/ferrybox.app/Contents/MacOS/ferrybox", // not in a Notifier folder
		"/Users/u/ferrybox/Notifier/ferrybox.app/Contents/MacOS/fbx",
		"/Users/u/ferrybox/Notifier/ferrybox/Contents/MacOS/ferrybox",
		"/Users/u/ferrybox/Notifier/ferrybox.app/Contents/Resources/ferrybox",
		"ferrybox",
	} {
		if InBundle(p) {
			t.Errorf("InBundle(%q) = true", p)
		}
	}
}

// plistDict reads a flat <dict> of strings and booleans.
func plistDict(t *testing.T, data []byte) map[string]string {
	t.Helper()
	d := xml.NewDecoder(bytes.NewReader(data))
	d.Strict = true
	got := map[string]string{}
	var key, text string
	inDict := false
	for {
		tok, err := d.Token()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("Info.plist is not XML: %v\n%s", err, data)
		}
		switch tok := tok.(type) {
		case xml.StartElement:
			text = ""
			switch tok.Name.Local {
			case "dict":
				inDict = true
			case "true", "false":
				got[key] = tok.Name.Local
			}
		case xml.CharData:
			text += string(tok)
		case xml.EndElement:
			switch tok.Name.Local {
			case "key":
				key = text
			case "string":
				if inDict {
					got[key] = text
				}
			}
		}
	}
	return got
}

func TestInfoPlist(t *testing.T) {
	b := For("/w", "ferrybox-dev", "v0.1.1-snapshot", "http://127.0.0.1:7419/?a=1&b=<2>")
	got := plistDict(t, b.InfoPlist())
	want := map[string]string{
		"CFBundleDevelopmentRegion":     "en",
		"CFBundleDisplayName":           "ferrybox (dev)",
		"CFBundleName":                  "ferrybox (dev)",
		"CFBundleExecutable":            "ferrybox",
		"CFBundleIconFile":              "ferrybox.icns",
		"CFBundleIdentifier":            "dev.phuzle.ferrybox-dev.notifier",
		"CFBundleInfoDictionaryVersion": "6.0",
		"CFBundlePackageType":           "APPL",
		"CFBundleShortVersionString":    "0.1.1",
		"CFBundleVersion":               "0.1.1",
		"LSMinimumSystemVersion":        "11.0",
		"LSUIElement":                   "true",
		"NSHighResolutionCapable":       "true",
		"NSAppleEventsUsageDescription": "ferrybox shows the dashboard in the tab you already have open, instead of opening one more.",
		"FerryboxDashboardURL":          "http://127.0.0.1:7419/?a=1&b=<2>",
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
	if len(got) != len(want) {
		t.Errorf("Info.plist has %d keys, want %d: %v", len(got), len(want), got)
	}
}

func TestPlistVersion(t *testing.T) {
	for in, want := range map[string]string{
		"v0.1.1": "0.1.1", "0.1.1": "0.1.1", "0.1.2-snapshot": "0.1.2", "0.2.0-rc.1": "0.2.0", "dev": "0", "": "0", "1.": "1",
	} {
		if got := plistVersion(in); got != want {
			t.Errorf("plistVersion(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIcon(t *testing.T) {
	if len(Icon) < 8 || string(Icon[:4]) != "icns" {
		t.Fatalf("ferrybox.icns is not an icns file")
	}
	if n := binary.BigEndian.Uint32(Icon[4:8]); int(n) != len(Icon) {
		t.Errorf("icns says %d bytes, has %d", n, len(Icon))
	}
}

// fakeTools records codesign, lsregister and open runs.
type fakeTools struct {
	mu        sync.Mutex
	calls     [][]string
	failSign  bool
	signedApp string // what the .app looked like when signed: its Info.plist
}

func (f *fakeTools) run(_ context.Context, name string, args ...string) ([]byte, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, append([]string{name}, args...))
	if name == "codesign" {
		if f.failSign {
			return []byte("codesign broke"), errors.New("exit status 1")
		}
		app := args[len(args)-1]
		data, err := os.ReadFile(filepath.Join(app, "Contents", "Info.plist"))
		if err != nil {
			return nil, err
		}
		f.signedApp = string(data)
	}
	return nil, nil
}

func (f *fakeTools) names() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var n []string
	for _, c := range f.calls {
		n = append(n, filepath.Base(c[0]))
	}
	return n
}

func (f *fakeTools) reset() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
}

func writeBinary(t *testing.T, dir, content string) string {
	t.Helper()
	p := filepath.Join(dir, "ferrybox-bin")
	if err := os.WriteFile(p, []byte(content), 0o755); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestInstall(t *testing.T) {
	ws := t.TempDir()
	bin := writeBinary(t, t.TempDir(), "binary one")
	b := For(ws, "ferrybox-dev", "0.1.1", "http://127.0.0.1:7419")
	tools := &fakeTools{}
	ctx := context.Background()

	wrote, err := b.Install(ctx, bin, tools.run)
	if err != nil || !wrote {
		t.Fatalf("Install = %v, %v", wrote, err)
	}
	// Layout.
	exe, err := os.ReadFile(b.Executable())
	if err != nil || string(exe) != "binary one" {
		t.Errorf("executable = %q, %v", exe, err)
	}
	if fi, err := os.Lstat(b.Executable()); err != nil || !fi.Mode().IsRegular() || fi.Mode().Perm()&0o700 != 0o700 {
		t.Errorf("executable is not a program of its own (a copy, not a link): %v, %v", fi.Mode(), err)
	}
	for name, want := range b.Files() {
		if got, err := os.ReadFile(filepath.Join(b.Path(), filepath.FromSlash(name))); err != nil || !bytes.Equal(got, want) {
			t.Errorf("%s differs: %v", name, err)
		}
	}
	if fi, err := os.Stat(b.Dir); err != nil || fi.Mode().Perm() != 0o700 {
		t.Errorf("Notifier folder mode = %v, %v", fi.Mode(), err)
	}
	entries, _ := os.ReadDir(b.Dir)
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	if want := []string{".stamp", "ferrybox (dev).app"}; !slices.Equal(names, want) {
		t.Errorf("Notifier folder = %q, want %q (no leftovers)", names, want)
	}
	// Signed before it was swapped in, then registered where it lives.
	if got := tools.names(); !slices.Equal(got, []string{"codesign", "lsregister"}) {
		t.Fatalf("tools = %q", got)
	}
	sign := tools.calls[0]
	if !slices.Equal(sign[1:5], []string{"--force", "--deep", "--sign", "-"}) || !strings.HasSuffix(sign[5], "/ferrybox (dev).app") || sign[5] == b.Path() {
		t.Errorf("codesign = %q", sign)
	}
	if tools.signedApp != string(b.InfoPlist()) {
		t.Errorf("signed a different Info.plist")
	}
	if reg := tools.calls[1]; !slices.Equal(reg[1:], []string{"-f", b.Path()}) {
		t.Errorf("lsregister = %q", reg)
	}

	// Nothing changed: left alone.
	tools.reset()
	if wrote, err := b.Install(ctx, bin, tools.run); err != nil || wrote || len(tools.names()) != 0 {
		t.Errorf("unchanged: wrote %v, err %v, tools %q", wrote, err, tools.names())
	}

	// Nor does a new ferrybox write another app: macOS would ask again
	// whether it may show the browser's tab.
	newer := b
	newer.Version = "0.1.2"
	if wrote, err := newer.Install(ctx, writeBinary(t, t.TempDir(), "binary two"), tools.run); err != nil || wrote || len(tools.names()) != 0 {
		t.Errorf("a new version: wrote %v, err %v, tools %q", wrote, err, tools.names())
	}

	// Each input rewrites it.
	changes := map[string]func() (Bundle, string){
		"dashboard": func() (Bundle, string) { c := b; c.HomeURL = "http://127.0.0.1:7500"; return c, bin },
		"missing executable": func() (Bundle, string) {
			if err := os.Remove(b.Executable()); err != nil {
				t.Fatal(err)
			}
			return b, bin
		},
	}
	for _, name := range []string{"dashboard", "missing executable"} {
		nb, nbin := changes[name]()
		tools.reset()
		wrote, err := nb.Install(ctx, nbin, tools.run)
		if err != nil || !wrote {
			t.Errorf("%s changed: wrote %v, err %v", name, wrote, err)
		}
		want, _ := os.ReadFile(nbin)
		if got, _ := os.ReadFile(nb.Executable()); !bytes.Equal(got, want) {
			t.Errorf("%s changed: executable %q", name, got)
		}
		if got, _ := os.ReadFile(filepath.Join(nb.Path(), "Contents", "Info.plist")); !bytes.Equal(got, nb.InfoPlist()) {
			t.Errorf("%s changed: stale Info.plist", name)
		}
		// Back to the original for the next case.
		if _, err := b.Install(ctx, bin, tools.run); err != nil {
			t.Fatal(err)
		}
	}
}

func TestInstallSignFailureKeepsOldBundle(t *testing.T) {
	ws := t.TempDir()
	b := For(ws, "ferrybox", "0.1.1", "http://127.0.0.1:7319")
	tools := &fakeTools{}
	ctx := context.Background()
	if _, err := b.Install(ctx, writeBinary(t, t.TempDir(), "old"), tools.run); err != nil {
		t.Fatal(err)
	}
	tools.failSign = true
	b.HomeURL = "http://127.0.0.1:7500"
	_, err := b.Install(ctx, writeBinary(t, t.TempDir(), "new"), tools.run)
	if err == nil || !strings.Contains(err.Error(), "codesign broke") {
		t.Fatalf("err = %v", err)
	}
	if got, _ := os.ReadFile(b.Executable()); string(got) != "old" {
		t.Errorf("old bundle replaced by an unsigned one: %q", got)
	}
	entries, _ := os.ReadDir(b.Dir)
	if len(entries) != 2 {
		t.Errorf("leftovers in %s: %v", b.Dir, entries)
	}
	// The stamp is still the old bundle's, so the next start tries again.
	tools.failSign = false
	if wrote, err := b.Install(ctx, writeBinary(t, t.TempDir(), "new"), tools.run); err != nil || !wrote {
		t.Errorf("retry: wrote %v, err %v", wrote, err)
	}
}

func TestInstallMissingBinary(t *testing.T) {
	b := For(t.TempDir(), "ferrybox", "0.1.1", "")
	tools := &fakeTools{}
	if _, err := b.Install(context.Background(), filepath.Join(t.TempDir(), "nope"), tools.run); err == nil {
		t.Error("no error for a missing binary")
	}
	if len(tools.names()) != 0 {
		t.Errorf("tools ran: %q", tools.names())
	}
}

func TestRemove(t *testing.T) {
	b := For(t.TempDir(), "ferrybox", "0.1.1", "")
	tools := &fakeTools{}
	if _, err := b.Install(context.Background(), writeBinary(t, t.TempDir(), "x"), tools.run); err != nil {
		t.Fatal(err)
	}
	if err := b.Remove(); err != nil {
		t.Fatal(err)
	}
	if entries, _ := os.ReadDir(b.Dir); len(entries) != 0 {
		t.Errorf("left %v", entries)
	}
	if err := b.Remove(); err != nil {
		t.Errorf("second Remove: %v", err)
	}
}
