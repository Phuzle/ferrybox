// Package notifier is ferrybox's macOS notification app: a small app bundle
// in the workspace whose executable is a copy of the ferrybox binary. Posting
// through it (UserNotifications) shows ferrybox's name and icon, and a click
// opens the alert's dashboard page in the default browser (in a tab that is
// open there already, if one is free: fbOpen in app_darwin.go), also when macOS
// starts the app for the click after it quit. osascript's notifications,
// the fallback, belong to Script Editor: clicking one opens Script Editor.
//
//	<workspace>/Notifier/ferrybox.app             (ferrybox (dev).app, …)
//	  Contents/Info.plist                         dev.phuzle.<namespace>.notifier, LSUIElement
//	  Contents/MacOS/ferrybox                     a copy of the binary, not a link
//	  Contents/Resources/ferrybox.icns            from docs/assets/logo.svg
//	<workspace>/Notifier/.stamp                   what the bundle was made from
//
// The daemon (Alerter) writes the bundle when it starts, and again when this
// package or the dashboard address changes, but not with every new ferrybox:
// macOS knows an app signed ad hoc by its exact content, and would ask again
// whether it may show a tab of the browser. The daemon then signs it ad hoc
// and registers it with Launch Services. It starts "__notifier authorize" as
// its own app (open -g -a), so macOS asks once for permission, and runs the
// bundle's executable as "ferrybox __notifier post" for each alert, with the
// alert as JSON on stdin: no shell, nothing from the alert in argv. Until
// notifications are allowed, or if they are turned off, alerts go through
// osascript as before. A click starts the app (no arguments) if it is not
// running; its delegate opens the notification's URL with NSWorkspace.
//
// macOS does not resolve an app under /tmp or /var/folders by its bundle id,
// so there the notifier is never allowed and osascript is used.
//
// Manual check (the cgo part has no CI test): build ferrybox, run a daemon
// with a workspace under your home (not /tmp), allow "ferrybox (dev)" when
// macOS asks or in System Settings > Notifications, then cause an alert (stop
// a saved forward's target) and click it: the dashboard opens on the alert's
// page. The log says "notifier: posting through ferrybox (dev).app".
package notifier

//go:generate sh ../../../scripts/notifier-icon.sh

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"text/template"

	"github.com/Phuzle/ferrybox/internal/ns"
)

// Icon is the app's icon, made by scripts/notifier-icon.sh.
//
//go:embed ferrybox.icns
var Icon []byte

const (
	// Arg is the first argument of every notifier run.
	Arg = "__notifier"
	// DirName is the folder in the workspace that holds the bundle.
	DirName = "Notifier"
	// ExecName is the executable's name inside the bundle.
	ExecName = "ferrybox"
	// IconName is the icon file in Contents/Resources.
	IconName = "ferrybox.icns"
	// URLKey is the Info.plist key with the dashboard's home page, opened
	// when the app is started by hand (Spotlight, Finder) and not for a click.
	URLKey    = "FerryboxDashboardURL"
	stampName = ".stamp"
)

// Bundle describes the notifier app of one namespace.
type Bundle struct {
	// Dir is the folder holding the .app: <workspace>/Notifier.
	Dir string
	// Namespace names the app (ns.Title) and its bundle id.
	Namespace string
	// Version is ferrybox's version, shown in the app's Info.plist.
	Version string
	// HomeURL is the dashboard, opened when the app is started by hand.
	HomeURL string
}

// For is the notifier bundle of namespace name in workspace dir.
func For(workspace, name, version, homeURL string) Bundle {
	return Bundle{Dir: filepath.Join(workspace, DirName), Namespace: name, Version: version, HomeURL: homeURL}
}

// Name is the app's name, which notifications show: ns.Title, e.g.
// "ferrybox" or "ferrybox (dev)". The .app folder has the same name, since
// macOS may show the folder's name rather than CFBundleName.
func (b Bundle) Name() string { return ns.Title(b.Namespace) }

// ID is the bundle identifier, e.g. dev.phuzle.ferrybox.notifier.
func (b Bundle) ID() string { return ns.Label(b.Namespace) + ".notifier" }

// Path is the .app folder.
func (b Bundle) Path() string { return filepath.Join(b.Dir, b.Name()+".app") }

// Executable is the copy of ferrybox inside the bundle.
func (b Bundle) Executable() string { return filepath.Join(b.Path(), "Contents", "MacOS", ExecName) }

