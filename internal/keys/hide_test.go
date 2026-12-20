package keys

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestRepoHidden(t *testing.T) {
	repos(t, func(t *testing.T, r Repo) {
		at := time.Date(2026, 12, 20, 9, 0, 0, 5, time.UTC)
		if list, err := r.HiddenKeys(); err != nil || len(list) != 0 {
			t.Fatalf("empty HiddenKeys = %v, %v", list, err)
		}
		for _, h := range []HiddenKey{
			{Fingerprint: "SHA256:b", Label: "b", HiddenAt: at},
			{Fingerprint: "SHA256:a", Label: "a", HiddenAt: at},
			{Fingerprint: "SHA256:a", Label: "a2", HiddenAt: at.Add(time.Hour)}, // again: replaces
		} {
			if err := r.Hide(h); err != nil {
				t.Fatal(err)
			}
		}
		list, err := r.HiddenKeys()
		if err != nil || len(list) != 2 || list[0].Fingerprint != "SHA256:a" || list[0].Label != "a2" ||
			!list[0].HiddenAt.Equal(at.Add(time.Hour)) || list[1].Label != "b" {
			t.Fatalf("HiddenKeys = %+v, %v", list, err)
		}
		if err := r.Unhide("SHA256:a"); err != nil {
			t.Fatal(err)
		}
		if err := r.Unhide("SHA256:a"); !errors.Is(err, ErrNotHidden) {
			t.Errorf("unhide twice: %v", err)
		}
		if list, _ := r.HiddenKeys(); len(list) != 1 || list[0].Fingerprint != "SHA256:b" {
			t.Errorf("after Unhide: %+v", list)
		}
		// A stored key never comes back with Hidden set: the Manager sets it.
		k := Key{ID: "aaaaaaaaaaaa", Name: "a", Type: Ed25519, Fingerprint: "SHA256:b", Created: at, Location: InStore, Hidden: true}
		if err := r.Add(k); err != nil {
			t.Fatal(err)
		}
		if got, _ := r.Get(k.ID); got.Hidden {
			t.Error("the repo stored Hidden")
		}
	})
}

func TestManagerHide(t *testing.T) {
	repos(t, func(t *testing.T, r Repo) {
		ctx := context.Background()
		m, _ := newTestManager(t, r)
		if err := os.MkdirAll(m.SSHDir, 0o700); err != nil {
			t.Fatal(err)
		}
		k, err := m.New(ctx, NewRequest{Name: "laptop"})
		if err != nil {
			t.Fatal(err)
		}
		other, err := m.New(ctx, NewRequest{Name: "other"})
		if err != nil {
			t.Fatal(err)
		}
		// An org-managed key: only its .pub is in ~/.ssh.
		g, _ := Generate(nil, Ed25519, 0, "", nil)
		writeFile(t, filepath.Join(m.SSHDir, "org_managed.pub"), []byte(AuthorizedLine(g.Pub, "org")+"\n"), 0o644)
		orgInfo, _ := Describe(g.Pub)

		// By name, then by ~/.ssh file name.
		h, err := m.Hide("laptop")
		if err != nil || h.Fingerprint != k.Fingerprint || h.Label != "laptop" || h.HiddenAt.IsZero() {
			t.Fatalf("Hide(laptop) = %+v, %v", h, err)
		}
		if h, err := m.Hide("org_managed.pub"); err != nil || h.Fingerprint != orgInfo.Fingerprint || h.Label != "org_managed.pub" {
			t.Fatalf("Hide(org_managed.pub) = %+v, %v", h, err)
		}
		// Hiding again is fine.
		if _, err := m.Hide(k.Fingerprint); err != nil {
			t.Errorf("hide again: %v", err)
		}
		// Any fingerprint, e.g. a key only an agent holds.
		agentFP := "SHA256:AbCdEfGhIjKlMnOpQrStUvWxYz0123456789+/AbCdE"
		if h, err := m.Hide(agentFP); err != nil || h.Fingerprint != agentFP || h.Label != "" {
			t.Fatalf("Hide(agent fingerprint) = %+v, %v", h, err)
		}
		if _, err := m.Hide("nothing-like-this"); !errors.Is(err, ErrNotFound) {
			t.Errorf("hide unknown: %v", err)
		}

		// Lists and Resolve say which are hidden; nothing else changes.
		list, err := m.List()
		if err != nil || len(list) != 2 {
			t.Fatalf("List = %v, %v", list, err)
		}
		for _, x := range list {
			if x.Hidden != (x.ID == k.ID) {
				t.Errorf("%s hidden = %v", x.Name, x.Hidden)
			}
		}
		if got, _ := m.Resolve("laptop"); !got.Hidden {
			t.Error("Resolve: not hidden")
		}
		if got, _ := m.Resolve(other.Name); got.Hidden {
			t.Error("Resolve other: hidden")
		}
		found, err := m.Found()
		if err != nil || len(found) != 1 || !found[0].Hidden {
			t.Fatalf("Found = %+v, %v", found, err)
		}
		// Still usable: the agent's signer does not care.
		if _, err := m.Signer(list[0]); err != nil {
			t.Errorf("Signer of a hidden key: %v", err)
		}

		// Unhide by name, by label of a hide whose key is gone, and twice.
		if h, err := m.Unhide("laptop"); err != nil || h.Fingerprint != k.Fingerprint {
			t.Fatalf("Unhide(laptop) = %+v, %v", h, err)
		}
		if _, err := m.Unhide("laptop"); !errors.Is(err, ErrNotHidden) {
			t.Errorf("unhide twice: %v", err)
		}
		os.Remove(filepath.Join(m.SSHDir, "org_managed.pub"))
		if h, err := m.Unhide("org_managed.pub"); err != nil || h.Fingerprint != orgInfo.Fingerprint {
			t.Fatalf("Unhide(by label) = %+v, %v", h, err)
		}
		if _, err := m.Unhide(agentFP); err != nil {
			t.Errorf("unhide fingerprint: %v", err)
		}
		if hidden, _ := m.HiddenKeys(); len(hidden) != 0 {
			t.Errorf("left: %+v", hidden)
		}
		if _, err := m.Unhide("nothing-like-this"); !errors.Is(err, ErrNotFound) {
			t.Errorf("unhide unknown: %v", err)
		}
	})
}

func TestIsFingerprint(t *testing.T) {
	for s, want := range map[string]bool{
		"SHA256:" + "0123456789012345678901234567890123456789abc": true,
		"SHA256:short": false,
		"0123456789012345678901234567890123456789abc":             false,
		"SHA256:" + "0123456789012345678901234567890123456789ab!": false,
	} {
		if IsFingerprint(s) != want {
			t.Errorf("IsFingerprint(%q) = %v", s, !want)
		}
	}
}
