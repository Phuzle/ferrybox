package templates

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"regexp"
	"slices"
	"strings"

	"github.com/Phuzle/ferrybox/internal/apps"
)

var (
	// pinnedPattern is an image with a version and the digest of its index.
	pinnedPattern = regexp.MustCompile(`^([^@:]+(?::[0-9]+)?(?:/[^@:]+)*):([A-Za-z0-9_][A-Za-z0-9_.-]{0,127})@sha256:[0-9a-f]{64}$`)
	digestPattern = regexp.MustCompile(`^sha256:[0-9a-f]{64}$`)
	// floatingTags are tags that move to new images by design.
	floatingTags = []string{"latest", "stable", "main", "master", "edge", "nightly", "beta", "next", "dev", "lts", "current", "rolling"}
)

// Check says everything that is wrong with a template that comes with
// ferrybox (Parse has already refused what no template may be):
// a service without a health check, an image without a version and a
// digest, or a floating tag such as latest; a pinned image without both
// processors' digests; no licence or logo note; no memory.
// The tests run it over every template.
func Check(t Template) error {
	var errs []error
	fail := func(format string, a ...any) {
		errs = append(errs, fmt.Errorf("template %s: %s", t.Name, fmt.Sprintf(format, a...)))
	}
	questions := map[string]Question{}
	for _, q := range t.Questions {
		questions[q.Name] = q
	}
	for _, n := range slices.Sorted(maps.Keys(t.model.Services)) {
		cs := t.model.Services[n]
		if !hasHealthcheck(cs) {
			fail("service %s has no health check", n)
		}
		if m := placeholder.FindStringSubmatch(cs.Image); m != nil && m[0] == cs.Image {
			// The user's own image (an image question): ferrybox pins it
			// to its digest when it deploys. Its default must name a version.
			q := questions[m[1]]
			if q.Type != TypeImage {
				fail("service %s: its image comes from %s, which is not an image question", n, m[1])
			} else if tag := imageTag(q.Default); tag == "" || floating(tag) {
				fail("service %s: the default image %q has no fixed version", n, q.Default)
			}
			if _, ok := t.spec.Platforms[n]; ok {
				fail("service %s: platforms are for pinned images only", n)
			}
			continue
		}
		m := pinnedPattern.FindStringSubmatch(cs.Image)
		switch {
		case m == nil:
			fail("service %s: the image %q is not pinned to a version and digest (name:1.2@sha256:…)", n, cs.Image)
			continue
		case floating(m[2]):
			fail("service %s: the image %q has a floating tag (%s)", n, cs.Image, m[2])
		}
		for _, p := range []apps.Platform{apps.AMD64, apps.ARM64} {
			if d := t.spec.Platforms[n][p]; !digestPattern.MatchString(d) {
				fail("service %s: no digest for %s under platforms", n, p)
			}
		}
	}
	for n := range t.spec.Platforms {
		if _, ok := t.model.Services[n]; !ok {
			fail("platforms names a service %s that is not there", n)
		}
	}
	if t.About.License == "" {
		fail("about has no licence")
	}
	if t.About.Logo == "" {
		fail(`about has no logo note (a file the licence allows, or "none: why")`)
	}
	if t.Icon == "" {
		fail("no icon")
	}
	if t.MemoryMB <= 0 {
		fail("memory_mb is missing")
	}
	return errors.Join(errs...)
}

// hasHealthcheck: a test that does something, not disabled, not NONE.
func hasHealthcheck(cs composeService) bool {
	h := cs.Healthcheck
	if h == nil || h.Disable {
		return false
	}
	var list []string
	if json.Unmarshal(h.Test, &list) == nil {
		return len(list) >= 2 && list[0] != "NONE" && (list[0] == "CMD" || list[0] == "CMD-SHELL") && strings.TrimSpace(list[1]) != ""
	}
	var s string
	return json.Unmarshal(h.Test, &s) == nil && strings.TrimSpace(s) != ""
}

// imageTag is the tag of an image reference, "" if it has none.
func imageTag(ref string) string {
	ref, _, _ = strings.Cut(ref, "@")
	slash := strings.LastIndex(ref, "/")
	if i := strings.LastIndex(ref, ":"); i > slash {
		return ref[i+1:]
	}
	return ""
}

func floating(tag string) bool {
	return slices.Contains(floatingTags, strings.ToLower(tag))
}
