package rotate

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// Rotation states.
const (
	Active    = "active"    // some server is not finished
	Finished  = "finished"  // every server is done or skipped
	Cancelled = "cancelled" // the user ended it; what was done stays done
)

// Server states. Those in working say what was about to happen: the row is
// saved before each step, and what the server says decides after a stop.
const (
	Pending    = "pending"
	Installing = "installing" // adding the new key's line
	Proving    = "proving"    // logging in with only the new key
	Switching  = "switching"  // pointing ferrybox's hosts at the new key
	Removing   = "removing"   // taking the old line out, with the put-back guard
	Undoing    = "undoing"

	Ready     = "ready"      // proved and switched; the old line can go when nothing else needs it
	NeedsEdit = "needs-edit" // the user's own ssh config still names the old key
	Offline   = "offline"
	Failed    = "failed"
	Stopped   = "stopped"   // ferrybox stopped in the middle
	ByHand    = "by-hand"   // ferrybox will not do this one
	Elsewhere = "elsewhere" // GitHub and the like: only the user can change it
	Undone    = "undone"    // back on the old key
	Done      = "done"
	Skipped   = "skipped" // the user says it does not count
)

var working = map[string]bool{Installing: true, Proving: true, Switching: true, Removing: true, Undoing: true}

// closed states need nothing more.
func closed(state string) bool { return state == Done || state == Skipped }

// Kinds of servers.
const (
	KindHost      = "host"
	KindAddress   = "address"
	KindJump      = "jump"
	KindElsewhere = "elsewhere"
)

// ErrNotFound: no such rotation or server.
var ErrNotFound = errors.New("no such rotation")

// HostRef is a name in the ssh configuration for a server.
type HostRef struct {
	Name string `json:"name"`
	// Source is "ferrybox" or "config" (the user's own file), "" for an
	// address that is in neither.
	Source string `json:"source,omitempty"`
	File   string `json:"file,omitempty"`
	Line   int    `json:"line,omitempty"`
}

// Server is one login (an address and a user) in a rotation.
type Server struct {
	ID   int    `json:"id"`
	Dest string `json:"dest"` // what ssh is given to reach it
	Kind string `json:"kind"`
	// Address is user@host:port, with the jump hosts it goes through.
	Address string `json:"address"`
	// Hosts are the names that used the old key when it was found.
	Hosts []HostRef `json:"hosts"`
	// Jumps are the Addresses of the jump hosts on the way.
	Jumps []string `json:"jumps,omitempty"`
	State string   `json:"state"`
	// Step is the step it was in when it failed or stopped.
	Step     string    `json:"step,omitempty"`
	Detail   string    `json:"detail,omitempty"`
	Warning  string    `json:"warning,omitempty"`
	Attempts int       `json:"attempts"`
	Updated  time.Time `json:"updated"`
	// Added: ferrybox added the new key's line, so an undo may remove it.
	Added bool `json:"added"`
	// Edited: the server waits for the user's edit, and the ssh configuration
	// no longer names the old key for it, so a resume can finish it.
	Edited bool `json:"edited,omitempty"`
	// CanUndo: something was changed here that can still be put back.
	CanUndo bool `json:"can_undo,omitempty"`

	touched bool
	fileID  string
	saved   map[string]savedLines // by host name
}

func (s *Server) canUndo() bool {
	return s.touched && s.Kind != KindElsewhere && s.State != Undone && !closed(s.State)
}

// savedLines are a ferrybox host's lines before it was switched, and after.
type savedLines struct {
	Before []string `json:"before"`
	After  []string `json:"after"`
}

// Rotation replaces the key Old by New.
type Rotation struct {
	ID      string     `json:"id"`
	Old     string     `json:"old"` // key IDs
	OldName string     `json:"old_name"`
	New     string     `json:"new"`
	NewName string     `json:"new_name"`
	State   string     `json:"state"`
	Created time.Time  `json:"created"`
	Ended   *time.Time `json:"ended,omitempty"`
	Servers []Server   `json:"servers"`
	// Running: ferrybox is working on it now. Waiting: an ssh of it waits
	// for an answer (GET /v1/prompts).
	Running bool `json:"running"`
	Waiting bool `json:"waiting"`

	madeNew bool
}

// Left counts the servers that are not closed.
func (r Rotation) Left() int {
	n := 0
	for _, s := range r.Servers {
		if !closed(s.State) {
			n++
		}
	}
	return n
}

type repo struct {
	db  *sql.DB
	now func() time.Time
}

func (r *repo) stamp() string { return r.now().UTC().Format(time.RFC3339Nano) }

