package unit

import (
	"os"
	"os/exec"
	"reflect"
	"regexp"
	"strings"
	"testing"
)

// TestPrint writes the scripts for a look at them, and for shellcheck.
func TestPrint(t *testing.T) {
	dir := os.Getenv("FERRYBOX_PRINT_SCRIPTS")
	if dir == "" {
		t.Skip("set FERRYBOX_PRINT_SCRIPTS to a folder to get the scripts")
	}
	for name, text := range map[string]string{
		"install.sh": InstallScript(Install{Dir: "/tmp/up", SHA256: os.Getenv("SUM"), SSHUser: "root", Health: os.Getenv("HEALTH") != ""}),
		"remove.sh":  RemoveScript(), "leave.sh": LeaveScript("00000000000000aa", false), "check.sh": CheckScript(), "put.sh": PutConfig(),
	} {
		if err := os.WriteFile(dir+"/"+name, []byte(text), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func shell(t *testing.T) string {
	for _, s := range []string{"dash", "sh"} {
		if p, err := exec.LookPath(s); err == nil {
			return p
		}
	}
	t.Skip("no sh here")
	return ""
}

func TestScripts(t *testing.T) {
	sh := shell(t)
	nasty := Install{Dir: "/tmp/it's $(touch x) `y`", SHA256: strings.Repeat("a", 64), SSHUser: `a"b'c; exit`, Health: true}
	join := nasty
	join.Seat, join.Keep, join.Shared = "$(touch x)", true, true
	for name, text := range map[string]string{"install": InstallScript(nasty), "join": InstallScript(join), "remove": RemoveScript(), "leave": LeaveScript("00000000000000aa", true),
		"check": CheckScript(), "put": PutConfig(), "put at": PutConfigAt("00000000000000aa")} {
		cmd := exec.Command(sh, "-n")
		cmd.Stdin = strings.NewReader(text)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Errorf("%s: %v %s", name, err, out)
		}
		// What a removal takes is written out, never put together: a
		// variable that is empty by mistake would take something else. But a
		// seat's name is looked at first, and cannot be empty there.
		text = strings.ReplaceAll(text, `"/var/lib/ferrybox-probe/seats/${seat:?}"`, "/var/lib/ferrybox-probe/seats/one")
		for _, line := range strings.Split(text, "\n") {
			if m := regexp.MustCompile(`\brm -r?f+ (.*)`).FindStringSubmatch(line); m != nil && strings.ContainsAny(strings.Split(m[1], ";")[0], "$*`") {
				t.Errorf("%s removes what is not written out: %s", name, line)
			}
		}
	}
	// A value comes out as it went in.
	out, err := exec.Command(sh, "-c", "printf %s "+quote(nasty.Dir+nasty.SSHUser)).Output()
	if err != nil || string(out) != nasty.Dir+nasty.SSHUser {
		t.Errorf("%q %v", out, err)
	}
}

// A script that arrives cut must do nothing, wherever it was cut.
func TestCutScript(t *testing.T) {
	sh := shell(t)
	const mark = "THIS-RAN"
	text := script("\necho " + mark + "\necho two\n")
	if out, _ := exec.Command(sh, "-c", text).CombinedOutput(); !strings.Contains(string(out), mark) {
		t.Fatalf("whole: %s", out)
	}
	for i := range len(text) - len("main\n") {
		cmd := exec.Command(sh, "-s")
		cmd.Stdin = strings.NewReader(text[:i])
		if out, _ := cmd.CombinedOutput(); strings.Contains(string(out), mark+"\n") {
			t.Fatalf("it ran when cut at %d", i)
		}
	}
	for _, s := range []string{InstallScript(Install{}), RemoveScript(), CheckScript()} {
		if !strings.HasPrefix(s, "main() {\n") || !strings.HasSuffix(s, "\n}\nmain\n") || strings.Count(s, "\n}\nmain\n") != 1 {
			t.Error("a script that is not all in a function")
		}
	}
}

func TestStepOf(t *testing.T) {
	if s, ok := StepOf("ferrybox-step copy\r\n"); !ok || s != StepCopy {
		t.Error(s, ok)
	}
	if _, ok := StepOf("copy"); ok {
		t.Error("any line is a step")
	}
	for script, steps := range map[string][]string{InstallScript(Install{}): {StepCopy, StepUser, StepStart}, RemoveScript(): {StepStop, StepRemove}} {
		at := 0
		for _, s := range steps {
			i := strings.Index(script[at:], "\nstep "+s+"\n")
			if i < 0 {
				t.Fatalf("no step %s, or not in order", s)
			}
			at += i
		}
	}
}

func TestParseCheck(t *testing.T) {
	good := `Welcome to this server!
fbx_id=ubuntu
fbx_version=24.04
fbx_name=Ubuntu 24.04.4 LTS
fbx_arch=x86_64
fbx_kernel=6.8.0-117-generic
fbx_systemd=255
fbx_cgroup2=1
fbx_docker=1
fbx_root=free
fbx_running=0
fbx_health=0
fbx_end=1
`
	f, err := ParseCheck(good)
	want := Found{OS: "Ubuntu 24.04.4 LTS", Arch: "amd64", Kernel: "6.8.0-117-generic", Systemd: 255, Root: "free", Docker: true}
	if err != nil || f != want {
		t.Errorf("%+v %v", f, err)
	}
	for _, c := range []struct{ old, new, reason string }{
		{"fbx_systemd=255\n", "", "no_systemd"}, {"fbx_id=ubuntu", "fbx_id=alpine", "os"}, {"=24.04\n", "=20.04\n", "os"}, {"=24.04\n", "=\n", "os"},
		{"x86_64", "riscv64", "arch"}, {"cgroup2=1", "cgroup2=0", "old_kernel"}, {"fbx_id=ubuntu\nfbx_version=24.04", "fbx_id=debian\nfbx_version=12", ""},
		{"fbx_id=ubuntu\nfbx_version=24.04", "fbx_id=debian\nfbx_version=11", "os"},
	} {
		if f, err := ParseCheck(strings.Replace(good, c.old, c.new, 1)); err != nil || f.Reason != c.reason {
			t.Errorf("%s: %q %v", c.new, f.Reason, err)
		}
	}
	for _, bad := range []string{"", "hello", strings.TrimSuffix(good, "fbx_end=1\n"), strings.Replace(good, "root=free", "root=x", 1)} {
		if _, err := ParseCheck(bad); err == nil {
			t.Errorf("taken: %q", bad)
		}
	}
	if f, _ := ParseCheck(good + "fbx_installed=0.5.0\nfbx_running=1\nfbx_leftovers=1\n"); f.Installed != "0.5.0" || !f.Running || !f.Leftovers {
		t.Errorf("%+v", f)
	}
}

func TestFiles(t *testing.T) {
	// What people are told is what the script makes.
	all := InstallScript(Install{Health: true})
	for _, f := range Files(true) {
		if !strings.Contains(all, f.Path[strings.LastIndex(f.Path, "/")+1:]) || f.What == "" {
			t.Errorf("%+v", f)
		}
	}
	if a, b := Files(false), Files(true); len(a) >= len(b) || !reflect.DeepEqual(a, b[:len(a)]) {
		t.Error("the health part adds nothing, or changes the rest")
	}
	s := Service("K", "H")
	for _, line := range []string{"CPUQuota=5%", "CPUWeight=5", "MemoryMax=32M", "MemorySwapMax=0", "Nice=19", "IOSchedulingClass=idle", "OOMScoreAdjust=1000",
		"CapabilityBoundingSet=", "NoNewPrivileges=yes", "ProtectSystem=strict", "NoExecPaths=/", "User=ferrybox-probe"} {
		if !strings.Contains(s, "\n"+line+"\n") {
			t.Errorf("the unit does not say %s", line)
		}
	}
}
