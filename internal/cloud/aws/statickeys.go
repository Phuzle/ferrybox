package aws

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/cli"
	"github.com/Phuzle/ferrybox/internal/keys/store"
	"github.com/Phuzle/ferrybox/internal/ns"
	"github.com/Phuzle/ferrybox/internal/setup"
)

// Static access keys in the secret store (T-44).
//
// A profile with an access key pair in ~/.aws/credentials (or in
// ~/.aws/config) can have the pair moved into ferrybox's secret store, the
// macOS Keychain: the pair goes into the store first, is read back, and only
// then is the profile's section rewritten so that, in place of the keys, it
// says
//
//	credential_process = "/opt/homebrew/opt/ferrybox/bin/ferrybox" aws credentials <profile>
//
// The AWS CLI and the SDKs run that command when they need the profile's
// credentials, and `ferrybox aws credentials` prints the pair from the store
// as the JSON they expect. It runs without the daemon.
//
// The line goes in the section that held the keys, in the same file (the
// credentials file, nearly always): the AWS CLI (botocore) and the Go, Java
// and JavaScript SDKs read credential_process from either file, and keeping
// it in one file makes the move one write with one backup and one history
// entry, which a revert undoes.
//
// The store's id for a profile is KeysID; `ferrybox aws credentials` reads
// only ids with that prefix, so it can never print an SSH key or another
// secret ferrybox keeps.

// Values of Profile.Keys.
const (
	// KeysPlaintext: the profile has aws_access_key_id in one of the files.
	KeysPlaintext = "plaintext"
	// KeysFerrybox: its credential_process is `ferrybox aws credentials` for
	// this profile, so the keys are in ferrybox's secret store.
	KeysFerrybox = "ferrybox"
)

// keysIDPrefix starts every secret store id of an AWS key pair.
const keysIDPrefix = "aws-keys:"