func (r *repo) insert(ctx context.Context, rot Rotation) error {
	tx, err := r.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `INSERT INTO keys_rotations (id, old_key, old_name, new_key, new_name, made_new, state, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, rot.ID, rot.Old, rot.OldName, rot.New, rot.NewName, rot.madeNew, rot.State, rot.Created.UTC().Format(time.RFC3339Nano)); err != nil {
		if strings.Contains(err.Error(), "UNIQUE") {
			return fmt.Errorf("%w: %s", errConflict, "that key is already being rotated")
		}
		return err
	}
	for _, s := range rot.Servers {
		hosts, _ := json.Marshal(s.Hosts)
		jumps, _ := json.Marshal(s.Jumps)
		if _, err := tx.ExecContext(ctx, `INSERT INTO keys_rotation_servers (rotation_id, id, dest, kind, address, hosts, jumps, state, detail, file_id, updated_at)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`, rot.ID, s.ID, s.Dest, s.Kind, s.Address, string(hosts), string(jumps), s.State, s.Detail, s.fileID, r.stamp()); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// save writes what a step changes on a server.
func (r *repo) save(ctx context.Context, rot string, s *Server) error {
	saved, err := json.Marshal(s.saved)
	if err != nil {
		return err
	}
	s.Updated = r.now().UTC()
	_, err = r.db.ExecContext(ctx, `UPDATE keys_rotation_servers SET state = ?, step = ?, detail = ?, warning = ?, attempts = ?,
		touched = ?, added = ?, file_id = ?, saved = ?, updated_at = ? WHERE rotation_id = ? AND id = ?`,
		s.State, s.Step, s.Detail, s.Warning, s.Attempts, s.touched, s.Added, s.fileID, string(saved), r.stamp(), rot, s.ID)
	return err
}

func (r *repo) end(ctx context.Context, id, state string) error {
	_, err := r.db.ExecContext(ctx, `UPDATE keys_rotations SET state = ?, ended_at = ? WHERE id = ? AND state = 'active'`, state, r.stamp(), id)
	return err
}

// recover marks what a stopped daemon was in the middle of.
func (r *repo) recover(ctx context.Context) error {
	_, err := r.db.ExecContext(ctx, `UPDATE keys_rotation_servers SET step = state, state = 'stopped',
		detail = 'ferrybox stopped in the middle; resume to look at the server and go on', updated_at = ?
		WHERE state IN ('installing', 'proving', 'switching', 'removing', 'undoing')`, r.stamp())
	return err
}

func (r *repo) list(ctx context.Context) ([]Rotation, error) {
	return r.query(ctx, `ORDER BY created_at DESC LIMIT 100`)
}

func (r *repo) get(ctx context.Context, id string) (Rotation, error) {
	list, err := r.query(ctx, `WHERE id = ?`, id)
	if err != nil {
		return Rotation{}, err
	}
	if len(list) == 0 {
		return Rotation{}, ErrNotFound
	}
	return list[0], nil
}

func (r *repo) query(ctx context.Context, where string, args ...any) ([]Rotation, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, old_key, old_name, new_key, new_name, made_new, state, created_at, ended_at FROM keys_rotations `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Rotation{}
	for rows.Next() {
		var rot Rotation
		var created, ended string
		if err := rows.Scan(&rot.ID, &rot.Old, &rot.OldName, &rot.New, &rot.NewName, &rot.madeNew, &rot.State, &created, &ended); err != nil {
			return nil, err
		}
		if rot.Created, err = time.Parse(time.RFC3339Nano, created); err != nil {
			return nil, err
		}
		if t, err := time.Parse(time.RFC3339Nano, ended); err == nil {
			rot.Ended = &t
		}
		out = append(out, rot)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range out {
		if out[i].Servers, err = r.servers(ctx, out[i].ID); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func (r *repo) servers(ctx context.Context, rot string) ([]Server, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT id, dest, kind, address, hosts, jumps, state, step, detail, warning, attempts, touched, added, file_id, saved, updated_at
		FROM keys_rotation_servers WHERE rotation_id = ? ORDER BY id`, rot)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Server{}
	for rows.Next() {
		var s Server
		var hosts, jumps, saved, updated string
		if err := rows.Scan(&s.ID, &s.Dest, &s.Kind, &s.Address, &hosts, &jumps, &s.State, &s.Step, &s.Detail, &s.Warning, &s.Attempts,
			&s.touched, &s.Added, &s.fileID, &saved, &updated); err != nil {
			return nil, err
		}
		for _, j := range []struct {
			raw string
			to  any
		}{{hosts, &s.Hosts}, {jumps, &s.Jumps}, {saved, &s.saved}} {
			if err := json.Unmarshal([]byte(j.raw), j.to); err != nil {
				return nil, fmt.Errorf("rotation %s, server %d: %w", rot, s.ID, err)
			}
		}
		s.Updated, _ = time.Parse(time.RFC3339Nano, updated)
		out = append(out, s)
	}
	return out, rows.Err()
}
