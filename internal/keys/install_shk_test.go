//go:build unix

package keys

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// StrictHostKeyChecking is only ever tightened: a user's yes stays yes;
// no, accept-new or an unknown value become ask.
func TestInstallHostKeyCheckingOnlyTightens(t *testing.T) {
	g, _ := Generate(nil, Ed25519, 0, "", nil)
	k := Key{Name: "k", PublicKey: AuthorizedLine(g.Pub, "k")}
	for _, tc := range []struct {
		g       string // what ssh -G prints ("" : ssh -G fails)
		wantAsk bool
	}{
		{"true", false}, {"ask", false}, {"false", true}, {"accept-new", true}, {"", true},
	} {
		dir := t.TempDir()
		log := filepath.Join(dir, "args")
		gLine := "echo stricthostkeychecking " + tc.g + "; exit 0"
		if tc.g == "" {
			gLine = "exit 255"
		}
		fake := filepath.Join(dir, "ssh")
		os.WriteFile(fake, []byte("#!/bin/sh\n"+
			"if [ \"$1\" = -G ]; then "+gLine+"; fi\n"+
			"printf '%s\\n' \"$@\" > "+log+"\n"+
			"cat > /dev/null; echo ferrybox:added\n"), 0o755)
		r := Remote{SSH: fake}
		if _, err := r.run(context.Background(), "host", "install", k); err != nil {
			t.Fatalf("%q: %v", tc.g, err)
		}
		args, _ := os.ReadFile(log)
		if got := strings.Contains(string(args), "StrictHostKeyChecking=ask"); got != tc.wantAsk {
			t.Errorf("ssh -G says %q: StrictHostKeyChecking=ask added = %v, want %v", tc.g, got, tc.wantAsk)
		}
		if strings.Contains(string(args), "StrictHostKeyChecking=no") {
			t.Error("StrictHostKeyChecking=no")
		}
	}
}
