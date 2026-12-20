package aws

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/fsperm"
)

// The change history: every write ferrybox makes to ~/.aws/config or
// ~/.aws/credentials (Save)
// leaves an entry in ~/.aws/ferrybox/history, one JSON file each, next to
// the backup it made. An entry says what changed, which backup holds the
// file from before, the hashes of the file before and after, and what else
// the change did that can be undone (tunnels switched off) or cannot
// (sign-outs). history_api.go previews and reverts an entry.
//
// The entry names its file (File, FileKind), so another file (~/.ssh/config)
// could keep its history the same way.

// HistoryKind is the FileKind of an entry for ~/.aws/config.
const HistoryKind = "aws-config"

// HistoryTunnel is a tunnel a change switched off, and the AWS profile it
// used then: a revert switches it back on when that profile exists again.
type HistoryTunnel struct {
	ID      int64  `json:"id"`
	Title   string `json:"title"`
	Profile string `json:"profile"`
	// WasOn: it was switched on before the change (only those are switched
	// on again).
	WasOn bool `json:"was_on"`
}

// HistoryEntry is one change ferrybox made to a file.
type HistoryEntry struct {
	ID       string    `json:"id"`
	Time     time.Time `json:"time"`
	File     string    `json:"file"`
	FileKind string    `json:"file_kind"`
	// Action is what was done: sso.add, sso.edit, sso.delete,
	// profiles.add, keys.move, keys.restore, revert, edit...
	Action  string `json:"action"`
	Summary string `json:"summary"`
	// Backup is the copy of the file from before the change ("" when there
	// was no file). Before and After are the SHA-256 of the file's bytes.
	Backup string `json:"backup,omitempty"`
	Before string `json:"before"`
	After  string `json:"after"`
	// What else the change did.
	Tunnels         []HistoryTunnel `json:"tunnels,omitempty"`
	RemovedProfiles []string        `json:"removed_profiles,omitempty"`
	SignedOut       []string        `json:"signed_out,omitempty"`
	// RevertOf is the entry a revert undid.
	RevertOf string `json:"revert_of,omitempty"`
	// KeysProfile is the profile whose keys a keys.move or keys.restore
	// moved between the file and ferrybox's secret store.
	KeysProfile string `json:"keys_profile,omitempty"`
	// Changes are the sections the change added, removed or changed.
	Changes []SectionChange `json:"changes,omitempty"`
}

// Change describes a Save for its history entry. An empty Action is
// "edit"; an empty Summary is made from what changed.
type Change struct {
	Action          string
	Summary         string
	Tunnels         []HistoryTunnel
	RemovedProfiles []string
	SignedOut       []string
	RevertOf        string
	KeysProfile     string
}

// Retention: the newest historyKeep entries, none older than historyMaxAge.
// An entry that goes takes its backup with it (a backup ferrybox made, in
// BackupDir); backups without an entry are never deleted.
var (
	historyKeep   = 50
	historyMaxAge = 90 * 24 * time.Hour
)

// HistoryDir is ~/.aws/ferrybox/history.
func (p Paths) HistoryDir() string { return filepath.Join(p.FerryboxDir(), "history") }

// hashOf is the hex SHA-256 of data.
func hashOf(data []byte) string {
	s := sha256.Sum256(data)
	return hex.EncodeToString(s[:])
}

var historyIDRE = regexp.MustCompile(`^[0-9]{8}T[0-9]{6}Z(-[0-9]+)?$`)

// ValidHistoryID checks an entry id (it names a file).
func ValidHistoryID(id string) error {
	if !historyIDRE.MatchString(id) {
		return fmt.Errorf("%q is not a history entry id", id)
	}
	return nil
}

// recordHistory writes e (its ID set here) and prunes old entries. Called
// by Save holding the edit lock.
func (p Paths) recordHistory(e *HistoryEntry, now time.Time) error {
	dir := p.HistoryDir()
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, fs.ErrExist) {
		return fmt.Errorf("aws history: %w", err)
	}
	if _, err := fsperm.PrivateDir(dir); err != nil {
		return fmt.Errorf("aws history: %w", err)
	}
	base := now.UTC().Format("20060102T150405Z")
	for i := 1; ; i++ {
		id := base
		if i > 1 {
			id = fmt.Sprintf("%s-%d", base, i)
		}
		e.ID = id
		data, err := json.MarshalIndent(e, "", "  ")
		if err != nil {
			return err
		}
		out, err := os.OpenFile(filepath.Join(dir, id+".json"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
		if errors.Is(err, fs.ErrExist) && i < 1000 {
			continue
		}
		if err != nil {
			return fmt.Errorf("aws history: %w", err)
		}
		_, err = out.Write(append(data, '\n'))
		if cerr := out.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			os.Remove(out.Name())
			return fmt.Errorf("aws history: %w", err)
		}
		break
	}
	p.pruneHistory(now)
	return nil
}