// plainProfileRE are profile names that can be part of a store id as they
// are (store ids are lowercase; ':' is left out so the hashed form below
// can never be a plain name).
var plainProfileRE = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,99}$`)

// KeysID is the secret store id of profile's key pair: aws-keys:<profile>
// for a lowercase name, else aws-keys:sha256:<first 16 bytes of its
// SHA-256, hex> (the stored pair names its profile, which ReadKeys checks).
func KeysID(profile string) string {
	if plainProfileRE.MatchString(profile) {
		return keysIDPrefix + profile
	}
	h := sha256.Sum256([]byte(profile))
	return keysIDPrefix + "sha256:" + hex.EncodeToString(h[:16])
}

// StaticKeys is an access key pair as the secret store keeps it (JSON).
type StaticKeys struct {
	Profile         string `json:"profile"`
	AccessKeyID     string `json:"access_key_id"`
	SecretAccessKey string `json:"secret_access_key"`
	SessionToken    string `json:"session_token,omitempty"`
}

// String never shows the secret.
func (k StaticKeys) String() string {
	return "keys of " + k.Profile + " (" + MaskKeyID(k.AccessKeyID) + ")"
}

// GoString never shows the secret either (%#v).
func (k StaticKeys) GoString() string { return k.String() }

func (k StaticKeys) check() error {
	switch {
	case k.AccessKeyID == "":
		return errors.New("no access key id")
	case k.SecretAccessKey == "":
		return errors.New("no secret access key")
	}
	for _, v := range []string{k.AccessKeyID, k.SecretAccessKey, k.SessionToken} {
		if strings.ContainsAny(v, "\r\n") || strings.TrimSpace(v) != v {
			return errors.New("a value has spaces or line breaks")
		}
	}
	return nil
}

// same reports whether k and o are the same pair (secrets compared in
// constant time).
func (k StaticKeys) same(o StaticKeys) bool {
	eq := func(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }
	return k.Profile == o.Profile && k.AccessKeyID == o.AccessKeyID &&
		eq(k.SecretAccessKey, o.SecretAccessKey) && eq(k.SessionToken, o.SessionToken)
}

// errBadItem is what a stored item that does not read as a key pair says:
// never its bytes.
var errBadItem = errors.New("the secret store item is not an AWS key pair ferrybox wrote")

// ErrNoKeys means the secret store has no key pair for the profile.
var ErrNoKeys = errors.New("no AWS keys in the secret store for this profile")

// ReadKeys reads profile's key pair from st. The bytes from the store are
// wiped; the strings returned cannot be.
func ReadKeys(st store.Store, profile string) (StaticKeys, error) {
	b, err := st.Get(KeysID(profile))
	if errors.Is(err, store.ErrNotFound) {
		return StaticKeys{}, fmt.Errorf("%w (%s)", ErrNoKeys, profile)
	}
	if err != nil {
		return StaticKeys{}, err
	}
	defer store.Wipe(b)
	var k StaticKeys
	if json.Unmarshal(b, &k) != nil || k.check() != nil {
		return StaticKeys{}, errBadItem
	}
	if k.Profile != profile {
		return StaticKeys{}, fmt.Errorf("%w: it is for another profile", errBadItem)
	}
	return k, nil
}

// CredentialProcessOutput is what `ferrybox aws credentials` prints: the
// JSON the AWS CLI and SDKs read from a credential_process.
func CredentialProcessOutput(k StaticKeys) ([]byte, error) {
	return json.Marshal(struct {
		Version         int
		AccessKeyID     string `json:"AccessKeyId"`
		SecretAccessKey string
		SessionToken    string `json:",omitempty"`
	}{1, k.AccessKeyID, k.SecretAccessKey, k.SessionToken})
}

// MaskKeyID shows an access key id's first and last four characters:
// AKIA…WXYZ. A short one is shown as "…" only.
func MaskKeyID(id string) string {
	if len(id) < 12 {
		return "…"
	}
	return id[:4] + "…" + id[len(id)-4:]
}

// CredentialCommand is how a credential_process line runs ferrybox.
type CredentialCommand struct {
	// Binary is the absolute path of the ferrybox to run: one that stays
	// where it is (Homebrew's opt path, not its Cellar path).
	Binary string
	// Flags go after "aws credentials": -namespace when this ferrybox runs
	// in a namespace other than its build's, -store file -workspace <dir>
	// when the secret store is the file backend.
	Flags []string
}

// NewCredentialCommand is the command for binary, reading the store st of
// the workspace in wsDir.
func NewCredentialCommand(binary string, st store.Store, wsDir string) CredentialCommand {
	c := CredentialCommand{Binary: binary}
	if ns.Overridden() {
		c.Flags = append(c.Flags, "-namespace", ns.Name())
	}
	if st != nil && st.Backend() == "file" {
		c.Flags = append(c.Flags, "-store", "file", "-workspace", wsDir)
	}
	return c
}

// StableSelf is the ferrybox a credential_process line should run: this
// executable with symlinks resolved, mapped to Homebrew's opt path
// (setup.Self). A go run binary, which goes away, is refused.
func StableSelf() (string, error) {
	p, err := setup.Self()
	if err != nil {
		return "", err
	}
	if strings.Contains(p, "/go-build") {
		return "", fmt.Errorf("%s is a temporary go run binary; build or install ferrybox first", p)
	}
	return p, nil
}

// Line is the credential_process value for profile.
func (c CredentialCommand) Line(profile string) string {
	words := []string{quotePath(c.Binary), "aws", "credentials"}
	for _, f := range c.Flags {
		words = append(words, shellWord(f))
	}
	if strings.HasPrefix(profile, "-") {
		words = append(words, "--")
	}
	return strings.Join(append(words, shellWord(profile)), " ")
}

var plainWordRE = regexp.MustCompile(`^[A-Za-z0-9_./:@%+=,-]+$`)

// shellWord quotes s for both readers of a credential_process: Python's
// shlex (botocore) and sh -c (the Go and JavaScript SDKs).
func shellWord(s string) string {
	if plainWordRE.MatchString(s) {
		return s
	}
	return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'"
}

// quotePath double-quotes a path when that needs no escapes, else
// single-quotes it.
func quotePath(p string) string {
	if !strings.ContainsAny(p, "\"\\$`!") {
		return `"` + p + `"`
	}
	return shellWord(p)
}

