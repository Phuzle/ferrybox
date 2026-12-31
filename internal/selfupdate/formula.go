package selfupdate

import (
	"errors"
	"fmt"
	"net/url"
	"path"
	"regexp"
	"strings"
)

// ReleaseDownloadPrefix is where every archive the formula may name lives:
// this repository's releases on GitHub, over https.
const ReleaseDownloadPrefix = "https://github.com/Phuzle/ferrybox/releases/download/"

// FormulaArchive is the archive the tap's formula installs on this
// computer: its address, SHA-256 and file name, read from the formula file
// itself (not from GitHub's release answer, which can be newer than the tap).
type FormulaArchive struct {
	URL    string
	SHA256 string // lowercase hex
	Name   string // the file name in the address
	Tag    string // the release, "v0.7.1"
}

var (
	formulaURL    = regexp.MustCompile(`^\s*url\s+"([^"]+)"`)
	formulaSHA256 = regexp.MustCompile(`^\s*sha256\s+"([0-9a-fA-F]{64})"`)
)

// errNoArchive: the formula names no archive ferrybox may download for this
// computer. brew then does it alone, as before.
var errNoArchive = errors.New("the formula names no archive of this repository for this computer")

// ParseFormula finds, in a GoReleaser formula, the archive for goos/goarch
// ("ferrybox_0.7.1_darwin_arm64.tar.gz") and the sha256 line that follows
// its url line. Only an https address under ReleaseDownloadPrefix counts.
func ParseFormula(text, goos, goarch string) (FormulaArchive, error) {
	suffix := "_" + goos + "_" + goarch + ".tar.gz"
	var found []FormulaArchive
	var cur *FormulaArchive
	for line := range strings.Lines(text) {
		if m := formulaURL.FindStringSubmatch(line); m != nil {
			cur = nil
			a, ok := releaseArchive(m[1])
			if ok && strings.HasSuffix(a.Name, suffix) {
				found = append(found, a)
				cur = &found[len(found)-1]
			}
			continue
		}
		if m := formulaSHA256.FindStringSubmatch(line); m != nil && cur != nil && cur.SHA256 == "" {
			cur.SHA256 = strings.ToLower(m[1])
			cur = nil
		}
	}
	switch {
	case len(found) == 0:
		return FormulaArchive{}, errNoArchive
	case len(found) > 1:
		return FormulaArchive{}, fmt.Errorf("the formula names %d archives for this computer", len(found))
	case found[0].SHA256 == "":
		return FormulaArchive{}, errors.New("the formula has no sha256 for " + found[0].Name)
	}
	return found[0], nil
}

// releaseArchive checks that raw is a release file of this repository:
// https://github.com/Phuzle/ferrybox/releases/download/<tag>/<name>.
func releaseArchive(raw string) (FormulaArchive, bool) {
	if !strings.HasPrefix(raw, ReleaseDownloadPrefix) {
		return FormulaArchive{}, false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host != "github.com" || u.RawQuery != "" || u.Fragment != "" || u.User != nil {
		return FormulaArchive{}, false
	}
	rest := strings.TrimPrefix(u.Path, strings.TrimPrefix(ReleaseDownloadPrefix, "https://github.com"))
	tag, name, ok := strings.Cut(rest, "/")
	if !ok || tag == "" || name == "" || strings.Contains(name, "/") || name != path.Base(name) || strings.HasPrefix(name, ".") {
		return FormulaArchive{}, false
	}
	return FormulaArchive{URL: raw, Name: name, Tag: tag}, true
}
