package main

import (
	"bytes"
	"strings"
	"testing"

	"github.com/Phuzle/ferrybox/internal/ns"
)

func runCLI(args ...string) (code int, stdout, stderr string) {
	var out, errOut bytes.Buffer
	code = run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func TestVersion(t *testing.T) {
	code, out, errOut := runCLI("version")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d (stderr %q)", code, exitOK, errOut)
	}
	want := "ferrybox " + version + " (commit " + commit + ", built " + date + ")\nnamespace " + ns.Name() + "\n"
	if out != want {
		t.Errorf("stdout = %q, want %q", out, want)
	}
}

func TestVersionShort(t *testing.T) {
	for _, args := range [][]string{{"version", "-short"}, {"version", "--short"}} {
		code, out, _ := runCLI(args...)
		if code != exitOK || out != version+"\n" {
			t.Errorf("%v: code %d, stdout %q; want %d, %q", args, code, out, exitOK, version+"\n")
		}
	}
}

func TestVersionNamespace(t *testing.T) {
	t.Setenv(ns.Env, "ferrybox-t1")
	if code, out, _ := runCLI("version", "-namespace"); code != exitOK || out != "ferrybox-t1\n" {
		t.Errorf("version -namespace: code %d, stdout %q", code, out)
	}
	if code, _, _ := runCLI("version", "-namespace", "-short"); code != exitUsage {
		t.Errorf("version -namespace -short: code %d, want %d", code, exitUsage)
	}
}

func TestVersionFlagAliases(t *testing.T) {
	for _, arg := range []string{"-v", "--version"} {
		code, out, _ := runCLI(arg)
		if code != exitOK || !strings.HasPrefix(out, "ferrybox "+version) {
			t.Errorf("%s: code %d, stdout %q", arg, code, out)
		}
	}
}

func TestVersionRejectsArgs(t *testing.T) {
	if code, _, _ := runCLI("version", "extra"); code != exitUsage {
		t.Errorf("exit code = %d, want %d", code, exitUsage)
	}
	if code, _, _ := runCLI("version", "-nope"); code != exitUsage {
		t.Errorf("bad flag: exit code = %d, want %d", code, exitUsage)
	}
}

func TestNoArgsPrintsUsage(t *testing.T) {
	code, _, errOut := runCLI()
	if code != exitUsage {
		t.Errorf("exit code = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(errOut, "Usage: ferrybox") {
		t.Errorf("stderr missing usage: %q", errOut)
	}
}

func TestHelpListsEveryCommand(t *testing.T) {
	code, out, _ := runCLI("help")
	if code != exitOK {
		t.Fatalf("exit code = %d, want %d", code, exitOK)
	}
	for _, name := range []string{"serve", "setup", "status", "doctor", "keys", "ssh", "hosts", "version"} {
		if !strings.Contains(out, "  "+name+" ") {
			t.Errorf("help does not list %q:\n%s", name, out)
		}
	}
}

func TestUnknownCommand(t *testing.T) {
	code, _, errOut := runCLI("frobnicate")
	if code != exitUsage {
		t.Errorf("exit code = %d, want %d", code, exitUsage)
	}
	if !strings.Contains(errOut, `unknown command "frobnicate"`) {
		t.Errorf("stderr = %q", errOut)
	}
}

func TestStubs(t *testing.T) {
	built := map[string]bool{"version": true, "serve": true, "status": true, "keys": true, "setup": true, "doctor": true, "agent": true, "tenants": true, "hosts": true, "ssh": true, "forwards": true, "snapshots": true, "sync": true, "restore": true, "knownhosts": true, "drop": true, "prompts": true, "activity": true, "password": true, "aws": true, "completion": true, "upgrade": true, "kube": true, "timeline": true, "docker": true, "approve": true, "setup-server": true, "plugins": true, "alerts": true}
	for _, c := range commands {
		if built[c.name] {
			continue
		}
		t.Run(c.name, func(t *testing.T) {
			code, _, errOut := runCLI(c.name)
			if code != exitError || !strings.Contains(errOut, "not implemented yet") {
				t.Errorf("code %d, stderr %q", code, errOut)
			}
			if code, _, _ := runCLI(c.name, "-h"); code != exitOK {
				t.Errorf("-h: exit code = %d, want %d", code, exitOK)
			}
		})
	}
}