// CredentialProcessProfile reports which profile a credential_process
// value reads with `ferrybox aws credentials`, if it does.
func CredentialProcessProfile(value string) (string, bool) {
	words, ok := shlexSplit(value)
	if !ok || len(words) < 4 {
		return "", false
	}
	for i := 1; i+2 < len(words); i++ {
		if words[i] != "aws" || words[i+1] != "credentials" {
			continue
		}
		last := words[len(words)-1]
		if words[len(words)-2] != "--" && strings.HasPrefix(last, "-") {
			return "", false
		}
		return last, true
	}
	return "", false
}

// KeysPreview says what moving a profile's keys into the secret store, or
// back into the file, does. Nothing secret is in it.
type KeysPreview struct {
	Action  string `json:"action"` // "move" or "restore"
	Profile string `json:"profile"`
	// File is the file that holds the keys or the credential_process line.
	File string `json:"file"`
	// AccessKeyID is the pair's access key id, masked (AKIA…WXYZ).
	AccessKeyID string `json:"access_key_id,omitempty"`
	// SessionToken: the pair has a session token (temporary keys).
	SessionToken bool `json:"session_token,omitempty"`
	// CredentialProcess is the line a move writes, or a restore removes.
	CredentialProcess string `json:"credential_process,omitempty"`
	// BackupDir is where the backup of File goes.
	BackupDir string `json:"backup_dir"`
	// Store names the secret store backend ("keychain", "file") and whether
	// it encrypts.
	Store          string `json:"store"`
	StoreEncrypted bool   `json:"store_encrypted"`
	// Reuse: the store already holds this very pair (an earlier move that
	// did not get to write the file); it is used as it is.
	Reuse   bool            `json:"reuse,omitempty"`
	Diff    string          `json:"diff"`
	Changes []SectionChange `json:"changes"`
	// Warnings are for the user to read before confirming.
	Warnings []string `json:"warnings"`
	// Blocked says why it cannot be done; nothing else needs reading then.
	Blocked string `json:"blocked,omitempty"`
	Confirm string `json:"confirm,omitempty"`
}

// KeysResult is what a move or a restore did.
type KeysResult struct {
	Done              bool   `json:"done"`
	Action            string `json:"action"`
	Profile           string `json:"profile"`
	File              string `json:"file"`
	Summary           string `json:"summary"`
	CredentialProcess string `json:"credential_process,omitempty"`
	Backup            string `json:"backup,omitempty"`
	History           string `json:"history,omitempty"`
	// Warnings are steps after the write that failed or need a look.
	Warnings []string `json:"warnings,omitempty"`
}

// Errors of a move or a restore.
var (
	// ErrNoProfile: neither file has the profile.
	ErrNoProfile = errors.New("no such AWS profile")
	// ErrKeysBlocked: the preview says why it cannot be done.
	ErrKeysBlocked = errors.New("cannot be done now")
	// ErrKeysInUse: forgetting keys a profile still reads through ferrybox.
	ErrKeysInUse = errors.New("the profile still gets its keys from ferrybox")
)

// KeyMover moves profiles' static keys between the AWS files and the
// secret store.
type KeyMover struct {
	Paths Paths
	Store store.Store
	// Command is what a move writes; Binary "" blocks a move (CommandErr
	// says why).
	Command    CredentialCommand
	CommandErr error
	// Now is the clock for backups and history; nil is time.Now.
	Now func() time.Time
}

