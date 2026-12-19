package aws

import (
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
)

var update = flag.Bool("update", false, "rewrite golden files")

// The testdata files spell the Marker as the installed ferrybox writes it.
// Tests run in the namespace of the build (ferrybox-dev), so the files are
// read with this build's Marker (withMarker) and written back with the
// release one (releaseMarkers).
var (
	releaseMarkerRE = regexp.MustCompile(`# managed by ferrybox(\r?\n)`)
	markerRE        = regexp.MustCompile(regexp.QuoteMeta(Marker) + `(\r?\n)`)
)

func withMarker(b []byte) []byte { return releaseMarkerRE.ReplaceAll(b, []byte(Marker+"$1")) }

func releaseMarkers(b []byte) []byte {
	return markerRE.ReplaceAll(b, []byte("# managed by ferrybox$1"))
}

func golden(t *testing.T, name string, got []byte) {
	t.Helper()
	path := filepath.Join("testdata", name)
	if *update {
		if err := os.WriteFile(path, releaseMarkers(got), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	want, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	want = withMarker(want)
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
	data = withMarker(data)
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
		"messy.in:5: [profile a] appears more than once; the AWS CLI refuses the file until one is removed",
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

// A line continues a setting only when it is indented more than the
// setting's own line (configparser); tabs and spaces count one each.
func TestIndentedSettings(t *testing.T) {
	f, data := parseFile(t, "indented.in", ConfigKind)
	if string(f.Bytes()) != string(data) {
		t.Fatal("round trip")
	}
	var got []string
	for _, s := range f.Sections {
		for _, st := range s.Settings {
			got = append(got, fmt.Sprintf("[%s] %s=%s sub=%d", s.Header, st.Key, st.Value, len(st.Sub)))
		}
	}
	want := []string{
		"[sso-session corp] sso_start_url=https://example.awsapps.com/start sub=0",
		"[sso-session corp] sso_region=eu-west-1 sub=0",
		"[profile dev] region=us-east-1 sub=0",
		"[profile dev] s3= sub=2",
		"[profile dev] output=json sub=0",
		// "\tsso_session" (indent 1) is a key of its own after "  region"
		// (indent 2), so the "  s3 =" block after it (indent 2) continues
		// sso_session, as configparser reads it.
		"[profile tabs-and-spaces] region=x sub=0",
		"[profile tabs-and-spaces] sso_session=corp sub=3",
		"[profile deeper] region=a sub=1",
		"[profile deeper] other=b sub=0",
	}
	if !slices.Equal(got, want) {
		t.Errorf("settings:\n%s\nwant\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if len(f.Warnings) != 0 {
		t.Errorf("warnings: %q", f.Warnings)
	}

	// Editing a same-indent section replaces its key and adds new keys at
	// the same indent: no duplicate key for the AWS CLI to refuse.
	e := f.Clone()
	for _, kv := range [][3]string{
		{"sso-session corp", "sso_start_url", "https://fake.awsapps.com/start"},
		{"sso-session corp", "sso_region", "us-east-1"},
		{"sso-session corp", "sso_registration_scopes", "sso:account:access"},
		{"profile dev", "output", "text"},
		{"profile dev", "region", "eu-west-2"},
		{"profile tabs-and-spaces", "sso_region", "eu-west-1"},
	} {
		if err := e.Set(kv[0], kv[1], kv[2]); err != nil {
			t.Fatal(err)
		}
	}
	golden(t, "indented.edited.golden", e.Bytes())
	again := Parse("x", ConfigKind, e.Bytes())
	if len(again.Warnings) != 0 {
		t.Errorf("edited file has warnings: %q", again.Warnings)
	}
	if s := again.Section("sso-session corp"); len(s.Settings) != 3 {
		t.Errorf("corp: %+v", s.Settings)
	}
}

func TestRepeatedKeyWarns(t *testing.T) {
	f := Parse("c", ConfigKind, []byte("[default]\nregion = a\nRegion: b\n[profile x]\nregion = c\n"))
	if len(f.Warnings) != 1 || !strings.Contains(f.Warnings[0], "c:3: region is already set in [default] on line 2") {
		t.Errorf("warnings: %q", f.Warnings)
	}
}

func TestDiffHidesColonSecrets(t *testing.T) {
	old := Parse("credentials", CredentialsKind, []byte("[a]\naws_secret_access_key: old-fake\naws_session_token :tok-fake\n"))
	e := old.Clone()
	e.Set("a", "aws_secret_access_key", "new-fake")
	e.Set("a", "aws_session_token", "tok2-fake")
	d := Diff(old, e)
	if strings.Contains(d, "fake") || strings.Count(d, Hidden) != 4 {
		t.Errorf("diff:\n%s", d)
	}
}
