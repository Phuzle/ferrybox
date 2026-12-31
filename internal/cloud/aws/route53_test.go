package aws

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// fakeRoute53 is an aws that writes down how it was called (arguments, the
// modes of its input file and folder, the input, its number of tries) and
// then does what how says.
func fakeRoute53(t *testing.T, how string) (a *CLI, called func() string) {
	t.Helper()
	dir := t.TempDir()
	log := filepath.Join(dir, "log")
	script := `#!/bin/sh
echo "args $*" >> "` + log + `"
echo "tries ${AWS_MAX_ATTEMPTS:-default}" >> "` + log + `"
for a in "$@"; do case "$a" in file://*)
	f=${a#file://}
	echo "mode $(ls -ld "$f" | cut -c1-10) $(ls -ld "$(dirname "$f")" | cut -c1-10)" >> "` + log + `"
	echo "input $(cat "$f")" >> "` + log + `"
esac; done
` + how + "\n"
	bin := filepath.Join(dir, "aws")
	if err := os.WriteFile(bin, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(dir, ".aws"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".aws", "config"), []byte("[profile corp]\nregion = eu-west-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("AWS_MAX_ATTEMPTS", "")
	os.Unsetenv("AWS_MAX_ATTEMPTS")
	return &CLI{Paths: Paths{Home: dir}, Path: bin, TempDir: filepath.Join(dir, "tmp"), Log: slog.New(slog.DiscardHandler)}, func() string {
		b, _ := os.ReadFile(log)
		return string(b)
	}
}

func noInputsLeft(t *testing.T, a *CLI) {
	t.Helper()
	left, err := os.ReadDir(a.TempDir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range left {
		t.Errorf("left behind: %s", e.Name())
	}
}

func TestRoute53Input(t *testing.T) {
	a, called := fakeRoute53(t, `echo '{"ok":1}'`)
	out, err := a.Route53(context.Background(), "corp", ChangeResourceRecordSets, map[string]string{"HostedZoneId": "Z1SECRETPLACE"})
	if err != nil || strings.TrimSpace(string(out)) != `{"ok":1}` {
		t.Fatalf("%q %v", out, err)
	}
	log := called()
	args, _, _ := strings.Cut(log, "\n")
	if strings.Contains(args, "Z1SECRETPLACE") {
		t.Errorf("the input is in the arguments: %s", args)
	}
	for _, want := range []string{"mode -rw------- drwx------", `input {"HostedZoneId":"Z1SECRETPLACE"}`, "tries 1\n"} {
		if !strings.Contains(log, want) {
			t.Errorf("no %q in:\n%s", want, log)
		}
	}
	noInputsLeft(t, a)
	if _, err := a.Route53(context.Background(), "corp", ListHostedZones, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(called(), "tries default\n") {
		t.Error("a read may be tried again")
	}
	if _, err := a.Route53(context.Background(), "corp", "delete-hosted-zone", nil); err == nil || strings.Contains(called(), "delete-hosted-zone") {
		t.Errorf("another operation ran: %v", err)
	}
}

// A profile name can't be an option, another file or a profile the user does
// not have: aws is not even started.
func TestRoute53Profile(t *testing.T) {
	a, called := fakeRoute53(t, `echo '{}'`)
	for _, p := range []string{"", "other", "--endpoint-url=http://127.0.0.1:1", "-h", "file:///etc/hosts", "corp --debug", "../corp", "corp\n", "CORP", "profile corp"} {
		if _, err := a.Route53(context.Background(), p, ListHostedZones, nil); err == nil {
			t.Errorf("%q: no error", p)
		}
	}
	if _, err := a.Route53(context.Background(), "other", ListHostedZones, nil); !errors.Is(err, ErrNoProfile) {
		t.Errorf("not in the config: %v", err)
	}
	if got := called(); got != "" {
		t.Errorf("aws ran:\n%s", got)
	}
}

// What a failure says about a write: refused, or maybe done. The input file
// is gone after each.
func TestRoute53Errors(t *testing.T) {
	for _, c := range []struct {
		name, how string
		maybe     bool
		code      string
	}{
		{"refused", `echo 'An error occurred (InvalidChangeBatch) when calling the ChangeResourceRecordSets operation: [Tried to create resource record set but it already exists]' >&2; exit 254`, false, "InvalidChangeBatch"},
		{"no answer", `echo 'Read timeout on endpoint URL: "https://route53.amazonaws.com/"' >&2; exit 255`, true, ""},
		{"closed", `echo 'Connection was closed before we received a valid response from endpoint URL' >&2; exit 255`, true, ""},
		{"not reached", `echo 'Could not connect to the endpoint URL: "https://route53.amazonaws.com/"' >&2; exit 255`, false, ""},
		{"AWS failed", `echo 'An error occurred (InternalFailure) when calling the ChangeResourceRecordSets operation: x' >&2; exit 254`, true, "InternalFailure"},
		{"silent", `exit 1`, true, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			a, _ := fakeRoute53(t, c.how)
			_, err := a.Route53(context.Background(), "corp", ChangeResourceRecordSets, map[string]string{"a": "b"})
			var e *Route53Error
			if !errors.As(err, &e) || e.Maybe != c.maybe || e.Code != c.code {
				t.Errorf("%#v", err)
			}
			noInputsLeft(t, a)
		})
	}
	a, _ := fakeRoute53(t, `echo 'Error loading SSO Token: Token for corp does not exist' >&2; exit 255`)
	if _, err := a.Route53(context.Background(), "corp", ListHostedZones, nil); !errors.Is(err, ErrSignedOut) {
		t.Errorf("signed out: %v", err)
	}
}

func TestRoute53Killed(t *testing.T) {
	a, called := fakeRoute53(t, `sleep 60`)
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		for !strings.Contains(called(), "input ") {
			time.Sleep(20 * time.Millisecond)
		}
		cancel()
	}()
	start := time.Now()
	_, err := a.Route53(ctx, "corp", ChangeResourceRecordSets, map[string]string{"a": "b"})
	var e *Route53Error
	if !errors.As(err, &e) || !e.Maybe || !errors.Is(err, context.Canceled) {
		t.Errorf("%v", err)
	}
	if time.Since(start) > 20*time.Second {
		t.Error("aws was not killed")
	}
	noInputsLeft(t, a)
}