func (m *KeyMover) now() time.Time {
	if m.Now != nil {
		return m.Now()
	}
	return time.Now()
}

// storeName is how messages name the store: "the Keychain" or "ferrybox's
// secret store".
func storeName(st store.Store) string {
	if st != nil && st.Backend() == "keychain" {
		return "the Keychain"
	}
	return "ferrybox's secret store"
}

// keySettings are the settings of a key pair, in the order a restore
// writes them.
var keySettings = []string{"aws_access_key_id", "aws_secret_access_key", "aws_session_token", "aws_security_token"}

// keysPlan is a move or a restore worked out against the files as read.
type keysPlan struct {
	c      *Config
	file   *File // c.Config or c.Credentials
	edited *File
	keys   StaticKeys
	p      KeysPreview
}

func (m *KeyMover) newPreview(action, profile string) KeysPreview {
	p := KeysPreview{Action: action, Profile: profile, BackupDir: m.Paths.BackupDir(),
		Changes: []SectionChange{}, Warnings: []string{}}
	if m.Store != nil {
		p.Store, p.StoreEncrypted = m.Store.Backend(), m.Store.Encrypted()
	}
	return p
}

// keySections are the sections of profile in c (credentials file first)
// that hold a key setting, and those with a credential_process.
func keySections(c *Config, profile string) (keys, process []*File) {
	for _, f := range []*File{c.Credentials, c.Config} {
		s := f.Profile(profile)
		if s == nil {
			continue
		}
		if _, ok := s.Get("aws_access_key_id"); ok {
			keys = append(keys, f)
		} else if _, ok := s.Get("aws_secret_access_key"); ok {
			keys = append(keys, f)
		}
		if _, ok := s.Get("credential_process"); ok {
			process = append(process, f)
		}
	}
	return keys, process
}

// repeated names a setting of s that appears more than once among keys.
func repeated(s *Section, keys ...string) string {
	n := map[string]int{}
	for _, st := range s.Settings {
		n[st.Key]++
	}
	for _, k := range keys {
		if n[k] > 1 {
			return k
		}
	}
	return ""
}

