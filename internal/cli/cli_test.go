package cli

import (
	"errors"
	"fmt"
	"testing"
)

func TestProgramFor(t *testing.T) {
	const dev, bin = "ferrybox-dev", "/h/me/ferrybox-dev/bin/ferrybox"
	for _, c := range []struct{ self, workspace, build, name, want string }{
		{"/opt/homebrew/opt/ferrybox/bin/ferrybox", "/h/me/ferrybox", "ferrybox", "ferrybox", "ferrybox"},
		{"/opt/homebrew/opt/ferrybox/bin/ferrybox", "", "ferrybox", "ferrybox", "ferrybox"},
		{"/x/ferrybox", "/h/me/my box", "ferrybox", "ferrybox", "FERRYBOX_WORKSPACE='/h/me/my box' ferrybox"},
		{bin, "/h/me/ferrybox-dev", dev, dev, "~/ferrybox-dev/bin/ferrybox"},
		{bin, "/h/me/w", dev, dev, "FERRYBOX_WORKSPACE=~/w ~/ferrybox-dev/bin/ferrybox"},
		{"/h/me/a b/ferrybox", "/h/me/ferrybox-dev", dev, dev, "'/h/me/a b/ferrybox'"},
		{"/h/melon/ferrybox", "/h/me/ferrybox-dev", dev, dev, "/h/melon/ferrybox"},
		{"/tmp/ferrybox", "/h/me/ferrybox-x", dev, "ferrybox-x", "FERRYBOX_NAMESPACE=ferrybox-x /tmp/ferrybox"},
		{"", "/h/me/ferrybox-dev", dev, dev, "ferrybox"},
	} {
		if got := programFor(c.self, "/h/me", c.workspace, c.build, c.name); got != c.want {
			t.Errorf("programFor(%q, %q, %s, %s) = %s, want %s", c.self, c.workspace, c.build, c.name, got, c.want)
		}
	}
}

// An error made before Use names the program that Use gave.
func TestError(t *testing.T) {
	err := Error("run `%[1]s password`")
	if got := err.Error(); got != "run `ferrybox password`" {
		t.Error(got)
	}
	Use("/x/ferrybox", "")
	defer program.Store(nil)
	if got := err.Error(); got != "run `/x/ferrybox password`" {
		t.Error(got)
	}
	if got := Command("aws", "keys", "forget", "it's me"); got != `/x/ferrybox aws keys forget 'it'\''s me'` {
		t.Error(got)
	}
	if !errors.Is(fmt.Errorf("no: %w", err), err) || errors.Is(Error("run `%[1]s password`"), err) {
		t.Error("an Error is itself, and nothing else")
	}
}
