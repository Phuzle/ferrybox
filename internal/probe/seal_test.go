package probe

import (
	"bytes"
	"errors"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/send"
)

func TestSeal(t *testing.T) {
	private, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	public, err := PublicKey(private + "\n")
	if err != nil {
		t.Fatal(err)
	}
	c := Config{ID: "1", Protocol: Protocol, Made: time.Unix(1.79e9, 0).UTC(), Host: "web-prod", Channels: []send.Channel{{ID: "a", Kind: send.Slack, Secret: "very secret"}}}
	b, err := Seal(public, c)
	if err != nil {
		t.Fatal(err)
	}
	if bytes.Contains(b, []byte("secret")) || bytes.Contains(b, []byte("web-prod")) {
		t.Error("not encrypted")
	}
	got, err := Open(private, b)
	if err != nil || !reflect.DeepEqual(got, c) {
		t.Errorf("%+v %v", got, err)
	}
	other, _ := NewKey()
	if _, err := Open(other, b); !errors.Is(err, ErrSealed) {
		t.Errorf("another key: %v", err)
	}
	for i := range b {
		x := bytes.Clone(b)
		x[i] ^= 1
		if _, err := Open(private, x); err == nil {
			t.Fatalf("byte %d is not covered", i)
		}
	}
	for _, x := range [][]byte{nil, b[:5], b[:len(sealedMagic)], b[:len(sealedMagic)+32], b[:len(b)-1]} {
		if _, err := Open(private, x); err == nil {
			t.Errorf("%d bytes open", len(x))
		}
	}
	if _, err := Seal("nonsense", c); err == nil {
		t.Error("sealed for no key")
	}
	if _, err := Seal(strings.Repeat("A", 43)+"=", c); err == nil {
		t.Error("sealed for a key that is none")
	}
	c.Host = strings.Repeat("x", MaxSealed)
	if _, err := Seal(public, c); err == nil {
		t.Error("larger than what is taken")
	}
}