func (m *KeyMover) planMove(profile string) (*keysPlan, error) {
	c, err := Load(m.Paths)
	if err != nil {
		return nil, err
	}
	pr, ok := c.Profile(profile)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrNoProfile, profile)
	}
	pl := &keysPlan{c: c, p: m.newPreview("move", profile)}
	p := &pl.p
	keyFiles, procFiles := keySections(c, profile)
	switch {
	case len(keyFiles) == 0 && pr.Keys == KeysFerrybox:
		p.Blocked = "The keys of " + profile + " are in " + storeName(m.Store) + " already: its credential_process runs ferrybox."
		return pl, nil
	case len(keyFiles) == 0:
		p.Blocked = "Profile " + profile + " has no access keys in " + c.Credentials.Path + " or " + c.Config.Path + "."
		return pl, nil
	case len(keyFiles) > 1:
		p.Blocked = "Profile " + profile + " has keys in both " + c.Credentials.Path + " and " + c.Config.Path + "; keep them in one file, then try again."
		return pl, nil
	case len(procFiles) > 0:
		p.Blocked = "Profile " + profile + " has a credential_process already; ferrybox moves only keys the profile uses directly."
		return pl, nil
	case pr.Kind == KindSSO || pr.Kind == KindRole:
		p.Blocked = "Profile " + profile + " gets its credentials through " + map[string]string{KindSSO: "SSO", KindRole: "a role (role_arn)"}[pr.Kind] +
			"; ferrybox moves only keys the profile uses directly."
		return pl, nil
	}
	pl.file = keyFiles[0]
	p.File = pl.file.Path
	sec := pl.file.Profile(profile)
	if k := repeated(sec, keySettings...); k != "" {
		p.Blocked = fmt.Sprintf("%s is set more than once in [%s] of %s; remove one first.", k, sec.Header, pl.file.Path)
		return pl, nil
	}
	pl.keys.Profile = profile
	pl.keys.AccessKeyID, _ = sec.Get("aws_access_key_id")
	pl.keys.SecretAccessKey, _ = sec.Get("aws_secret_access_key")
	pl.keys.SessionToken, _ = sec.Get("aws_session_token")
	if pl.keys.SessionToken == "" {
		pl.keys.SessionToken, _ = sec.Get("aws_security_token")
	}
	if err := pl.keys.check(); err != nil {
		p.Blocked = fmt.Sprintf("The keys of %s in %s cannot be moved: %v.", profile, pl.file.Path, err)
		return pl, nil
	}
	p.AccessKeyID = MaskKeyID(pl.keys.AccessKeyID)
	p.SessionToken = pl.keys.SessionToken != ""
	if m.Store == nil {
		return nil, errors.New("no secret store")
	}
	if m.Command.Binary == "" {
		why := "the path of this ferrybox is not known"
		if m.CommandErr != nil {
			why = m.CommandErr.Error()
		}
		p.Blocked = "ferrybox cannot write a credential_process that runs itself: " + why + "."
		return pl, nil
	}
	have, err := ReadKeys(m.Store, profile)
	switch {
	case errors.Is(err, ErrNoKeys):
	case errors.Is(err, errBadItem):
		p.Blocked = fmt.Sprintf("%s has an item for %s (%s) that is not a key pair ferrybox wrote; remove it with %s, then try again.",
			capital(storeName(m.Store)), profile, KeysID(profile), cli.Command("aws", "keys", "forget", profile))
		return pl, nil
	case err != nil:
		return nil, fmt.Errorf("reading %s: %w", storeName(m.Store), err)
	case have.same(pl.keys):
		p.Reuse = true
	default:
		p.Blocked = fmt.Sprintf("%s already holds other keys for %s (%s). Remove them with %s, then try again.",
			capital(storeName(m.Store)), profile, MaskKeyID(have.AccessKeyID), cli.Command("aws", "keys", "forget", profile))
		return pl, nil
	}

	p.CredentialProcess = m.Command.Line(profile)
	pl.edited = pl.file.Clone()
	if err := pl.edited.Set(sec.Header, "credential_process", p.CredentialProcess); err != nil {
		return nil, err
	}
	for _, k := range keySettings {
		pl.edited.Unset(sec.Header, k)
	}
	p.Diff = Diff(pl.file, pl.edited)
	p.Changes = SemanticDiff(pl.file, pl.edited)

	p.Warnings = append(p.Warnings,
		"Tools that read "+pl.file.Path+" themselves, rather than through the AWS CLI or an AWS SDK, will no longer find these keys.",
		"The AWS CLI runs "+m.Command.Binary+" each time it needs the keys: keep ferrybox installed there.")
	if users := sourceUsers(c, profile); len(users) > 0 {
		p.Warnings = append(p.Warnings, "Profiles "+strings.Join(users, ", ")+" use these keys through source_profile; the AWS CLI v2 and current SDKs follow a credential_process there, old tools may not.")
	}
	if p.SessionToken {
		p.Warnings = append(p.Warnings, "These keys include a session token, so they expire; moving temporary keys rarely helps.")
	}
	if w := store.Warning(m.Store); w != "" {
		p.Warnings = append(p.Warnings, capital(w))
	}
	if ns.Name() != ns.Release {
		p.Warnings = append(p.Warnings, "This is the "+ns.Name()+" build: the line runs this build's binary and reads its own secret store items ("+store.Service+").")
	}
	p.Warnings = append(p.Warnings, "The backup in "+p.BackupDir+" keeps the keys in plaintext (readable only by you) until it is pruned; reverting the move needs it.")
	p.Confirm = keysToken(p, pl.file.Bytes(), pl.keys.AccessKeyID)
	return pl, nil
}

