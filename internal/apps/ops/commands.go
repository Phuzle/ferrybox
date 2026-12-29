package ops

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/db"
	"github.com/Phuzle/ferrybox/internal/history"
)

// MigrationDomain is part 8's own: saved commands are in no table of
// apps-api section 4. Rows go by the app's id, which is never given again
// (AUTOINCREMENT), so a new app of an old name starts with none.
const MigrationDomain = "apps_ops"

// Migrations are the domain's migrations; never edit a pushed one.
func Migrations() []db.Migration {
	return []db.Migration{{Version: 1, Name: "saved commands", SQL: `
CREATE TABLE apps_ops_commands (
	app_id INTEGER NOT NULL,
	position INTEGER NOT NULL,
	name TEXT NOT NULL,
	service TEXT NOT NULL,
	command TEXT NOT NULL,
	PRIMARY KEY (app_id, name)
) STRICT;`}}
}

func init() { db.Register(MigrationDomain, Migrations()...) }

const (
	maxCommands   = 50
	maxNameLength = 60
)

// SavedCommand is a command an app's people run now and then, such as a
// migration or clearing a cache. It runs in a running container of Service
// through POST …/terminal.
type SavedCommand struct {
	Name    string   `json:"name"`
	Service string   `json:"service"`
	Command []string `json:"command"`
}

// Commands is the body of GET and PUT CommandsPath.
type Commands struct {
	Commands []SavedCommand `json:"commands"`
}

func (s *Service) app(r *http.Request) (apps.App, error) {
	name := r.PathValue("app")
	if !nameRE.MatchString(name) {
		return apps.App{}, refuse(http.StatusNotFound, "not_found", "No such app.")
	}
	return s.Record.App(r.Context(), name)
}

// SavedCommands gives an app's saved commands, in their order.
func (s *Service) SavedCommands(ctx context.Context, app int64) ([]SavedCommand, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT name, service, command FROM apps_ops_commands WHERE app_id = ? ORDER BY position`, app)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SavedCommand{}
	for rows.Next() {
		var c SavedCommand
		var cmd string
		if err := rows.Scan(&c.Name, &c.Service, &cmd); err != nil {
			return nil, err
		}
		if err := json.Unmarshal([]byte(cmd), &c.Command); err != nil {
			return nil, fmt.Errorf("saved command %q: %w", c.Name, err)
		}
		out = append(out, c)
	}
	return out, rows.Err()
}

func (s *Service) serveCommands(w http.ResponseWriter, r *http.Request) error {
	a, err := s.app(r)
	if err != nil {
		return err
	}
	cs, err := s.SavedCommands(r.Context(), a.ID)
	if err != nil {
		return err
	}
	api.WriteJSON(w, http.StatusOK, Commands{cs})
	return nil
}

// checkCommands says what is wrong with an app's list of commands.
func checkCommands(a apps.App, cs []SavedCommand) error {
	if len(cs) > maxCommands {
		return refuse(http.StatusBadRequest, "bad_request", "An app keeps at most %d commands.", maxCommands)
	}
	seen := map[string]bool{}
	for _, c := range cs {
		name := strings.TrimSpace(c.Name)
		switch {
		case name == "" || name != c.Name || utf8.RuneCountInString(name) > maxNameLength || !utf8.ValidString(name) || strings.ContainsFunc(name, func(r rune) bool { return r < ' ' }):
			return refuse(http.StatusBadRequest, "bad_request", "A command needs a name of 1 to %d letters, on one line.", maxNameLength)
		case seen[strings.ToLower(name)]:
			return refuse(http.StatusBadRequest, "bad_request", "Two commands are called %q.", name)
		case !slices.ContainsFunc(a.Services, func(sv apps.Service) bool { return sv.Name == c.Service }):
			return refuse(http.StatusBadRequest, "bad_request", "%q runs in %q, which is not a service of %s.", name, c.Service, a.Name)
		case len(c.Command) == 0:
			return refuse(http.StatusBadRequest, "bad_request", "%q has no command.", name)
		}
		if err := checkCommand(c.Command); err != nil {
			return err
		}
		seen[strings.ToLower(name)] = true
	}
	return nil
}

// serveSaveCommands replaces an app's saved commands with the list sent.
func (s *Service) serveSaveCommands(w http.ResponseWriter, r *http.Request) error {
	var req Commands
	if err := decode(w, r, &req); err != nil {
		return err
	}
	a, err := s.app(r)
	if err != nil {
		return err
	}
	if err := checkCommands(a, req.Commands); err != nil {
		return err
	}
	ctx := r.Context()
	tx, err := s.DB.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `DELETE FROM apps_ops_commands WHERE app_id = ?`, a.ID); err != nil {
		return err
	}
	for i, c := range req.Commands {
		cmd, _ := json.Marshal(c.Command)
		if _, err := tx.ExecContext(ctx, `INSERT INTO apps_ops_commands (app_id, position, name, service, command) VALUES (?, ?, ?, ?, ?)`,
			a.ID, i, c.Name, c.Service, string(cmd)); err != nil {
			return err
		}
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.record(history.Event{Kind: history.Change, Object: a.Name, Result: history.Info,
		Text: "Saved commands", Detail: fmt.Sprintf("%d", len(req.Commands)), Link: "/apps/" + a.Name})
	s.changed(apps.ChangeApps, a.ID)
	return s.serveCommands(w, r)
}
