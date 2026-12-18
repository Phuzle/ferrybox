package aws

import (
	"flag"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite golden files")

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, got, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != string(want) {
		t.Errorf("%s differs:\n--- got\n%s\n--- want\n%s", name, got, want)
	}
}

func parseFile(t *testing.T, name string, kind FileKind) (*File, []byte) {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return Parse(name, kind, data), data
}

// An unedited file, and a Clone, write back byte for byte.
func TestRoundTrip(t *testing.T) {
	ins, _ := filepath.Glob("testdata/*.in")
	if len(ins) < 4 {
		t.Fatalf("testdata: %v", ins)
	}
	for _, in := range ins {
		kind := ConfigKind
		if strings.Contains(in, "credentials") {
			kind = CredentialsKind
		}
		f, data := parseFile(t, filepath.Base(in), kind)
		if string(f.Bytes()) != string(data) || string(f.Clone().Bytes()) != string(data) {
			t.Errorf("%s: round trip changed the bytes", in)
		}
	}
}

func TestParseConfig(t *testing.T) {
	f, _ := parseFile(t, "config.in", ConfigKind)
	var headers []string
	for _, s := range f.Sections {
		headers = append(headers, s.Header+"/"+s.Kind+"/"+s.Name+"/"+string(s.Owner))
	}
	want := []string{"default/default/default/yours", "profile dev/profile/dev/yours", "sso-session corp/sso-session/corp/yours",
		"profile ops/profile/ops/yours", "profile old/profile/old/ferrybox", "services local/services/local/yours", "plugins/plugins//yours"}
	if !slices.Equal(headers, want) {
		t.Errorf("sections:\n%q\nwant\n%q", headers, want)
	}
	if len(f.Warnings) != 0 {
		t.Errorf("warnings: %q", f.Warnings)
	}
	dev := f.Profile("dev")
	if v, _ := dev.Get("SOME_FUTURE_KEY"); v != "keep me exactly" {
		t.Errorf("unknown key: %q", v)
	}
	var s3 Setting
	for _, st := range dev.Settings {
		if st.Key == "s3" {
			s3 = st
		}
	}
	if s3.Value != "" || len(s3.Sub) != 2 || s3.Line != 15 {
		t.Errorf("nested s3: %+v", s3)
	}
	if v, _ := f.Profile("ops").Get("region"); v != "ap-south-1" {
		t.Errorf("Region: (colon, capitals) = %q", v)
	}
	if v, _ := f.Profile("default").Get("cli_pager"); v != "" {
		t.Errorf("empty value: %q", v)
	}
}

func TestParseMessy(t *testing.T) {
	f, _ := parseFile(t, "messy.in", ConfigKind)
	want := []string{
		"messy.in:1: setting before any [section]",
		"messy.in:4: not a setting",
		"messy.in:5: [profile a] appears more than once; the first one counts",
	}
	if !slices.Equal(f.Warnings, want) {
		t.Errorf("warnings:\n%q\nwant\n%q", f.Warnings, want)
	}
	if v, _ := f.Profile("a").Get("region"); v != "x" {
		t.Errorf("first section counts: %q", v)
	}
}

// Edits change only the lines they touch; the result is a golden file.
func TestEditConfig(t *testing.T) {
	orig, _ := parseFile(t, "config.in", ConfigKind)
	f := orig.Clone()
	must := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	must(f.Set("profile dev", "region", "eu-central-1"))        // "key = value" stays spaced
	must(f.Set("default", "output", "text"))                    // "key=value" stays tight
	must(f.Set("profile ops", "region", "us-east-2"))           // "Region:" keeps its spelling
	must(f.Set("profile dev", "duration_seconds", "3600"))      // new key after the nested s3 lines... and the unknown key
	must(f.Set("sso-session ferry", "sso_region", "eu-west-1")) // new section at the end, marked
	must(f.Set("sso-session ferry", "sso_start_url", "https://fake.awsapps.com/start"))
	if !f.RemoveSection("profile old") || f.RemoveSection("profile nope") {
		t.Error("RemoveSection")
	}
	if !f.Unset("services local", "s3") || f.Unset("services local", "s3") {
		t.Error("Unset nested")
	}
	if string(orig.Bytes()) == string(f.Bytes()) {
		t.Fatal("Clone shares lines")
	}
	golden(t, "config.edited.golden", f.Bytes())
	golden(t, "config.diff.golden", []byte(Diff(orig, f)))
	if s := f.Section("sso-session ferry"); s == nil || s.Owner != OwnerFerrybox {
		t.Errorf("new section: %+v", s)
	}
	if Diff(orig, orig.Clone()) != "" {
		t.Error("Diff of equal files")
	}
}

func TestEditRefuses(t *testing.T) {
	f, _ := parseFile(t, "config.in", ConfigKind)
	for _, c := range [][3]string{
		{"profile x]", "region", "a"},
		{"profile x\n[y", "region", "a"},
		{"profile x", "re gion", "a"},
		{"profile x", "region", "a\nb = c"},
		{"profile x", "region", " a"},
		{"profile dev", "s3", "x"}, // has nested settings
	} {
		if err := f.Set(c[0], c[1], c[2]); err == nil {
			t.Errorf("Set(%q, %q, %q) accepted", c[0], c[1], c[2])
		}
	}
}

func TestEditCRLFAndEmpty(t *testing.T) {
	f, _ := parseFile(t, "crlf-no-final-newline.in", ConfigKind)
	f.Set("default", "output", "json")
	f.Set("profile new", "region", "x")
	want := "[profile crlf]\r\nregion = x\r\n\r\n# c\r\n[default]\r\nregion = y\r\noutput = json\r\n\r\n" + Marker + "\r\n[profile new]\r\nregion = x\r\n"
	if got := string(f.Bytes()); got != want {
		t.Errorf("crlf:\n%q\nwant\n%q", got, want)
	}

	e := Parse("credentials", CredentialsKind, nil)
	if h := e.ProfileHeader("ci"); h != "ci" {
		t.Errorf("credentials header %q", h)
	}
	e.Set(e.ProfileHeader("ci"), "aws_access_key_id", "fake")
	if got := string(e.Bytes()); got != Marker+"\n[ci]\naws_access_key_id = fake\n" {
		t.Errorf("empty file: %q", got)
	}
	if p := e.Profile("ci"); p == nil || p.Owner != OwnerFerrybox {
		t.Errorf("credentials profile: %+v", p)
	}
}