// sourceUsers are the profiles whose source_profile is profile.
func sourceUsers(c *Config, profile string) []string {
	var out []string
	for _, p := range c.Profiles() {
		for _, s := range []*Section{p.Config, p.Credentials} {
			if s == nil {
				continue
			}
			if v, _ := s.Get("source_profile"); v == profile && p.Name != profile {
				out = append(out, p.Name)
				break
			}
		}
	}
	return out
}

func capital(s string) string {
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:]
}

// keysToken ties a confirm to what the preview showed: the action, the
// profile, the file's bytes, the line and the key id (hashed).
func keysToken(p *KeysPreview, file []byte, keyID string) string {
	v := struct {
		Action, Profile, File, Line, Key, Store string
		Reuse                                   bool
	}{p.Action, p.Profile, hashOf(file), p.CredentialProcess, hashOf([]byte(keyID)), p.Store, p.Reuse}
	b, _ := json.Marshal(v)
	h := sha256.Sum256(append([]byte("aws-keys\x00"), b...))
	return hex.EncodeToString(h[:12])
}

// PreviewMove says what moving profile's keys into the store does.
func (m *KeyMover) PreviewMove(profile string) (KeysPreview, error) {
	pl, err := m.planMove(profile)
	if err != nil {
		return KeysPreview{}, err
	}
	return pl.p, nil
}

// Move moves profile's keys into the store, if confirm is the token of
// the preview of what it does now. In order: the pair goes into the store
// (an item that holds this very pair is used as it is; one that holds
// another is refused), it is read back and compared, and only then is the
// file rewritten (backup and history entry). If the write fails the store
// item stays: it is harmless, and the next try uses it. On ErrStale or
// ErrKeysBlocked the preview returned is the fresh one.
func (m *KeyMover) Move(profile, confirm string) (KeysResult, KeysPreview, error) {
	pl, err := m.planMove(profile)
	if err != nil {
		return KeysResult{}, KeysPreview{}, err
	}
	p := pl.p
	if p.Blocked != "" {
		return KeysResult{}, p, fmt.Errorf("%w: %s", ErrKeysBlocked, p.Blocked)
	}
	if confirm == "" || confirm != p.Confirm {
		return KeysResult{}, p, ErrStale
	}
	where := storeName(m.Store)
	id := KeysID(profile)
	if !p.Reuse {
		data, err := json.Marshal(pl.keys)
		if err != nil {
			return KeysResult{}, p, err
		}
		err = m.Store.Put(id, data)
		store.Wipe(data)
		if errors.Is(err, store.ErrExists) {
			// Made since the preview: fine if it holds this pair.
			if have, rerr := ReadKeys(m.Store, profile); rerr != nil || !have.same(pl.keys) {
				return KeysResult{}, p, fmt.Errorf("%s has other keys for %s since the preview; nothing was written to %s", where, profile, pl.file.Path)
			}
		} else if err != nil {
			return KeysResult{}, p, fmt.Errorf("storing the keys in %s: %w; nothing was written to %s", where, err, pl.file.Path)
		}
	}
	got, err := ReadKeys(m.Store, profile)
	if err != nil || !got.same(pl.keys) {
		why := "they read back different"
		if err != nil {
			why = err.Error()
		}
		return KeysResult{}, p, fmt.Errorf("the keys could not be read back from %s (%s); nothing was written to %s, and the item %s stays (%s removes it)",
			where, why, pl.file.Path, id, cli.Command("aws", "keys", "forget", profile))
	}
	summary := "Moved the keys of profile " + profile + " to " + where
	saved, err := pl.c.SaveChange(pl.edited, m.now(), Change{Action: "keys.move", Summary: summary, KeysProfile: profile})
	if err != nil {
		return KeysResult{}, p, fmt.Errorf("%w (the keys are in %s too, which is harmless: moving again uses them)", err, where)
	}
	res := KeysResult{Done: true, Action: "move", Profile: profile, File: pl.file.Path, Summary: summary,
		CredentialProcess: p.CredentialProcess, Backup: saved.Backup}
	if saved.Entry != nil {
		res.History = saved.Entry.ID
	}
	if saved.HistoryErr != nil {
		res.Warnings = append(res.Warnings, "not added to the history: "+saved.HistoryErr.Error())
	}
	if saved.Backup != "" {
		res.Warnings = append(res.Warnings, "The backup "+saved.Backup+" still holds the keys in plaintext; delete it once the profile works, if you will not revert.")
	}
	return res, p, nil
}

