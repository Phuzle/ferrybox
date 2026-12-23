package keys

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"golang.org/x/crypto/ssh"

	"github.com/Phuzle/ferrybox/internal/keys/store"
)

// Manager generates, imports, lists and removes keys. Private keys go to
// Store (or a 0600 file when asked); metadata goes to Repo.
type Manager struct {
	Store store.Store
	Repo  Repo
	// SSHDir is the user's ~/.ssh, scanned by Found and never written to
	// except under FileDir.
	SSHDir string
	// FileDir holds keys kept as files (InFile): ~/.ssh/<namespace>/keys.
	FileDir string
	Now     func() time.Time // defaults to time.Now
	Rand    io.Reader        // defaults to crypto/rand
}

// NewManager returns a Manager for the user whose home folder is home.
func NewManager(st store.Store, repo Repo, home string) *Manager {
	ssh := filepath.Join(home, ".ssh")
	return &Manager{Store: st, Repo: repo, SSHDir: ssh, FileDir: filepath.Join(SSHDir(home), "keys")}
}

func (m *Manager) now() time.Time {
	if m.Now != nil {
		return m.Now().UTC()
	}
	return time.Now().UTC()
}

// secret ids in the store
func privateID(id string) string    { return "key:" + id }
func passphraseID(id string) string { return "passphrase:" + id }

var nameRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._@+-]{0,63}$`)

// ValidName reports whether s can name a key: 1 to 64 letters, digits and
// . _ @ + -, starting with a letter or digit.
func ValidName(s string) bool { return nameRe.MatchString(s) }

// NewRequest says what key to make.
type NewRequest struct {
	Name       string // "" picks id_<type>, made unique
	Type       Type   // "" means Ed25519
	Bits       int    // 0 means the type's default
	Comment    string
	Passphrase []byte // encrypts the private key; kept in the store
	// File writes the private key to FileDir (0600) instead of the store,
	// for tools that read key files.
	File bool
	// Resident, Stdin, Stdout, Stderr: for security keys, see
	// SecurityKeyRequest.
	Resident       bool
	Stdin          io.Reader
	Stdout, Stderr io.Writer
}

// New makes a key and records it.
func (m *Manager) New(ctx context.Context, req NewRequest) (Key, error) {
	t := req.Type
	if t == "" {
		t = Ed25519
	}
	bits, err := CheckBits(t, req.Bits)
	if err != nil {
		return Key{}, err
	}
	name, err := m.pickName(req.Name, "id_"+strings.ReplaceAll(string(t), "-", "_"))
	if err != nil {
		return Key{}, err
	}
	if t.SecurityKey() {
		if len(req.Passphrase) > 0 {
			return Key{}, fmt.Errorf("%w: a passphrase on a security key's handle (the device guards the key; use its PIN)", ErrUnsupported)
		}
		if req.File {
			return Key{}, fmt.Errorf("%w: -file with a security key", ErrUnsupported)
		}
		res, err := GenerateSecurityKey(ctx, SecurityKeyRequest{
			Type: t, Comment: req.Comment, Resident: req.Resident,
			Stdin: req.Stdin, Stdout: req.Stdout, Stderr: req.Stderr,
		})
		if err != nil {
			return Key{}, err
		}
		pub, comment, err := ParsePublic(res.Public)
		if err != nil {
			return Key{}, err
		}
		k, err := m.newKey(pub, name, comment, OnSecurityKey)
		if err != nil {
			return Key{}, err
		}
		return m.save(k, res.Handle, nil)
	}
	g, err := Generate(m.Rand, t, bits, req.Comment, req.Passphrase)
	if err != nil {
		return Key{}, err
	}
	loc := InStore
	if req.File {
		loc = InFile
	}
	k, err := m.newKey(g.Pub, name, req.Comment, loc)
	if err != nil {
		return Key{}, err
	}
	k.Encrypted = len(req.Passphrase) > 0
	defer store.Wipe(g.PEM)
	return m.save(k, g.PEM, req.Passphrase)
}

// ImportRequest says what to import. Path is a private key file (OpenSSH or
// PEM) or a .pub file; the file is read and left where it is.
type ImportRequest struct {
	Path       string
	Name       string // "" uses the file's name, made unique
	Comment    string // "" uses the comment in the key or the .pub next to it
	Passphrase []byte // needed for an encrypted private key; kept in the store
}

// Import copies a key into ferrybox. A private key goes into the store, with
// its passphrase; a .pub on its own is recorded as a public key only
// (Location PublicOnly pointing at that file), useful to install on servers.
func (m *Manager) Import(ctx context.Context, req ImportRequest) (Key, error) {
	data, err := readKeyFile(req.Path)
	if err != nil {
		return Key{}, fmt.Errorf("keys: import: %w", err)
	}
	defer store.Wipe(data)
	// Sibling .pub: its comment, and the public key of a security key or an
	// encrypted PEM key that cannot be read otherwise.
	pubData, _ := readKeyFile(req.Path + ".pub")
	return m.ImportData(ctx, ImportDataRequest{Data: data, PubData: pubData, FileName: filepath.Base(req.Path),
		Name: req.Name, Comment: req.Comment, Passphrase: req.Passphrase, path: abs(req.Path)})
}

// ImportDataRequest is an import from bytes, e.g. a file dropped on the
// dashboard: Data is the key file, PubData the .pub next to it if any.
type ImportDataRequest struct {
	Data, PubData []byte
	FileName      string // the file's name, for the default name
	Name          string
	Comment       string
	Passphrase    []byte

	path string // the file it came from (Import)
}

// ImportData is Import from bytes. The key has no Path. Data is not kept
// or wiped; the caller wipes it.
func (m *Manager) ImportData(ctx context.Context, req ImportDataRequest) (Key, error) {
	data := req.Data
	if len(data) > store.MaxSecretSize || len(req.PubData) > store.MaxSecretSize {
		return Key{}, fmt.Errorf("%w: too large for a key", ErrNotAKey)
	}
	defName := strings.TrimSuffix(filepath.Base(firstNonEmpty(req.FileName, "imported")), ".pub")

	if !LooksPrivate(data) {
		pub, comment, err := ParsePublic(data)
		if err != nil {
			return Key{}, fmt.Errorf("%w: %s is neither a private key nor a public key", ErrNotAKey, firstNonEmpty(req.FileName, "the data"))
		}
		name, err := m.pickName(req.Name, defName)
		if err != nil {
			return Key{}, err
		}
		k, err := m.newKey(pub, name, firstNonEmpty(req.Comment, comment), PublicOnly)
		if err != nil {
			return Key{}, err
		}
		k.Path = req.path
		return m.save(k, nil, nil)
	}

	var sibPub ssh.PublicKey
	var sibComment string
	if len(req.PubData) > 0 {
		sibPub, sibComment, _ = ParsePublic(req.PubData)
	}

	var pub ssh.PublicKey
	loc := InStore
	encrypted := false
	if clear := firstPub(PublicFromPrivate(data), sibPub); clear != nil && isSecurityKey(clear) {
		// A security key handle: x/crypto cannot parse its private section,
		// and there is nothing to decrypt that ferrybox could use.
		pub, loc, encrypted = clear, OnSecurityKey, isEncrypted(data)
	} else {
		p, err := ParsePrivate(data, req.Passphrase)
		if err != nil {
			return Key{}, err
		}
		pub = p.Pub
		encrypted = isEncrypted(data)
	}
	if sibPub != nil && string(sibPub.Marshal()) != string(pub.Marshal()) {
		sibComment = "" // a .pub for another key
	}
	name, err := m.pickName(req.Name, defName)
	if err != nil {
		return Key{}, err
	}
	k, err := m.newKey(pub, name, firstNonEmpty(req.Comment, sibComment), loc)
	if err != nil {
		return Key{}, err
	}
	k.Path = req.path
	k.Encrypted = encrypted
	var pass []byte
	if encrypted {
		pass = req.Passphrase
	}
	return m.save(k, data, pass)
}

func (m *Manager) newKey(pub ssh.PublicKey, name, comment string, loc Location) (Key, error) {
	info, err := Describe(pub)
	if err != nil {
		return Key{}, err
	}
	if info.Type == RSA && info.Bits < RSAMinBits {
		return Key{}, fmt.Errorf("%w: RSA %d (ferrybox needs %d bits or more; make an Ed25519 key instead)", ErrWeakKey, info.Bits, RSAMinBits)
	}
	if old, err := m.Repo.Get(info.ID); err == nil {
		return Key{}, fmt.Errorf("%w: this key is already in ferrybox as %q", ErrExists, old.Name)
	}
	comment = oneLine(comment)
	return Key{
		ID: info.ID, Name: name, Type: info.Type, Bits: info.Bits,
		Fingerprint: info.Fingerprint, Comment: comment,
		PublicKey: AuthorizedLine(pub, comment),
		Created:   m.now(), Location: loc, Hosts: []string{},
	}, nil
}

// save writes the private key (where k.Location says) and the passphrase,
// then the metadata; on failure it undoes what it wrote.
func (m *Manager) save(k Key, private, passphrase []byte) (Key, error) {
	var undo []func()
	fail := func(err error) (Key, error) {
		for i := len(undo) - 1; i >= 0; i-- {
			undo[i]()
		}
		return Key{}, err
	}
	switch {
	case private == nil:
	case k.Location == InFile:
		path, err := m.writeKeyFile(k, private)
		if err != nil {
			return fail(err)
		}
		k.Path = path
		undo = append(undo, func() { os.Remove(path); os.Remove(path + ".pub") })
	default:
		if err := m.Store.Put(privateID(k.ID), private); err != nil {
			return fail(fmt.Errorf("keys: store private key: %w", err))
		}
		undo = append(undo, func() { m.Store.Delete(privateID(k.ID)) })
	}
	if len(passphrase) > 0 {
		if err := m.Store.Put(passphraseID(k.ID), passphrase); err != nil {
			return fail(fmt.Errorf("keys: store passphrase: %w", err))
		}
		undo = append(undo, func() { m.Store.Delete(passphraseID(k.ID)) })
	}
	if err := m.Repo.Add(k); err != nil {
		return fail(err)
	}
	return k, nil
}

// writeKeyFile writes FileDir/<name> (0600) and <name>.pub, refusing to
// replace a file that is already there.
func (m *Manager) writeKeyFile(k Key, private []byte) (string, error) {
	if err := os.MkdirAll(m.FileDir, 0o700); err != nil {
		return "", err
	}
	path := filepath.Join(m.FileDir, k.Name)
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return "", fmt.Errorf("keys: write key file: %w", err)
	}
	_, werr := f.Write(private)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	if werr == nil {
		werr = writeNew(path+".pub", []byte(k.PublicKey+"\n"), 0o644)
	}
	if werr != nil {
		os.Remove(path)
		return "", fmt.Errorf("keys: write key file: %w", werr)
	}
	return path, nil
}

// pickName checks want, or makes def unique when want is empty.
func (m *Manager) pickName(want, def string) (string, error) {
	keys, err := m.Repo.List()
	if err != nil {
		return "", err
	}
	taken := map[string]bool{}
	for _, k := range keys {
		taken[k.Name] = true
	}
	if want != "" {
		if !ValidName(want) {
			return "", fmt.Errorf("%w %q: use letters, digits and . _ @ + - (at most 64)", ErrInvalidName, want)
		}
		if taken[want] {
			return "", fmt.Errorf("%w: %q", ErrNameTaken, want)
		}
		return want, nil
	}
	def = sanitizeName(def)
	name := def
	for i := 2; taken[name]; i++ {
		name = fmt.Sprintf("%s-%d", def, i)
	}
	return name, nil
}

func sanitizeName(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', strings.ContainsRune("._@+-", r):
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	out := strings.TrimLeft(b.String(), "._@+-")
	if len(out) > 58 {
		out = out[:58]
	}
	if out == "" {
		out = "key"
	}
	return out
}

// List returns ferrybox's keys, sorted by name, hidden ones included (with
// Hidden set).
func (m *Manager) List() ([]Key, error) {
	list, err := m.Repo.List()
	if err != nil {
		return nil, err
	}
	return list, m.markHidden(list)
}

// Resolve finds a key by name, ID, fingerprint ("SHA256:…" or without the
// prefix) or a unique ID prefix of at least 4 characters.
func (m *Manager) Resolve(ref string) (Key, error) {
	ref = strings.TrimSpace(ref)
	if ref == "" {
		return Key{}, fmt.Errorf("%w: empty name", ErrNotFound)
	}
	keys, err := m.List()
	if err != nil {
		return Key{}, err
	}
	fp := ref
	if !strings.HasPrefix(fp, "SHA256:") {
		fp = "SHA256:" + fp
	}
	for _, k := range keys {
		if k.Name == ref || k.ID == ref || k.Fingerprint == fp {
			return k, nil
		}
	}
	var hits []Key
	if len(ref) >= 4 {
		for _, k := range keys {
			if strings.HasPrefix(k.ID, strings.ToLower(ref)) {
				hits = append(hits, k)
			}
		}
	}
	switch len(hits) {
	case 1:
		return hits[0], nil
	case 0:
		return Key{}, fmt.Errorf("%w: %q", ErrNotFound, ref)
	}
	return Key{}, fmt.Errorf("%w: %q", ErrAmbiguous, ref)
}

// FoundKey is a key in ~/.ssh, with the ferrybox key it matches if any.
type FoundKey struct {
	Found
	Imported string `json:"imported,omitempty"` // the ferrybox key's name
	Hidden   bool   `json:"hidden"`             // see HiddenKey
}

// Found lists the keys in SSHDir (not FileDir, which holds ferrybox's own
// file keys) without moving them, and says which are already in ferrybox.
func (m *Manager) Found() ([]FoundKey, error) {
	found, err := Scan(m.SSHDir)
	if err != nil {
		return nil, err
	}
	keys, err := m.Repo.List()
	if err != nil {
		return nil, err
	}
	byID := map[string]string{}
	for _, k := range keys {
		byID[k.ID] = k.Name
	}
	hidden, err := m.hiddenSet()
	if err != nil {
		return nil, err
	}
	out := make([]FoundKey, 0, len(found))
	for _, f := range found {
		out = append(out, FoundKey{Found: f, Imported: byID[f.ID], Hidden: hidden[f.Fingerprint]})
	}
	return out, nil
}

// PrivatePEM returns the key's private key file as stored (encrypted if it
// was) and its passphrase, if one is kept. Callers should store.Wipe both.
// Keys with only a public half return ErrNoPrivateKey.
func (m *Manager) PrivatePEM(k Key) (pem, passphrase []byte, err error) {
	switch k.Location {
	case PublicOnly:
		return nil, nil, fmt.Errorf("%w: %q is a public key only", ErrNoPrivateKey, k.Name)
	case InFile:
		pem, err = os.ReadFile(k.Path)
	default:
		pem, err = m.Store.Get(privateID(k.ID))
	}
	if err != nil {
		return nil, nil, fmt.Errorf("keys: read private key of %q: %w", k.Name, err)
	}
	if k.Encrypted {
		passphrase, err = m.Store.Get(passphraseID(k.ID))
		if err != nil && !errors.Is(err, store.ErrNotFound) {
			store.Wipe(pem)
			return nil, nil, fmt.Errorf("keys: read passphrase of %q: %w", k.Name, err)
		}
	}
	return pem, passphrase, nil
}

// Export returns the key's private key in OpenSSH format. With decrypt false
// it is exactly what ferrybox holds (passphrase protected if the key is);
// with decrypt true an encrypted key is written out without its passphrase.
// Security keys export their handle, which only works with the device.
func (m *Manager) Export(k Key, decrypt bool) ([]byte, error) {
	pem, pass, err := m.PrivatePEM(k)
	if err != nil {
		return nil, err
	}
	defer store.Wipe(pass)
	if !decrypt || !k.Encrypted || k.Location == OnSecurityKey {
		return pem, nil
	}
	defer store.Wipe(pem)
	p, err := ParsePrivate(pem, pass)
	if err != nil {
		return nil, err
	}
	return MarshalPrivate(p.Key, k.Comment, nil)
}

// Signer returns an ssh.Signer for the key, for the ferrybox agent.
// Security keys return ErrUnsupported: ssh signs with those itself.
func (m *Manager) Signer(k Key) (ssh.Signer, error) {
	if k.Location == OnSecurityKey {
		return nil, fmt.Errorf("%w: %q is on a security key", ErrUnsupported, k.Name)
	}
	pem, pass, err := m.PrivatePEM(k)
	if err != nil {
		return nil, err
	}
	defer store.Wipe(pem)
	defer store.Wipe(pass)
	p, err := ParsePrivate(pem, pass)
	if err != nil {
		return nil, err
	}
	return ssh.NewSignerFromSigner(p.Key)
}

// Remove deletes the key from ferrybox: the private key and passphrase in
// the store, its file under FileDir if it has one, then its metadata. Files
// a key was imported from are never touched.
//
// The secrets go first on purpose: if a step fails, the key is still listed
// and `ferrybox keys rm` can be run again (missing secrets are skipped),
// rather than leaving a secret in the store that nothing lists.
//
// A key in an active rotation is refused with ErrRotating before anything is
// deleted: a server may still let the user in with that key only.
func (m *Manager) Remove(k Key) error {
	other, err := m.Repo.Rotating(k.ID)
	if err != nil {
		return err
	}
	if other != "" {
		return fmt.Errorf("%w: %q and %q are in a rotation that is not finished; finish it, or cancel it if you no longer need it", ErrRotating, k.Name, other)
	}
	for _, id := range []string{privateID(k.ID), passphraseID(k.ID)} {
		if err := m.Store.Delete(id); err != nil && !errors.Is(err, store.ErrNotFound) {
			return fmt.Errorf("keys: remove %q from the store: %w", k.Name, err)
		}
	}
	if k.Location == InFile && k.Path != "" && filepath.Dir(k.Path) == filepath.Clean(m.FileDir) {
		for _, p := range []string{k.Path, k.Path + ".pub"} {
			if err := os.Remove(p); err != nil && !errors.Is(err, os.ErrNotExist) {
				return fmt.Errorf("keys: remove %s: %w", p, err)
			}
		}
	}
	return m.Repo.Delete(k.ID)
}

// readKeyFile reads a key file: a regular file (after following links, so
// no FIFOs or devices) of at most store.MaxSecretSize bytes.
func readKeyFile(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if !st.Mode().IsRegular() {
		return nil, fmt.Errorf("%s is not a regular file", path)
	}
	if st.Size() > store.MaxSecretSize {
		return nil, fmt.Errorf("%s is too large for a key (%d bytes)", path, st.Size())
	}
	data, err := io.ReadAll(io.LimitReader(f, store.MaxSecretSize+1))
	if err != nil {
		store.Wipe(data)
		return nil, err
	}
	if len(data) > store.MaxSecretSize {
		store.Wipe(data)
		return nil, fmt.Errorf("%s is too large for a key", path)
	}
	return data, nil
}

// writeNew writes a new file, refusing to replace one that exists.
func writeNew(path string, data []byte, perm os.FileMode) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, perm)
	if err != nil {
		return err
	}
	_, werr := f.Write(data)
	if cerr := f.Close(); werr == nil {
		werr = cerr
	}
	return werr
}

func firstPub(keys ...ssh.PublicKey) ssh.PublicKey {
	for _, k := range keys {
		if k != nil {
			return k
		}
	}
	return nil
}

func isSecurityKey(pub ssh.PublicKey) bool {
	t, _, err := typeAndBits(pub)
	return err == nil && t.SecurityKey()
}

func firstNonEmpty(s ...string) string {
	for _, v := range s {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func abs(p string) string {
	if a, err := filepath.Abs(p); err == nil {
		return a
	}
	return p
}
