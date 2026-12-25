package daemon

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"runtime"

	"github.com/Phuzle/ferrybox/internal/api"
)

// SettingsView is the body of GET and PATCH /v1/settings.
type SettingsView struct {
	// Terminal is the app `ferrybox ssh -open` uses, one of Terminals.
	Terminal  string         `json:"terminal"`
	Terminals []TerminalView `json:"terminals"`
	// HoldFor is how long ssh waits for an answer to a password question.
	HoldFor string `json:"hold_for"`
	// The rest is where this ferrybox is. It cannot be changed here.
	Workspace string `json:"workspace"`
	Config    string `json:"config"`
	Address   string `json:"address"`
	// HTTPSURL is config.json's dashboard_url, "" when there is none.
	HTTPSURL string `json:"https_url,omitempty"`
	// ShortName says that fbx runs this ferrybox.
	ShortName bool `json:"short_name"`
	// Problem is why config.json does not load as it is now ("" if it does):
	// nothing can be saved to it, and ferrybox would not start with it.
	Problem string `json:"problem,omitempty"`
}

// TerminalView is one choice of the terminal setting.
type TerminalView struct {
	ID string `json:"id"`
	// Found: the app is in one of the usual folders. It can be somewhere
	// else, so one that is not found can be chosen too.
	Found bool `json:"found"`
}

// SettingsRequest is the body of PATCH /v1/settings: a field left out stays.
// These are all the settings a browser can change. The addresses ferrybox
// listens on and the names it answers to are not among them, on purpose: those
// decide who can reach it, and are only in config.json.
type SettingsRequest struct {
	Terminal *string `json:"terminal"`
	HoldFor  *string `json:"hold_for"`
}

// setSettings takes over what of c can change while the daemon runs.
func (d *Daemon) setSettings(c Config) {
	d.terminal, d.holdFor = c.Terminal, c.HoldFor
	if d.terminal == "" {
		d.terminal = "terminal"
	}
	if d.holdFor == "" {
		d.holdFor = "12h"
	}
}

func (d *Daemon) currentSettings() (terminal, holdFor string) {
	d.settings.Lock()
	defer d.settings.Unlock()
	return d.terminal, d.holdFor
}

// settingsRoutes are GET and PATCH /v1/settings, behind the dashboard session
// like every route on HTTP.
func (d *Daemon) settingsRoutes() []api.Route {
	return []api.Route{
		{Pattern: "GET /v1/settings", Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			api.WriteJSON(w, http.StatusOK, d.settingsView())
		})},
		{Pattern: "PATCH /v1/settings", Handler: http.HandlerFunc(d.serveSettings)},
	}
}

func (d *Daemon) settingsView() SettingsView {
	terminal, holdFor := d.currentSettings()
	v := SettingsView{Terminal: terminal, HoldFor: holdFor, Workspace: d.ws.Dir, Config: d.ws.ConfigPath(),
		Address: "http://" + d.HTTPAddr(), HTTPSURL: d.dashboardURL, ShortName: d.shortName != nil && d.shortName()}
	// The commands read the terminal from the file each time: so does this.
	if c, err := ReadConfig(d.ws.ConfigPath()); err != nil {
		v.Problem = err.Error()
	} else if c.Terminal != "" {
		v.Terminal = c.Terminal
	}
	home, _ := os.UserHomeDir()
	for _, id := range Terminals {
		v.Terminals = append(v.Terminals, TerminalView{ID: id, Found: terminalFound(id, home)})
	}
	return v
}

// serveSettings writes config.json, then uses the change at once.
func (d *Daemon) serveSettings(w http.ResponseWriter, r *http.Request) {
	var req SettingsRequest
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		api.WriteJSON(w, http.StatusBadRequest, api.Error{Error: "the body can have terminal and hold_for, no other settings"})
		return
	}
	// The values first, so that what is wrong later is about the file.
	try := DefaultConfig()
	change := func(c *Config) {
		if req.Terminal != nil {
			c.Terminal = *req.Terminal
		}
		if req.HoldFor != nil {
			c.HoldFor = *req.HoldFor
		}
	}
	change(&try)
	if err := try.Validate(); err != nil {
		api.WriteJSON(w, http.StatusBadRequest, api.Error{Error: err.Error()})
		return
	}
	if err := d.changeSettings(change); err != nil {
		code := http.StatusInternalServerError
		if errors.Is(err, ErrConfigChanged) {
			code = http.StatusConflict
		}
		api.WriteJSON(w, code, api.Error{Error: err.Error()})
		return
	}
	api.WriteJSON(w, http.StatusOK, d.settingsView())
}

func (d *Daemon) changeSettings(change func(*Config)) error {
	d.settings.Lock()
	defer d.settings.Unlock()
	var saved Config
	if err := d.ws.EditConfig(func(c *Config) {
		change(c)
		saved = *c
	}); err != nil {
		return err
	}
	d.setSettings(saved)
	for _, u := range d.settingsUsers {
		u.SettingsChanged(saved)
	}
	d.log.Info("settings changed", "terminal", d.terminal, "hold_for", d.holdFor)
	return nil
}

// terminalApps are the macOS apps of the terminal setting.
var terminalApps = map[string]string{"terminal": "Terminal.app", "iterm2": "iTerm.app", "ghostty": "Ghostty.app", "warp": "Warp.app"}

// terminalFound looks for id's app in the folders macOS keeps apps in. Only
// macOS can open one; printing the command works everywhere.
func terminalFound(id, home string) bool {
	app := terminalApps[id]
	if app == "" {
		return true
	}
	if runtime.GOOS != "darwin" {
		return false
	}
	for _, dir := range []string{"/Applications", "/System/Applications/Utilities", filepath.Join(home, "Applications")} {
		if fi, err := os.Stat(filepath.Join(dir, app)); err == nil && fi.IsDir() {
			return true
		}
	}
	return false
}
