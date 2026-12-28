package serversetup

import (
	"math/rand/v2"
	"strings"
	"testing"
	"time"
	"unicode"
)

func TestCleanLog(t *testing.T) {
	for in, want := range map[string]string{
		"plain\ttext\n":                   "plain\ttext\n",
		"\x1b[31mred\x1b[0m":              "red",
		"\x1b]0;title\x07x":               "x",
		"\x1b]8;;http://evil\x1b\\link":   "link",
		"\x1bPq evil \x1b\\x":             "x",
		"10%\r20%\r\n":                    "10%\n20%\n",
		"a\x00b\x07c\x7fd":                "abcd",
		"user\u202egnp.exe\u2066 \u200bx": "usergnp.exe x",
		"caf\u00e9 \u2028x":               "caf\u00e9 x",
		"bad \xff byte":                   "bad \ufffd byte",
		"\u009b31mred":                    "31mred",
		"\x1b":                            "",
	} {
		if got, n := cleanLog([]byte(in), true); got != want || n != len(in) {
			t.Errorf("%q: %q (%d of %d), want %q", in, got, n, len(in), want)
		}
	}
	// Cut anywhere, the pieces give the same text.
	in := []byte("\x1b[1;31mred\x1b[0m caf\u00e9 \x1b]0;a title\x07x\r\ny\rz \u202e\u65e5\u672c \x1b(Bend\n")
	whole, _ := cleanLog(in, true)
	for range 500 {
		var out strings.Builder
		at := 0
		for have := 0; have < len(in); {
			have = min(len(in), have+1+rand.IntN(7))
			text, n := cleanLog(in[at:have], have == len(in))
			out.WriteString(text)
			at += n
		}
		if out.String() != whole {
			t.Fatalf("%q, want %q", out.String(), whole)
		}
	}
}

func FuzzCleanLog(f *testing.F) {
	f.Add([]byte("\x1b[31mred\x1b[0m\r\n"))
	f.Add([]byte("\x1b[1;1;1;"))
	f.Fuzz(func(t *testing.T, b []byte) {
		text, n := cleanLog(b, true)
		if n != len(b) {
			t.Fatalf("%d of %d", n, len(b))
		}
		if strings.ContainsFunc(text, func(r rune) bool { return r != '\n' && r != '\t' && (unicode.IsControl(r) || hidden(r)) }) {
			t.Fatalf("%q", text)
		}
	})
}

func TestParseFacts(t *testing.T) {
	out := "FERRYBOX_FACT login_url=https://login.tailscale.com/a/1b2c\nFERRYBOX_FACT reboot_needed=yes\nFERRYBOX_FACT x=y\n"
	if f := parseFacts("tailscale", out); len(f) != 2 {
		t.Error(f)
	}
	for _, bad := range []string{"http://login.tailscale.com/a", "https://login.tailscale.com.evil.example/a", "https://login.tailscale.com@evil.example/a",
		"https://evil.example/login.tailscale.com", "javascript:alert(1)", "https://login.tailscale.com/\"onload=x", "https://login.tailscale.com:444/a"} {
		if f := parseFacts("tailscale", "FERRYBOX_FACT login_url="+bad); len(f) != 0 {
			t.Errorf("%s: %v", bad, f)
		}
	}
	if f := parseFacts("docker", "FERRYBOX_FACT login_url=https://login.tailscale.com/a/1b2c"); len(f) != 0 {
		t.Error(f)
	}
}

func TestAdminFacts(t *testing.T) {
	good := "FERRYBOX_FACT admin_page=tunnel\nFERRYBOX_FACT admin_ports=8000,6001,6002\n"
	if f := parseFacts("coolify", good); f["admin_page"] != "tunnel" || f["admin_ports"] != "8000,6001,6002" {
		t.Error(f)
	}
	for step, out := range map[string]string{"docker": good, "dokploy": "FERRYBOX_FACT admin_ports=8000,6001,6002\nFERRYBOX_FACT admin_page=open",
		"coolify": "FERRYBOX_FACT admin_ports=22\nFERRYBOX_FACT admin_ports=8000;reboot\nFERRYBOX_FACT admin_ports=\nFERRYBOX_FACT admin_page="} {
		if f := parseFacts(step, out); len(f) != 0 {
			t.Errorf("%s: %v", step, f)
		}
	}
}

func TestParseGuard(t *testing.T) {
	u := unitOf{run: "abcdef", step: "sshd", attempt: 1}
	for out, want := range map[string]guardSaid{
		"ferrybox:waiting id=abcdef-sshd-1 kind=sshd left=86\n":        {state: "waiting", left: 86},
		"noise\nferrybox:put_back id=abcdef-sshd-1 kind=sshd why=time": {state: "put_back", why: "time"},
		"ferrybox:kept id=abcdef-sshd-1 kind=sshd\n":                   {state: "kept"},
	} {
		if got, err := parseGuard(u, out); err != nil || got != want {
			t.Errorf("%q: %+v %v", out, got, err)
		}
	}
	for _, out := range []string{"", "kept", "ferrybox:", "ferrybox:kept", "ferrybox:kept id=other-sshd-1", "ferrybox:ok id=abcdef-sshd-1"} {
		if got, err := parseGuard(u, out); err == nil {
			t.Errorf("%q: %+v", out, got)
		}
	}
}