func (m *KeyMover) planRestore(profile string) (*keysPlan, error) {
	c, err := Load(m.Paths)
	if err != nil {
		return nil, err
	}
	pr, ok := c.Profile(profile)
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrNoProfile, profile)
	}
	pl := &keysPlan{c: c, p: m.newPreview("restore", profile)}
	p := &pl.p
	keyFiles, procFiles := keySections(c, profile)
	if pr.Keys != KeysFerrybox || len(procFiles) != 1 {
		p.Blocked = "Profile " + profile + " does not get its keys from ferrybox."
		return pl, nil
	}
	if len(keyFiles) > 0 {
		p.Blocked = "Profile " + profile + " has keys in " + keyFiles[0].Path + " already; remove them or its credential_process first."
		return pl, nil
	}
	pl.file = procFiles[0]
	p.File = pl.file.Path
	sec := pl.file.Profile(profile)
	p.CredentialProcess, _ = sec.Get("credential_process")
	if k := repeated(sec, "credential_process"); k != "" {
		p.Blocked = fmt.Sprintf("%s is set more than once in [%s] of %s; remove one first.", k, sec.Header, pl.file.Path)
		return pl, nil
	}
	if m.Store == nil {
		return nil, errors.New("no secret store")
	}
	k, err := ReadKeys(m.Store, profile)
	switch {
	case errors.Is(err, ErrNoKeys):
		p.Blocked = capital(storeName(m.Store)) + " has no keys for " + profile + " (" + KeysID(profile) + "), so there is nothing to put back."
		return pl, nil
	case errors.Is(err, errBadItem):
		p.Blocked = fmt.Sprintf("The item for %s in %s does not read as a key pair.", profile, storeName(m.Store))
		return pl, nil
	case err != nil:
		return nil, fmt.Errorf("reading %s: %w", storeName(m.Store), err)
	}
	pl.keys = k
	p.AccessKeyID = MaskKeyID(k.AccessKeyID)
	p.SessionToken = k.SessionToken != ""
	pl.edited = pl.file.Clone()
	for _, kv := range [][2]string{{"aws_access_key_id", k.AccessKeyID}, {"aws_secret_access_key", k.SecretAccessKey}, {"aws_session_token", k.SessionToken}} {
		if kv[1] == "" {
			continue
		}
		if err := pl.edited.Set(sec.Header, kv[0], kv[1]); err != nil {
			return nil, errors.New("the stored keys cannot be written into the file")
		}
	}
	pl.edited.Unset(sec.Header, "credential_process")
	p.Diff = Diff(pl.file, pl.edited)
	p.Changes = SemanticDiff(pl.file, pl.edited)
	p.Warnings = append(p.Warnings,
		"The keys go back into "+pl.file.Path+" in plaintext.",
		"Once they are written and read back, ferrybox deletes them from "+storeName(m.Store)+".")
	p.Confirm = keysToken(p, pl.file.Bytes(), k.AccessKeyID)
	return pl, nil
}

// PreviewRestore says what putting profile's keys back into its file does.
func (m *KeyMover) PreviewRestore(profile string) (KeysPreview, error) {
	pl, err := m.planRestore(profile)
	if err != nil {
		return KeysPreview{}, err
	}
	return pl.p, nil
}

