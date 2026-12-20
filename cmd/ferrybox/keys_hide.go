package main

import (
	"fmt"
	"io"
	"path/filepath"

	"github.com/Phuzle/ferrybox/internal/keys"
)

// keysHide and keysUnhide: `ferrybox keys hide|unhide key...`. Hiding is
// about lists only (ls, the dashboard): a hidden key still signs in the
// agent and stays on its hosts. A key is named as elsewhere, or by a file
// in ~/.ssh, or by the SHA256 fingerprint of a key ferrybox does not list
// (e.g. an org-managed key in another agent).
func keysHide(args []string, stdout, stderr io.Writer) int {
	return hideOrUnhide("hide", args, stdout, stderr)
}

func keysUnhide(args []string, stdout, stderr io.Writer) int {
	return hideOrUnhide("unhide", args, stdout, stderr)
}

func hideOrUnhide(name string, args []string, stdout, stderr io.Writer) int {
	fs := newFlagSet("keys "+name, stderr)
	fs.Usage = func() {
		fmt.Fprintln(stderr, "Usage: "+prog+" keys "+name+" key...")
		fmt.Fprintln(stderr, "A key is named by its name, ID (or a prefix of 4+ characters), SHA256 fingerprint, or a key file in ~/.ssh.")
		fmt.Fprintln(stderr, "Hidden keys are left out of lists ("+prog+" keys ls, the dashboard) and still work: the agent signs with them and hosts keep using them.")
	}
	if code, ok := parse(fs, args); !ok {
		return code
	}
	if fs.NArg() == 0 {
		fs.Usage()
		return exitUsage
	}
	return withKeys(stderr, name, func(m *keys.Manager) int {
		for _, ref := range fs.Args() {
			var h keys.HiddenKey
			var err error
			if name == "hide" {
				h, err = m.Hide(ref)
			} else {
				h, err = m.Unhide(ref)
			}
			if err != nil {
				return keysFail(stderr, name, err)
			}
			label := h.Label
			if label == "" {
				label = h.Fingerprint
			}
			if name == "hide" {
				fmt.Fprintf(stdout, "Hid %s (%s): it still works; %s keys ls -all lists it.\n", label, h.Fingerprint, prog)
			} else {
				fmt.Fprintf(stdout, "Showing %s again (%s)\n", label, h.Fingerprint)
			}
		}
		return exitOK
	})
}

// withoutHidden drops hidden keys from both lists and counts them.
func withoutHidden(list []keys.Key, found []keys.FoundKey) ([]keys.Key, []keys.FoundKey, int) {
	n := 0
	var l []keys.Key
	for _, k := range list {
		if k.Hidden {
			n++
		} else {
			l = append(l, k)
		}
	}
	var f []keys.FoundKey
	for _, k := range found {
		if k.Hidden {
			n++
		} else {
			f = append(f, k)
		}
	}
	return l, f, n
}

// listHiddenElsewhere prints the hides whose key is neither in ferrybox
// nor in ~/.ssh (an agent's key, a file since moved), so ls -all shows
// every hide and each can be undone.
func listHiddenElsewhere(m *keys.Manager, list []keys.Key, found []keys.FoundKey, stdout, stderr io.Writer) int {
	hidden, err := m.HiddenKeys()
	if err != nil {
		return keysFail(stderr, "ls", err)
	}
	here := map[string]bool{}
	for _, k := range list {
		here[k.Fingerprint] = true
	}
	for _, f := range found {
		here[f.Fingerprint] = true
	}
	var rest []keys.HiddenKey
	for _, h := range hidden {
		if !here[h.Fingerprint] {
			rest = append(rest, h)
		}
	}
	if len(rest) == 0 {
		return exitOK
	}
	fmt.Fprintf(stdout, "\nHidden, not in ferrybox or %s (undo with %s keys unhide <fingerprint>):\n", tildePath(m.SSHDir), prog)
	for _, h := range rest {
		label := h.Label
		if label == "" {
			label = "-"
		}
		fmt.Fprintf(stdout, "  %s  %s\n", h.Fingerprint, filepath.Base(label))
	}
	return exitOK
}

func countKeys(n int) string {
	if n == 1 {
		return "1 key"
	}
	return fmt.Sprintf("%d keys", n)
}
