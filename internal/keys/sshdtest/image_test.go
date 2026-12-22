package sshdtest

import (
	"strings"
	"testing"
)

func TestCertRefused(t *testing.T) {
	refused := "WARNING: updating and opening https://dl-cdn.alpinelinux.org/alpine/v3.24/main/aarch64/APKINDEX.tar.gz: TLS: server certificate not trusted\n" +
		"ERROR: unable to select packages:\n  openssh-server (no such package):\n"
	if !certRefused([]byte(refused)) {
		t.Error("apk's untrusted certificate message not recognised")
	}
	if certRefused([]byte("WARNING: fetching https://dl-cdn.alpinelinux.org/: DNS: transient error (try again later)")) {
		t.Error("a DNS error taken for a certificate error")
	}
}

// Once the image is there, a server starts with no network at all, and the
// CA lent to apk is not left in it.
func TestStartNeedsNoNetwork(t *testing.T) {
	s := StartWith(t, Options{Network: "none", NoPublish: true, User: "alice", Password: "not-" + "secret"})
	if got := s.Exec(t, "sh", "-c", "ls /tmp; id -un alice"); strings.TrimSpace(got) != "alice" {
		t.Errorf("want an empty /tmp and the user alice, got %q", got)
	}
}
