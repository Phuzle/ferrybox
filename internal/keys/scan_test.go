package keys

import (
	"path/filepath"
	"testing"
)

func TestScan(t *testing.T) {
	dir := t.TempDir()
	plain, _ := Generate(nil, Ed25519, 0, "plain@test", nil)
	enc, _ := Generate(nil, ECDSA, 0, "enc@test", testPassphrase)
	lone, _ := Generate(nil, Ed25519, 0, "lone@test", nil)
	nopub, _ := Generate(nil, Ed25519, 0, "nopub@test", nil)

	writeFile(t, filepath.Join(dir, "id_ed25519"), plain.PEM, 0o600)
	writeFile(t, filepath.Join(dir, "id_ed25519.pub"), []byte(AuthorizedLine(plain.Pub, "plain@test")+"\n"), 0o644)
	writeFile(t, filepath.Join(dir, "id_ecdsa"), enc.PEM, 0o600) // encrypted, no .pub
	writeFile(t, filepath.Join(dir, "work.pub"), []byte(AuthorizedLine(lone.Pub, "lone@test")+"\n"), 0o644)
	writeFile(t, filepath.Join(dir, "bare"), nopub.PEM, 0o600)
	// Not keys:
	writeFile(t, filepath.Join(dir, "config"), []byte("Host *\n  IdentityFile ~/.ssh/id_ed25519\n"), 0o600)
	writeFile(t, filepath.Join(dir, "known_hosts"), []byte(AuthorizedLine(lone.Pub, "")+"\n"), 0o600)
	writeFile(t, filepath.Join(dir, "notes.txt"), []byte("hello"), 0o600)
	writeFile(t, filepath.Join(dir, "broken.pub"), []byte("ssh-ed25519 notbase64"), 0o600)

	found, err := Scan(dir)
	if err != nil {
		t.Fatal(err)
	}
	byName := map[string]Found{}
	for _, f := range found {
		byName[filepath.Base(f.Path)] = f
	}
	if len(found) != 4 {
		t.Fatalf("found %d keys, want 4: %+v", len(found), found)
	}
	if f := byName["id_ed25519"]; !f.HasPrivate || f.Encrypted || f.Comment != "plain@test" || f.Fingerprint != Fingerprint(plain.Pub) || f.PubPath == "" {
		t.Errorf("id_ed25519: %+v", f)
	}
	if f := byName["id_ecdsa"]; !f.HasPrivate || !f.Encrypted || f.Fingerprint != Fingerprint(enc.Pub) || f.Bits != 256 {
		t.Errorf("id_ecdsa: %+v", f)
	}
	if f := byName["work.pub"]; f.HasPrivate || f.Comment != "lone@test" || f.Fingerprint != Fingerprint(lone.Pub) {
		t.Errorf("work.pub: %+v", f)
	}
	if f := byName["bare"]; !f.HasPrivate || f.PubPath != "" || f.Fingerprint != Fingerprint(nopub.Pub) {
		t.Errorf("bare: %+v", f)
	}

	none, err := Scan(filepath.Join(dir, "missing"))
	if err != nil || none != nil {
		t.Errorf("missing dir: %v %v", none, err)
	}
}