// Restore writes profile's keys from the store back into the file in
// place of its credential_process (backup and history entry), reads the
// file again, and only when it holds the pair deletes the store item.
func (m *KeyMover) Restore(profile, confirm string) (KeysResult, KeysPreview, error) {
	pl, err := m.planRestore(profile)
	if err != nil {
		return KeysResult{}, KeysPreview{}, err
	}
	p := pl.p
	if p.Blocked != "" {
		return KeysResult{}, p, fmt.Errorf("%w: %s", ErrKeysBlocked, p.Blocked)
	}
	if confirm == "" || confirm != p.Confirm {
		return KeysResult{}, p, ErrStale
	}
	summary := "Put the keys of profile " + profile + " back in " + pl.file.Path
	saved, err := pl.c.SaveChange(pl.edited, m.now(), Change{Action: "keys.restore", Summary: summary, KeysProfile: profile})
	if err != nil {
		return KeysResult{}, p, err
	}
	res := KeysResult{Done: true, Action: "restore", Profile: profile, File: pl.file.Path, Summary: summary, Backup: saved.Backup}
	if saved.Entry != nil {
		res.History = saved.Entry.ID
	}
	if saved.HistoryErr != nil {
		res.Warnings = append(res.Warnings, "not added to the history: "+saved.HistoryErr.Error())
	}
	if !m.fileHolds(profile, pl.keys) {
		res.Warnings = append(res.Warnings, "the keys did not read back from "+pl.file.Path+", so they stay in "+storeName(m.Store)+" too")
		return res, p, nil
	}
	if err := m.Store.Delete(KeysID(profile)); err != nil && !errors.Is(err, store.ErrNotFound) {
		res.Warnings = append(res.Warnings, "the keys are back in the file, but could not be deleted from "+storeName(m.Store)+": "+err.Error())
	}
	return res, p, nil
}

// fileHolds reports whether the files, read again, give profile the pair k.
func (m *KeyMover) fileHolds(profile string, k StaticKeys) bool {
	c, err := Load(m.Paths)
	if err != nil {
		return false
	}
	keyFiles, procFiles := keySections(c, profile)
	if len(keyFiles) != 1 || len(procFiles) != 0 {
		return false
	}
	s := keyFiles[0].Profile(profile)
	got := StaticKeys{Profile: profile}
	got.AccessKeyID, _ = s.Get("aws_access_key_id")
	got.SecretAccessKey, _ = s.Get("aws_secret_access_key")
	got.SessionToken, _ = s.Get("aws_session_token")
	return got.same(k)
}

// Forget deletes profile's keys from the store, unless the profile still
// reads them through ferrybox (ErrKeysInUse). It returns the masked key id
// of what it deleted.
func (m *KeyMover) Forget(profile string) (string, error) {
	c, err := Load(m.Paths)
	if err != nil {
		return "", err
	}
	if pr, ok := c.Profile(profile); ok && pr.Keys == KeysFerrybox {
		return "", fmt.Errorf("%w: put them back first (%s)", ErrKeysInUse, cli.Command("aws", "keys", "restore", profile))
	}
	masked := "…"
	if k, err := ReadKeys(m.Store, profile); err == nil {
		masked = MaskKeyID(k.AccessKeyID)
	} else if errors.Is(err, ErrNoKeys) {
		return "", err
	}
	if err := m.Store.Delete(KeysID(profile)); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return "", fmt.Errorf("%w (%s)", ErrNoKeys, profile)
		}
		return "", err
	}
	return masked, nil
}

// HasKeys reports whether the store holds a key pair for profile.
func HasKeys(st store.Store, profile string) (bool, error) {
	_, err := ReadKeys(st, profile)
	switch {
	case err == nil:
		return true, nil
	case errors.Is(err, ErrNoKeys):
		return false, nil
	case errors.Is(err, errBadItem):
		return true, nil
	}
	return false, err
}
