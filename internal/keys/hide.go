package keys

import (
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
)

// wholeFingerprintRe is an OpenSSH SHA-256 fingerprint and nothing else:
// "SHA256:" and 43 unpadded base64 characters.
var wholeFingerprintRe = regexp.MustCompile(`^SHA256:[A-Za-z0-9+/]{43}$`)

// IsFingerprint reports whether s is a SHA-256 key fingerprint as ssh-keygen
// -l prints it ("SHA256:…").
func IsFingerprint(s string) bool { return wholeFingerprintRe.MatchString(s) }

// Hide hides a key from lists (display only: it still signs and stays on
// its hosts). ref is anything Resolve takes, a key file in SSHDir (its path
// or file name), or the "SHA256:…" fingerprint of a key ferrybox does not
// list at all (e.g. one in an org-managed agent). Hiding a hidden key
// again is not an error.
func (m *Manager) Hide(ref string) (HiddenKey, error) {
	fp, label, err := m.resolveAny(ref)
	if err != nil {
		return HiddenKey{}, err
	}
	h := HiddenKey{Fingerprint: fp, Label: label, HiddenAt: m.now()}
	if err := m.Repo.Hide(h); err != nil {
		return HiddenKey{}, err
	}
	return h, nil
}

// Unhide shows a hidden key again. ref is what Hide takes, or the label a
// hide was recorded with. ErrNotHidden if the key is not hidden.
func (m *Manager) Unhide(ref string) (HiddenKey, error) {
	hidden, err := m.Repo.HiddenKeys()
	if err != nil {
		return HiddenKey{}, err
	}
	fp, _, err := m.resolveAny(ref)
	if errors.Is(err, ErrNotFound) {
		// A hide whose key is gone: by its label.
		var hits []HiddenKey
		for _, h := range hidden {
			if h.Label != "" && h.Label == strings.TrimSpace(ref) {
				hits = append(hits, h)
			}
		}
		switch len(hits) {
		case 0:
			return HiddenKey{}, err
		case 1:
			fp = hits[0].Fingerprint
		default:
			return HiddenKey{}, fmt.Errorf("%w: %q: use the fingerprint", ErrAmbiguous, ref)
		}
	} else if err != nil {
		return HiddenKey{}, err
	}
	for _, h := range hidden {
		if h.Fingerprint == fp {
			return h, m.Repo.Unhide(fp)
		}
	}
	return HiddenKey{}, fmt.Errorf("%w: %q", ErrNotHidden, strings.TrimSpace(ref))
}

// HiddenKeys returns every hide, sorted by fingerprint.
func (m *Manager) HiddenKeys() ([]HiddenKey, error) { return m.Repo.HiddenKeys() }

// hiddenSet is the hidden fingerprints.
func (m *Manager) hiddenSet() (map[string]bool, error) {
	hidden, err := m.Repo.HiddenKeys()
	if err != nil {
		return nil, err
	}
	set := make(map[string]bool, len(hidden))
	for _, h := range hidden {
		set[h.Fingerprint] = true
	}
	return set, nil
}

// markHidden sets Hidden on the keys whose fingerprint is hidden.
func (m *Manager) markHidden(list []Key) error {
	set, err := m.hiddenSet()
	if err != nil {
		return err
	}
	for i := range list {
		list[i].Hidden = set[list[i].Fingerprint]
	}
	return nil
}

// resolveAny finds the fingerprint (and a label) of ref: a ferrybox key, a
// key file in SSHDir, or a bare "SHA256:…" fingerprint.
func (m *Manager) resolveAny(ref string) (fingerprint, label string, err error) {
	ref = strings.TrimSpace(ref)
	k, err := m.Resolve(ref)
	if err == nil {
		return k.Fingerprint, k.Name, nil
	}
	if !errors.Is(err, ErrNotFound) {
		return "", "", err
	}
	found, ferr := Scan(m.SSHDir)
	if ferr != nil {
		return "", "", ferr
	}
	fp := ref
	if !strings.HasPrefix(fp, "SHA256:") {
		fp = "SHA256:" + fp
	}
	for _, f := range found {
		if f.Path == ref || f.PubPath == ref || filepath.Base(f.Path) == ref || f.Fingerprint == fp {
			return f.Fingerprint, filepath.Base(f.Path), nil
		}
	}
	if IsFingerprint(ref) {
		return ref, "", nil
	}
	return "", "", err
}
