package apps

import (
	"fmt"
	"regexp"
	"slices"
	"testing"
)

// The reserved names only matter because each would pass NamePattern; part
// 4 tests them against its routes.
func TestReservedNames(t *testing.T) {
	name := regexp.MustCompile(NamePattern)
	if !slices.IsSorted(ReservedNames) {
		t.Error("ReservedNames is not sorted")
	}
	if len(slices.Compact(slices.Clone(ReservedNames))) != len(ReservedNames) {
		t.Error("ReservedNames has a name twice")
	}
	for _, n := range ReservedNames {
		if !name.MatchString(n) {
			t.Errorf("%q can't be an app name anyway; leave it out", n)
		}
	}
}

// Names joined with "_" never meet, because NamePattern has no "_".
func TestNamesNeverMeet(t *testing.T) {
	a := fmt.Sprintf(ContainerName, "shop", "eu-production", "web", 7)
	b := fmt.Sprintf(ContainerName, "shop-eu", "production", "web", 7)
	if a == b {
		t.Fatalf("both give %q", a)
	}
	if regexp.MustCompile(NamePattern).MatchString("a_b") {
		t.Fatal("NamePattern allows _, which joins names")
	}
}