func (b Bundle) stampPath() string { return filepath.Join(b.Dir, stampName) }

var plistTemplate = template.Must(template.New("plist").Parse(`<?xml version="1.0" encoding="UTF-8"?>
<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">
<plist version="1.0">
<dict>
	<key>CFBundleDevelopmentRegion</key>
	<string>en</string>
	<key>CFBundleDisplayName</key>
	<string>{{.Name}}</string>
	<key>CFBundleExecutable</key>
	<string>{{.Exec}}</string>
	<key>CFBundleIconFile</key>
	<string>{{.Icon}}</string>
	<key>CFBundleIdentifier</key>
	<string>{{.ID}}</string>
	<key>CFBundleInfoDictionaryVersion</key>
	<string>6.0</string>
	<key>CFBundleName</key>
	<string>{{.Name}}</string>
	<key>CFBundlePackageType</key>
	<string>APPL</string>
	<key>CFBundleShortVersionString</key>
	<string>{{.Version}}</string>
	<key>CFBundleVersion</key>
	<string>{{.Version}}</string>
	<key>LSMinimumSystemVersion</key>
	<string>11.0</string>
	<key>LSUIElement</key>
	<true/>
	<key>NSAppleEventsUsageDescription</key>
	<string>ferrybox shows the dashboard in the tab you already have open, instead of opening one more.</string>
	<key>NSHighResolutionCapable</key>
	<true/>
	<key>{{.URLKey}}</key>
	<string>{{.URL}}</string>
</dict>
</plist>
`))

// InfoPlist is the bundle's Contents/Info.plist. LSUIElement keeps it out of
// the Dock and the app switcher.
func (b Bundle) InfoPlist() []byte {
	var buf bytes.Buffer
	err := plistTemplate.Execute(&buf, map[string]string{
		"Name": xmlEscape(b.Name()), "Exec": ExecName, "Icon": IconName, "ID": xmlEscape(b.ID()),
		"Version": xmlEscape(plistVersion(b.Version)), "URLKey": URLKey, "URL": xmlEscape(b.HomeURL),
	})
	if err != nil {
		panic(err) // a fixed template and strings: cannot fail
	}
	return buf.Bytes()
}

// plistVersion is ferrybox's version as CFBundleVersion wants it: digits and
// dots ("0.1.1" from "v0.1.1" or "0.1.1-snapshot"); "0" for a dev build.
func plistVersion(v string) string {
	v = strings.TrimPrefix(v, "v")
	end := 0
	for end < len(v) && (v[end] == '.' || (v[end] >= '0' && v[end] <= '9')) {
		end++
	}
	if v = strings.Trim(v[:end], "."); v == "" {
		return "0"
	}
	return v
}

