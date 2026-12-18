package protocol

import (
	"crypto/ed25519"
	"testing"
	"time"
)

func TestTimes(t *testing.T) {
	ist := time.FixedZone("IST", 5*3600+1800)
	cases := []struct {
		t    time.Time
		want string
	}{
		{time.Date(2026, 12, 18, 15, 30, 0, 0, ist), "2026-12-18T10:00:00Z"},
		{time.Date(2026, 12, 18, 10, 0, 2, 500_000_000, time.UTC), "2026-12-18T10:00:02.5Z"},
		{time.Date(2026, 12, 17, 9, 30, 0, 123456789, time.UTC), "2026-12-17T09:30:00.123456789Z"},
	}
	for _, c := range cases {
		if got := FormatTime(c.t); got != c.want || !isCanonicalTime(got) {
			t.Errorf("FormatTime = %q, want %q", got, c.want)
		}
	}
	for _, s := range []string{"2026-12-18T10:00:00.500Z", "2026-12-18T15:30:00+05:30", "2026-12-18t10:00:00z", "2026-12-18 10:00:00Z", ""} {
		if isCanonicalTime(s) {
			t.Errorf("%q passed as canonical", s)
		}
	}
	if got := TimeTag(time.Date(2026, 12, 18, 15, 30, 0, 0, ist)); got != "20261218T100000Z" || !ValidTag(got) {
		t.Errorf("TimeTag = %q", got)
	}
}

func TestNames(t *testing.T) {
	for _, s := range []string{"acme-web", "a", "0x"} {
		if !ValidName(s) {
			t.Errorf("ValidName(%q) = false", s)
		}
	}
	for _, s := range []string{"", "-a", "Acme", "a_b", "a.b", string(make([]byte, 64))} {
		if ValidName(s) {
			t.Errorf("ValidName(%q) = true", s)
		}
	}
	for _, s := range []string{"latest", "20261218T100000Z", "20261218T100000Z.1", "_x"} {
		if !ValidTag(s) {
			t.Errorf("ValidTag(%q) = false", s)
		}
	}
	for _, s := range []string{"", ".x", "-x", "a:b", "a/b"} {
		if ValidTag(s) {
			t.Errorf("ValidTag(%q) = true", s)
		}
	}
	d := Digest([]byte("abc"))
	if d != "sha256:ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" || !ValidDigest(d) {
		t.Errorf("Digest(abc) = %s", d)
	}
	if ValidDigest("sha256:BA7816BF8F01CFEA414140DE5DAE2223B00361A396177A9CB410FF61F20015AD") || ValidDigest("sha512:00") {
		t.Error("ValidDigest accepted a non-canonical id")
	}
}

func TestKeyID(t *testing.T) {
	pub := testKey().Public().(ed25519.PublicKey)
	id := KeyID(pub)
	back, err := ParseKeyID(id)
	if err != nil || !back.Equal(pub) {
		t.Fatalf("ParseKeyID(%q) = %v, %v", id, back, err)
	}
	for _, s := range []string{"", "ed25519:", "ed25519:AAAA", "rsa:" + id[8:], id + "="} {
		if _, err := ParseKeyID(s); err == nil {
			t.Errorf("ParseKeyID(%q) succeeded", s)
		}
	}
}
