package sshdtest

import (
	"context"
	"errors"
	"slices"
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

func TestPullBase(t *testing.T) {
	limit := errors.New("toomanyrequests: You have reached your unauthenticated pull rate limit")
	const mirrored = "public.ecr.aws/docker/library/alpine:3"
	for _, c := range []struct {
		name  string
		fails int // how many pulls fail first
		want  string
		asked []string
	}{
		{"Docker Hub answers", 0, "alpine:3", []string{"alpine:3"}},
		{"Docker Hub refuses", 1, mirrored, []string{"alpine:3", mirrored}},
		{"both fail once", 2, "alpine:3", []string{"alpine:3", mirrored, "alpine:3"}},
		{"neither ever answers", 99, "", []string{"alpine:3", mirrored, "alpine:3", mirrored, "alpine:3", mirrored}},
	} {
		var asked []string
		got, err := pullBase(context.Background(), func(_ context.Context, image string) error {
			if asked = append(asked, image); len(asked) <= c.fails {
				return limit
			}
			return nil
		}, 0)
		if got != c.want || !slices.Equal(asked, c.asked) {
			t.Errorf("%s: %q after asking for %q", c.name, got, asked)
		}
		if (err != nil) != (c.want == "") || err != nil && !strings.Contains(err.Error(), "rate limit") {
			t.Errorf("%s: %v", c.name, err)
		}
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
