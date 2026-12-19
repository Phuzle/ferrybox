package main

import (
	"context"
	"encoding/json"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
	syncstore "github.com/Phuzle/ferrybox/internal/sync/store"
)

var tokenRe = regexp.MustCompile(`fbx_[A-Za-z0-9_-]{43}`)

func TestTenants(t *testing.T) {
	ws := t.TempDir()
	cli := func(args ...string) (int, string, string) {
		return runCLI(append([]string{"tenants", "-workspace", ws}, args...)...)
	}
	auth := func(token string) string {
		t.Helper()
		ctx := context.Background()
		d, err := db.Open(ctx, ws)
		if err != nil {
			t.Fatal(err)
		}
		defer d.Close()
		st, err := syncstore.Open(syncstore.Options{Dir: filepath.Join(ws, "sync"), DB: d})
		if err != nil {
			t.Fatal(err)
		}
		name, _, err := st.Authenticate(ctx, token)
		if err != nil {
			return ""
		}
		return name
	}

	code, out, errOut := cli("ls")
	if code != exitOK || !strings.Contains(out, "No tenants yet") {
		t.Fatalf("empty ls: %d %q %q", code, out, errOut)
	}
	code, out, errOut = cli("add", "acme-web")
	if code != exitOK {
		t.Fatalf("add: %d %q", code, errOut)
	}
	tok := tokenRe.FindString(out)
	if tok == "" || !strings.Contains(out, "http://"+daemon.DefaultPushAddr) || !strings.Contains(out, "shown only now") {
		t.Fatalf("add output: %q", out)
	}
	if auth(tok) != "acme-web" {
		t.Fatalf("the printed token does not authenticate")
	}
	if code, _, errOut := cli("add", "acme-web"); code != exitError || !strings.Contains(errOut, "already exists") {
		t.Errorf("duplicate add: %d %q", code, errOut)
	}
	if code, _, errOut := cli("add", "Bad_Name"); code != exitError || !strings.Contains(errOut, "not a valid tenant name") {
		t.Errorf("bad name: %d %q", code, errOut)
	}

	code, out, _ = cli("token", "acme-web")
	tok2 := tokenRe.FindString(out)
	if code != exitOK || tok2 == "" || tok2 == tok {
		t.Fatalf("token: %d %q", code, out)
	}
	if auth(tok) != "" || auth(tok2) != "acme-web" {
		t.Errorf("after a new token the old one must stop working and the new one work")
	}
	if code, _, errOut := cli("token", "nobody"); code != exitError || !strings.Contains(errOut, "no such tenant") {
		t.Errorf("token for an unknown tenant: %d %q", code, errOut)
	}

	code, out, _ = cli("ls")
	if code != exitOK || !strings.Contains(out, "acme-web") || !strings.Contains(out, "enabled") || strings.Contains(out, "fbx_") {
		t.Errorf("ls: %q", out)
	}
	code, out, _ = cli("ls", "-json")
	var ts []syncstore.Tenant
	if err := json.Unmarshal([]byte(out), &ts); code != exitOK || err != nil || len(ts) != 1 || ts[0].Name != "acme-web" {
		t.Errorf("ls -json: %q %v", out, err)
	}

	for _, args := range [][]string{{}, {"add"}, {"add", "a", "b"}, {"frob"}, {"ls", "x"}} {
		if code, _, _ := cli(args...); code != exitUsage {
			t.Errorf("%v: exit %d, want %d", args, code, exitUsage)
		}
	}
	if code, _, _ := cli("-h"); code != exitOK {
		t.Errorf("-h: exit %d", code)
	}
	if sizeText(512) != "512 B" || sizeText(1536) != "1.5 KiB" || sizeText(3<<30) != "3.0 GiB" {
		t.Errorf("sizeText: %s %s %s", sizeText(512), sizeText(1536), sizeText(3<<30))
	}
}

func TestPushURLHost(t *testing.T) {
	for in, want := range map[string]string{
		"127.0.0.1:7320": "127.0.0.1:7320",
		"0.0.0.0:7320":   "127.0.0.1:7320",
		":7320":          "127.0.0.1:7320",
		"[::]:7320":      "[::1]:7320",
		"10.0.0.5:7320":  "10.0.0.5:7320",
		"nonsense":       "nonsense",
	} {
		if got := pushURLHost(in); got != want {
			t.Errorf("%q: %q, want %q", in, got, want)
		}
	}
}
