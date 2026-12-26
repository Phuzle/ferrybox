// Package dist holds the built ferrybox-probe for Linux, embedded into the
// ferrybox binary, which puts it on servers. scripts/build-probe.sh makes it.
package dist

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"strings"
)

// bin holds bin/README.md always, and the two programs once
// scripts/build-probe.sh has run.
//
//go:embed bin
var bin embed.FS

// Binary returns the probe for an architecture (amd64, arm64) as it is
// uploaded: gzipped, with the SHA-256 of these bytes. ok is false when this
// ferrybox was built without it, or there is none for arch.
func Binary(arch string) (data []byte, sum string, ok bool) {
	if arch != "amd64" && arch != "arm64" {
		return nil, "", false
	}
	b, err := bin.ReadFile("bin/ferrybox-probe-linux-" + arch + ".gz")
	if err != nil {
		return nil, "", false
	}
	s := sha256.Sum256(b)
	return b, hex.EncodeToString(s[:]), true
}

// Version is that of the programs here, as `ferrybox-probe version` and
// Head.Version say it; "" when this ferrybox was built without them.
func Version() string {
	b, _ := bin.ReadFile("bin/version")
	return strings.TrimSpace(string(b))
}