func TestParsePart(t *testing.T) {
	p, err := parsePart("ferrybox:step unit=active started=yes size=12 state=running\nhello", 0)
	if err != nil || !p.active || !p.begun || string(p.content) != "hello" || p.ended() {
		t.Errorf("%+v %v", p, err)
	}
	if p, err := parsePart("ferrybox:step unit= started=yes size=0 state=running\n", 0); err != nil || !p.active {
		t.Errorf("no answer of systemd ends a step: %+v %v", p, err)
	}
	if p, err := parsePart("ferrybox:none\n", 0); err != nil || p.there {
		t.Errorf("%+v %v", p, err)
	}
	for _, out := range []string{"", "hello", "ferrybox:step unit=active started=yes size=3 state=running\n", "ferrybox:step unit=active started=yes size=-1 state=running\n",
		"ferrybox:step unit=active started=yes size=12 state=end install 0; rm\n"} {
		if p, err := parsePart(out, 5); err == nil {
			t.Errorf("%q: %+v", out, p)
		}
	}
}

func TestParseLook(t *testing.T) {
	s := &session{user: "root", how: "root", conn: "192.0.2.7 50000 192.0.2.1 2222"}
	good := "uid=0\nos_id=ubuntu\nos_version=\"24.04\"\nos_name=\"Ubuntu 24.04.1 LTS\"\narch=x86_64\nhostname=vps\ntimezone=Etc/UTC\nswap_kb=2097152\nreboot=yes\nsystemd=yes\n" +
		"machine=0123456789abcdef0123456789abcdef\nlogins=0\nsshd_port=22\nsshd_permitrootlogin=without-password\nsshd_passwordauthentication=yes\nfirewall=none\n"
	l := parseLook(good, s, time.Now())
	if !l.OS.Supported || !l.New || len(l.Reasons) != 3 || l.SSH.RootLogin != "prohibit-password" || !l.SSH.PasswordLogin || l.SwapMB != 2048 || !l.RebootNeeded ||
		len(l.SSH.Ports) != 2 || l.kept.Machine == "" || l.Sudo != "free" || l.Timezone != "Etc/UTC" {
		t.Errorf("%+v", l)
	}
	l = parseLook(good+"state="+`{"format":1,"user":"deploy","applied":[{"id":"user","version":"1","at":"2026-12-01T10:00:00Z"},{"id":"../x","version":"1","at":"2026-12-01T10:00:00Z"}]}`+"\n", s, time.Now())
	if l.New || len(l.Applied) != 1 || l.kept.User != "deploy" {
		t.Errorf("%+v", l)
	}
	l = parseLook(good+"memory_kb=2015000\ndisk_kb=90000000\ndisk_kb=20000000\ndisk_kb=\nroom=yes\ndocker_use=inactive 0 0\ntaken=tcp 3000 node\ntaken=tcp 3000 node\nbegun=coolify\nbegun=x\nshut=dokploy\n", s, time.Now())
	if r := l.kept.Room; l.MemoryMB != 1967 || l.DiskFreeMB != 0 || !r.Read || r.DockerUse != "inactive 0 0" || len(r.Taken) != 1 || r.Taken[0].String() != "3000 (node)" ||
		strings.Join(r.Begun, " ") != "coolify" || strings.Join(r.Shut, " ") != "dokploy" {
		t.Errorf("%+v %+v", l, r)
	}
	// Nothing of a server that answers garbage gets through as it is.
	bad := "os_id=ubuntu; rm\nos_version=24.04\x1b[1m\nos_name=\x1b]0;x\x07" + strings.Repeat("A", 4000) + "\narch=<script>\nhostname=a b\ntimezone=../../etc\nswap_kb=-5\nfirewall=evil\n" +
		"sshd_port=99999\nsshd_port=x\nsshd_permitrootlogin=perhaps\nmachine=zz\nstate={\"format\":7}\n" + strings.Repeat("x\n", 200000)
	l = parseLook(bad, &session{how: "none"}, time.Now())
	if l.OS.Supported || l.OS.ID != "" || l.Arch != "" || l.Hostname != "" || l.Timezone != "" || l.SwapMB != 0 || l.Firewall != "unknown" || len(l.SSH.Ports) != 0 ||
		l.SSH.RootLogin != "" || l.kept.Machine != "" || len(l.OS.Name) > 100 || strings.Contains(l.OS.Name, "\x1b") {
		t.Errorf("%+v", l)
	}
}

func TestLaunchQuotes(t *testing.T) {
	u := unitOf{run: "abcdef", step: "x", attempt: 2}
	p := rehash(Plugin{ID: "x", Files: []File{{"check.sh", "echo '@RUN@ $(id)'\n"}}})
	s, err := u.launch(p, map[string]string{"FB_NAME": "a b"}, time.Hour)
	if err != nil || !strings.Contains(s, "@RUN@ $(id)") || !strings.Contains(s, "ferrybox-setup-abcdef-x-2") {
		t.Errorf("%v\n%s", err, s)
	}
	for k, v := range map[string]string{"FB_X": "$(id)", "PATH": "x", "FB_Y": "a\nb", "FB_Z": "it's", "FB_W": "`id`"} {
		if _, err := u.launch(p, map[string]string{k: v}, time.Hour); err == nil {
			t.Errorf("%s=%q goes through", k, v)
		}
	}
	p.Files[0].Name = "../check.sh"
	if _, err := u.launch(p, nil, time.Hour); err == nil {
		t.Error("a file outside the folder")
	}
	if _, err := (unitOf{run: "a b", step: "x"}).launch(p, nil, time.Hour); err == nil {
		t.Error("a bad run id")
	}
}
