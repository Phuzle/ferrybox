package protocol

import (
	"crypto/sha256"
	"encoding/hex"
	"regexp"
	"time"
)

// Version is the protocol version: the /v1 path prefix and the
// Ferrybox-Protocol header.
const Version = 1

var (
	digestRe = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	nameRe   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}$`)
	tagRe    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$`)
	sourceRe = regexp.MustCompile(`^[a-z0-9][a-z0-9._-]{0,62}$`)
)

// Digest returns the blob id of b: "sha256:" and 64 lowercase hex digits.
func Digest(b []byte) string {
	s := sha256.Sum256(b)
	return "sha256:" + hex.EncodeToString(s[:])
}

// ValidDigest reports whether s is a blob id in canonical form.
func ValidDigest(s string) bool { return digestRe.MatchString(s) }

// ValidName reports whether s is a valid tenant or job name.
func ValidName(s string) bool { return nameRe.MatchString(s) }

// ValidTag reports whether s is a valid snapshot tag. "latest" is valid but
// reserved: only the daemon moves it.
func ValidTag(s string) bool { return tagRe.MatchString(s) }

// ValidSourceName reports whether s is a valid source name in a manifest.
func ValidSourceName(s string) bool { return sourceRe.MatchString(s) }

// TimeTag returns the recommended tag for a snapshot made at t:
// "20261218T100000Z".
func TimeTag(t time.Time) string { return t.UTC().Format("20060102T150405Z") }

func parseTime(s string) (time.Time, error) { return time.Parse(time.RFC3339Nano, s) }

// formatTime renders t in canonical form: UTC, RFC 3339, the shortest
// fraction (none when it is zero).
func formatTime(t time.Time) string { return t.UTC().Format(time.RFC3339Nano) }

// FormatTime renders t as a canonical protocol time.
func FormatTime(t time.Time) string { return formatTime(t) }
