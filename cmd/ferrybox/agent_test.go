package main

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/keys"
	keysagent "github.com/Phuzle/ferrybox/internal/keys/agent"
	"github.com/Phuzle/ferrybox/internal/keys/store"
)

func TestAgentCommand(t *testing.T) {
	ws := filepath.Join(t.TempDir(), "my ws")
	t.Setenv("FERRYBOX_WORKSPACE", ws)
	sock := filepath.Join(ws, "agent.sock")

	code, out, errOut := runCLI("agent")
	if code != exitOK {
		t.Fatalf("exit %d: %s", code, errOut)
	}
	if !strings.HasPrefix(out, "SSH_AUTH_SOCK='"+sock+"'; export SSH_AUTH_SOCK;\n") ||
		!strings.Contains(out, `IdentityAgent "`+sock+`"`) {
		t.Errorf("sh output:\n%s", out)
	}
	if !strings.Contains(errOut, "ferrybox serve") {
		t.Errorf("no warning that nothing listens: %q", errOut)
	}
	if _, out, _ := runCLI("agent", "-config"); out != `IdentityAgent "`+sock+`"`+"\n" {
		t.Errorf("-config: %q", out)
	}
	if _, out, errOut := runCLI("agent", "-c"); out != "setenv SSH_AUTH_SOCK '"+sock+"';\n" || !strings.Contains(errOut, "IdentityAgent") {
		t.Errorf("-c: %q / %q", out, errOut)
	}
	for _, args := range [][]string{{"agent", "-c", "-config"}, {"agent", "extra"}, {"agent", "-nope"}} {
		if code, _, _ := runCLI(args...); code != exitUsage {
			t.Errorf("%v: exit %d", args, code)
		}
	}
}

func TestAgentCommandEscaping(t *testing.T) {
	ws := filepath.Join(t.TempDir(), "100% ws")
	t.Setenv("FERRYBOX_WORKSPACE", ws)
	if _, out, _ := runCLI("agent", "-config"); out != `IdentityAgent "`+strings.ReplaceAll(filepath.Join(ws, "agent.sock"), "%", "%%")+`"`+"\n" {
		t.Errorf("-config with %%: %q", out)
	}
	if _, out, _ := runCLI("agent"); !strings.HasPrefix(out, "SSH_AUTH_SOCK='"+filepath.Join(ws, "agent.sock")+"'") {
		t.Errorf("SSH_AUTH_SOCK must not be %%-escaped: %q", out)
	}
	t.Setenv("FERRYBOX_WORKSPACE", filepath.Join(t.TempDir(), `say "hi"`))
	if code, _, errOut := runCLI("agent"); code != exitError || !strings.Contains(errOut, "quote") {
		t.Errorf("quote in path: exit %d, %q", code, errOut)
	}
}

func TestAgentCommandListening(t *testing.T) {
	dir, err := os.MkdirTemp("", "fbc") // short, for the socket path
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	m := keys.NewManager(store.NewMemory(), keys.NewMemRepo(), dir)
	if _, err := m.New(context.Background(), keys.NewRequest{Name: "k"}); err != nil {
		t.Fatal(err)
	}
	srv, err := keysagent.Start(filepath.Join(dir, keysagent.SocketName), keysagent.New(m, nil, nil))
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()
	code, out, errOut := runCLI("agent", "-workspace", dir)
	if code != exitOK || errOut != "" || !strings.HasPrefix(out, "SSH_AUTH_SOCK="+srv.Path()+";") {
		t.Errorf("exit %d, stdout %q, stderr %q", code, out, errOut)
	}
}