// History lists the entries, newest first. A file that does not read as an
// entry is skipped.
func (p Paths) History() ([]HistoryEntry, error) {
	ents, err := os.ReadDir(p.HistoryDir())
	if errors.Is(err, fs.ErrNotExist) {
		return []HistoryEntry{}, nil
	}
	if err != nil {
		return nil, fmt.Errorf("aws history: %w", err)
	}
	out := []HistoryEntry{}
	for _, d := range ents {
		id, ok := strings.CutSuffix(d.Name(), ".json")
		if !ok || ValidHistoryID(id) != nil || !d.Type().IsRegular() {
			continue
		}
		e, err := p.HistoryEntry(id)
		if err != nil {
			continue
		}
		out = append(out, e)
	}
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Time.Equal(out[j].Time) {
			return out[i].Time.After(out[j].Time)
		}
		return historyLess(out[j].ID, out[i].ID)
	})
	return out, nil
}

// historyLess orders ids by time, then by their -N suffix.
func historyLess(a, b string) bool {
	if len(a) != len(b) && a[:16] == b[:16] {
		return len(a) < len(b)
	}
	return a < b
}

// ErrNoHistory means there is no entry with that id.
var ErrNoHistory = errors.New("no such change in the history")

// HistoryEntry reads entry id.
func (p Paths) HistoryEntry(id string) (HistoryEntry, error) {
	if err := ValidHistoryID(id); err != nil {
		return HistoryEntry{}, err
	}
	data, err := readFile(filepath.Join(p.HistoryDir(), id+".json"))
	if err != nil {
		return HistoryEntry{}, fmt.Errorf("aws history: %w", err)
	}
	if data == nil {
		return HistoryEntry{}, fmt.Errorf("%s: %w", id, ErrNoHistory)
	}
	var e HistoryEntry
	if err := json.Unmarshal(data, &e); err != nil {
		return HistoryEntry{}, fmt.Errorf("aws history: %s: %w", id, err)
	}
	e.ID = id
	return e, nil
}

// pruneHistory removes the entries past historyKeep or older than
// historyMaxAge, each with its backup when ferrybox made it (it is in
// BackupDir).
func (p Paths) pruneHistory(now time.Time) {
	list, err := p.History()
	if err != nil {
		return
	}
	for i, e := range list {
		if i < historyKeep && now.Sub(e.Time) <= historyMaxAge {
			continue
		}
		os.Remove(filepath.Join(p.HistoryDir(), e.ID+".json"))
		if p.ownBackup(e.Backup) {
			os.Remove(e.Backup)
		}
	}
}

// ownBackup reports whether path is a backup ferrybox made: a file
// directly in BackupDir named config-… or credentials-….
func (p Paths) ownBackup(path string) bool {
	if path == "" || filepath.Dir(filepath.Clean(path)) != filepath.Clean(p.BackupDir()) {
		return false
	}
	b := filepath.Base(path)
	return strings.HasPrefix(b, "config-") || strings.HasPrefix(b, "credentials-")
}

// historyContent is the file as it was before e: its backup, checked
// against e.Before, or empty when there was no file.
func (p Paths) historyContent(e HistoryEntry) ([]byte, error) {
	if e.Backup == "" {
		if e.Before == hashOf(nil) {
			return nil, nil
		}
		return nil, errors.New("this change has no backup to go back to")
	}
	data, err := readFile(e.Backup)
	if err != nil {
		return nil, fmt.Errorf("the backup %s cannot be read: %w", e.Backup, err)
	}
	if data == nil {
		return nil, fmt.Errorf("the backup %s is gone", e.Backup)
	}
	if hashOf(data) != e.Before {
		return nil, fmt.Errorf("the backup %s was changed since it was made", e.Backup)
	}
	return data, nil
}
