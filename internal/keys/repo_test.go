package keys

import (
	"errors"
	"slices"
	"testing"
	"time"
)

func TestRepo(t *testing.T) {
	repos(t, func(t *testing.T, r Repo) {
		created := time.Date(2026, 12, 18, 9, 30, 0, 123, time.UTC)
		a := Key{ID: "aaaaaaaaaaaa", Name: "a", Type: Ed25519, Bits: 256, Fingerprint: "SHA256:a", Comment: "c",
			PublicKey: "ssh-ed25519 AAAA c", Created: created, Location: InStore, Encrypted: true, Hosts: []string{"web", "db"}}
		b := Key{ID: "bbbbbbbbbbbb", Name: "b", Type: RSA, Bits: 4096, Fingerprint: "SHA256:b", Created: created,
			Location: InFile, Path: "/x/b", Hosts: []string{}}
		for _, k := range []Key{b, a} {
			if err := r.Add(k); err != nil {
				t.Fatal(err)
			}
		}
		if err := r.Add(a); !errors.Is(err, ErrExists) {
			t.Errorf("duplicate id: %v", err)
		}
		dupName := b
		dupName.ID, dupName.Fingerprint = "cccccccccccc", "SHA256:c"
		if err := r.Add(dupName); !errors.Is(err, ErrNameTaken) {
			t.Errorf("duplicate name: %v", err)
		}

		got, err := r.Get(a.ID)
		if err != nil {
			t.Fatal(err)
		}
		slices.Sort(a.Hosts)
		if !got.Created.Equal(created) || got.Name != "a" || !got.Encrypted || !slices.Equal(got.Hosts, a.Hosts) || got.Location != InStore {
			t.Errorf("Get = %+v", got)
		}
		list, err := r.List()
		if err != nil || len(list) != 2 || list[0].Name != "a" || list[1].Name != "b" {
			t.Fatalf("List = %+v, %v", list, err)
		}

		got.Hosts = []string{"only"}
		got.Comment = "changed"
		if err := r.Update(got); err != nil {
			t.Fatal(err)
		}
		if again, _ := r.Get(a.ID); again.Comment != "changed" || !slices.Equal(again.Hosts, []string{"only"}) {
			t.Errorf("after Update: %+v", again)
		}
		got.Name = "b"
		if err := r.Update(got); !errors.Is(err, ErrNameTaken) {
			t.Errorf("rename onto b: %v", err)
		}
		if err := r.Update(Key{ID: "nope", Name: "nope"}); !errors.Is(err, ErrNotFound) {
			t.Errorf("update missing: %v", err)
		}

		if err := r.Delete(a.ID); err != nil {
			t.Fatal(err)
		}
		if err := r.Delete(a.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("second delete: %v", err)
		}
		if _, err := r.Get(a.ID); !errors.Is(err, ErrNotFound) {
			t.Errorf("get deleted: %v", err)
		}
	})
}