func xmlEscape(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

// Files are the bundle's files other than the executable, by path relative
// to the .app folder.
func (b Bundle) Files() map[string][]byte {
	return map[string][]byte{
		"Contents/Info.plist":            b.InfoPlist(),
		"Contents/PkgInfo":               []byte("APPL????"),
		"Contents/Resources/" + IconName: Icon,
	}
}

// code is what the app does. ask.go talks to the daemon, so its route stays
// as it is.
//
//go:embed app.go app_darwin.go ask.go ask_darwin.go
var code embed.FS

// Stamp is a digest of what the app does and shows: this package's code and
// the files, but not ferrybox's version, nor the rest of its binary. A bundle
// whose stamp matches is left alone.
func (b Bundle) Stamp() string {
	h := sha256.New()
	fmt.Fprintf(h, "cgo=%v\x00", hasApp)
	for _, name := range []string{"app.go", "app_darwin.go", "ask.go", "ask_darwin.go"} {
		data, err := code.ReadFile(name)
		if err != nil {
			panic(err) // built in
		}
		fmt.Fprintf(h, "%s\x00%d\x00", name, len(data))
		h.Write(data)
	}
	b.Version = ""
	files := b.Files()
	for _, name := range sortedKeys(files) {
		fmt.Fprintf(h, "%s\x00%d\x00", name, len(files[name]))
		h.Write(files[name])
	}
	return "v2:" + hex.EncodeToString(h.Sum(nil))
}

// Runner runs a tool (codesign, lsregister) and returns its combined output.
type Runner func(ctx context.Context, name string, args ...string) ([]byte, error)

// lsregister registers the bundle with Launch Services, so a click on one
// of its notifications can start it after it quit.
const lsregister = "/System/Library/Frameworks/CoreServices.framework/Frameworks/LaunchServices.framework/Support/lsregister"

// Install makes sure the bundle at b.Path() does what this ferrybox's would:
// when the stamp differs (or the executable is missing) it writes a new bundle next
// to the old one, signs it ad hoc, swaps it in and registers it. It reports
// whether it wrote one. run runs codesign and lsregister.
func (b Bundle) Install(ctx context.Context, binary string, run Runner) (bool, error) {
	stamp := b.Stamp()
	if old, err := os.ReadFile(b.stampPath()); err == nil && strings.TrimSpace(string(old)) == stamp {
		if fi, err := os.Stat(b.Executable()); err == nil && fi.Mode().IsRegular() {
			return false, nil
		}
	}
	if err := os.MkdirAll(b.Dir, 0o700); err != nil {
		return false, fmt.Errorf("notifier: %w", err)
	}
	tmp, err := os.MkdirTemp(b.Dir, ".new-")
	if err != nil {
		return false, fmt.Errorf("notifier: %w", err)
	}
	defer os.RemoveAll(tmp)
	app := filepath.Join(tmp, filepath.Base(b.Path()))
	if err := b.write(app, binary); err != nil {
		return false, fmt.Errorf("notifier: writing the app: %w", err)
	}
	if out, err := run(ctx, "codesign", "--force", "--deep", "--sign", "-", app); err != nil {
		return false, fmt.Errorf("notifier: codesign: %w: %s", err, strings.TrimSpace(string(out)))
	}
	// Swap: the old bundle moves aside, the new one into place.
	old := filepath.Join(tmp, "old.app")
	if err := os.Rename(b.Path(), old); err != nil && !errors.Is(err, os.ErrNotExist) {
		return false, fmt.Errorf("notifier: %w", err)
	}
	if err := os.Rename(app, b.Path()); err != nil {
		return false, fmt.Errorf("notifier: %w", err)
	}
	if err := writeFile(b.stampPath(), []byte(stamp+"\n"), 0o600); err != nil {
		return true, fmt.Errorf("notifier: %w", err)
	}
	// Best effort: Launch Services also learns of the app when it first runs.
	_, _ = run(ctx, lsregister, "-f", b.Path())
	return true, nil
}

// write lays out the bundle at app with a copy of binary.
func (b Bundle) write(app, binary string) error {
	files := b.Files()
	for _, name := range sortedKeys(files) {
		p := filepath.Join(app, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := writeFile(p, files[name], 0o644); err != nil {
			return err
		}
	}
	exe := filepath.Join(app, "Contents", "MacOS", ExecName)
	if err := os.MkdirAll(filepath.Dir(exe), 0o755); err != nil {
		return err
	}
	return copyFile(exe, binary, 0o755)
}

// Remove deletes the bundle and its stamp (nothing else in b.Dir).
func (b Bundle) Remove() error {
	if err := os.RemoveAll(b.Path()); err != nil {
		return err
	}
	if err := os.Remove(b.stampPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// InBundle reports whether exe is the executable of a notifier bundle:
// .../Notifier/<name>.app/Contents/MacOS/ferrybox. macOS starts it with no
// arguments when a notification is clicked after the app quit, so main
// checks this before anything else.
func InBundle(exe string) bool {
	if filepath.Base(exe) != ExecName {
		return false
	}
	macos := filepath.Dir(exe)
	contents := filepath.Dir(macos)
	app := filepath.Dir(contents)
	return filepath.Base(macos) == "MacOS" && filepath.Base(contents) == "Contents" &&
		strings.HasSuffix(filepath.Base(app), ".app") && filepath.Base(filepath.Dir(app)) == DirName
}

func writeFile(path string, data []byte, perm os.FileMode) error {
	tmp := path + ".tmp-" + randHex()
	if err := os.WriteFile(tmp, data, perm); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		os.Remove(tmp)
		return err
	}
	return nil
}

func copyFile(dst, src string, perm os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		out.Close()
		return err
	}
	return out.Close()
}

func randHex() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return hex.EncodeToString(b[:])
}

func sortedKeys(m map[string][]byte) []string { return slices.Sorted(maps.Keys(m)) }
