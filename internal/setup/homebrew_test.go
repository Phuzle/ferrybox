package setup

import (
	"errors"
	"strings"
	"testing"
)

// fakePaths is a filesystem of symlinks: each key resolves to its value, and
// the keys and values are the paths that exist.
func fakePaths(links map[string]string) Paths {
	return Paths{
		Eval: func(p string) (string, error) {
			if r, ok := links[p]; ok {
				return r, nil
			}
			for _, r := range links {
				if r == p {
					return p, nil
				}
			}
			return "", errors.New("no such file")
		},
		Exists: func(p string) bool {
			if _, ok := links[p]; ok {
				return true
			}
			for _, r := range links {
				if r == p {
					return true
				}
			}
			return false
		},
	}
}

// brewLayout is a Homebrew prefix with ferrybox 0.1.0 installed: the bin/
// links, the fbx link and the opt link all lead into the Cellar.
func brewLayout(prefix string) map[string]string {
	keg := prefix + "/Cellar/ferrybox/0.1.0/bin/ferrybox"
	return map[string]string{
		prefix + "/bin/ferrybox":                       keg,
		prefix + "/bin/fbx":                            keg,
		prefix + "/opt/ferrybox/bin/ferrybox":          keg,
		prefix + "/opt/ferrybox/bin/fbx":               keg,
		prefix + "/Cellar/ferrybox/0.1.0/bin/fbx":      keg,
		prefix + "/Cellar/ferrybox/0.0.9/bin/ferrybox": prefix + "/Cellar/ferrybox/0.0.9/bin/ferrybox", // an old keg not cleaned up yet
	}
}

func TestHomebrewOpt(t *testing.T) {
	for _, prefix := range []string{"/opt/homebrew", "/usr/local", "/home/linuxbrew/.linuxbrew", "/Users/sam/brew"} {
		p := fakePaths(brewLayout(prefix))
		want := prefix + "/opt/ferrybox/bin/ferrybox"
		for _, in := range []string{
			prefix + "/Cellar/ferrybox/0.1.0/bin/ferrybox",
			prefix + "/Cellar/ferrybox/0.1.0/bin/fbx",
			prefix + "/Cellar/ferrybox/0.0.9/bin/ferrybox",
			prefix + "/bin/ferrybox",
			prefix + "/bin/fbx",
			prefix + "/opt/ferrybox/bin/ferrybox",
			prefix + "/opt/ferrybox/bin/fbx",
		} {
			if got, ok := HomebrewOpt(in, p); !ok || got != want {
				t.Errorf("HomebrewOpt(%s) = %q %v, want %q", in, got, ok, want)
			}
			if got, err := StableBinary(in, p); err != nil || got != want {
				t.Errorf("StableBinary(%s) = %q %v, want %q", in, got, err, want)
			}
		}
	}

	// Not Homebrew's: kept as they are.
	p := fakePaths(map[string]string{
		"/usr/local/bin/ferrybox":         "/usr/local/bin/ferrybox", // a plain copy, not a link into a Cellar
		"/opt/tools/ferrybox":             "/opt/tools/ferrybox",
		"/usr/local/bin/ferrybox-link":    "/opt/tools/ferrybox",
		"/x/Cellar/ferrybox/bin/ferrybox": "/x/Cellar/ferrybox/bin/ferrybox", // no version folder
	})
	for _, in := range []string{"/usr/local/bin/ferrybox", "/opt/tools/ferrybox", "/usr/local/bin/ferrybox-link", "/nowhere/ferrybox", "/x/Cellar/ferrybox/bin/ferrybox"} {
		if got, ok := HomebrewOpt(in, p); ok {
			t.Errorf("HomebrewOpt(%s) = %q, want none", in, got)
		}
	}
	// A Cellar path whose prefix has no opt link (an unusual install): kept.
	if got, ok := HomebrewOpt("/opt/homebrew/Cellar/ferrybox/0.1.0/bin/ferrybox", fakePaths(nil)); ok {
		t.Errorf("no opt link: %q", got)
	}
}

func TestSelfPathUsesOptPath(t *testing.T) {
	p := fakePaths(brewLayout("/opt/homebrew"))
	for _, in := range []string{"/opt/homebrew/bin/fbx", "/opt/homebrew/bin/ferrybox", "/opt/homebrew/opt/ferrybox/bin/ferrybox"} {
		if got := selfPath(in, p); got != "/opt/homebrew/opt/ferrybox/bin/ferrybox" {
			t.Errorf("selfPath(%s) = %s", in, got)
		}
	}
}

func TestServiceBinaryProblem(t *testing.T) {
	p := fakePaths(brewLayout("/opt/homebrew"))
	for _, c := range []struct {
		binary, problem, want string
	}{
		{"/opt/homebrew/opt/ferrybox/bin/ferrybox", "", ""},
		{"", "", ""},
		{"/opt/homebrew/bin/ferrybox", "not Homebrew's opt path /opt/homebrew/opt/ferrybox/bin/ferrybox", "/opt/homebrew/opt/ferrybox/bin/ferrybox"},
		{"/opt/homebrew/Cellar/ferrybox/0.1.0/bin/ferrybox", "not Homebrew's opt path", "/opt/homebrew/opt/ferrybox/bin/ferrybox"},
		{"/opt/homebrew/Cellar/ferrybox/0.0.5/bin/ferrybox", "runs /opt/homebrew/Cellar/ferrybox/0.0.5/bin/ferrybox, which no longer exists", ""},
	} {
		problem, want := ServiceBinaryProblem(c.binary, p)
		if (c.problem == "") != (problem == "") || !strings.Contains(problem, c.problem) || want != c.want {
			t.Errorf("%q: problem %q want %q; expected %q, %q", c.binary, problem, want, c.problem, c.want)
		}
	}
}

func TestServiceFileBinary(t *testing.T) {
	for _, goos := range []string{"darwin", "linux"} {
		for _, bin := range []string{goldenSpec.Binary, "/opt/homebrew/opt/ferrybox/bin/ferrybox", `/odd & "q" 100%$x\y/ferrybox`} {
			spec := goldenSpec
			spec.Binary = bin
			svc, _ := New(goos, spec, &fakeRunner{})
			if got := svc.b.binary(svc.Render()); got != bin {
				t.Errorf("%s: binary read back as %q, want %q", goos, got, bin)
			}
		}
		svc, _ := New(goos, goldenSpec, &fakeRunner{})
		if got := svc.b.binary([]byte("nothing here")); got != "" {
			t.Errorf("%s: binary of junk = %q", goos, got)
		}
	}
}
