//go:build unix

package pull

import (
	"archive/tar"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	syncapi "github.com/Phuzle/ferrybox/internal/sync/api"
	"github.com/Phuzle/ferrybox/internal/sync/chunk"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
)

// A password pasted along with a user or host is refused, and not repeated.
// These values are shown in commands and pages.
func TestDatabaseUserAndHost(t *testing.T) {
	for _, kind := range []string{KindPostgres, KindMySQL, KindMongoDB, KindRedis} {
		src := func(user, host string) Source {
			s := Source{Kind: kind, Name: "db", User: user, Host: host}
			if kind == KindPostgres || kind == KindMySQL {
				s.Database = "app"
			}
			return s
		}
		for _, bad := range []Source{
			src("backup:s3cret@tcp(10.0.0.5:3306)", ""), src("backup:s3cret", ""), src("s3cret@db", ""), src("backup:", ""),
			src("", "backup:s3cret@10.0.0.5"), src("backup", "s3cret@db"),
		} {
			err := checkSources([]Source{bad})
			if err == nil {
				t.Errorf("%+v was taken", bad)
			} else if strings.Contains(err.Error(), "s3cret") || strings.Contains(err.Error(), "10.0.0.5") {
				t.Errorf("the error repeats the value: %v", err)
			}
		}
		for _, good := range []Source{src("", ""), src("backup_user-1.x", "db.internal"), src("backup", "10.0.0.5"), src("backup", "fd00::5")} {
			if err := checkSources([]Source{good}); err != nil {
				t.Errorf("%+v: %v", good, err)
			}
		}
	}
}

// What Go repeats of the client's database code does what the client does.
func TestDumpVectors(t *testing.T) {
	b, err := os.ReadFile("testdata/dumps.json")
	if err != nil {
		t.Fatal(err)
	}
	var v struct {
		Commands []struct {
			Source  Source
			Args    []string
			File    string
			Refused bool
		}
		Dumps []struct {
			Kind, What, Input, Output, Code string
			Warnings                        int
		}
	}
	if err := json.Unmarshal(b, &v); err != nil || len(v.Commands) == 0 || len(v.Dumps) == 0 {
		t.Fatal(err)
	}
	for _, c := range v.Commands {
		if err := checkDatabase(c.Source); (err != nil) != c.Refused {
			t.Errorf("%+v: %v, want refused %v", c.Source, err, c.Refused)
		} else if err == nil && (!slices.Equal(dumpArgs(c.Source), c.Args) || dumpFile(c.Source) != c.File) {
			t.Errorf("%+v: %q %s, want %q %s", c.Source, dumpArgs(c.Source), dumpFile(c.Source), c.Args, c.File)
		}
	}
	for _, d := range v.Dumps {
		in, _ := base64.StdEncoding.DecodeString(d.Input)
		want, _ := base64.StdEncoding.DecodeString(d.Output)
		for how, r := range map[string]io.Reader{"whole": bytes.NewReader(in), "bytewise": iotest.OneByteReader(bytes.NewReader(in)), "data with EOF": iotest.DataErrReader(bytes.NewReader(in))} {
			warnings := 0
			got, err := io.ReadAll(iotest.HalfReader(&dumpReader{r: r, kind: d.Kind, warn: func(string) { warnings++ }}))
			var bad *dumpError
			switch {
			case d.Code != "":
				if !errors.As(err, &bad) || bad.code != d.Code {
					t.Errorf("%s %s (%s): %v, want %s", d.Kind, d.What, how, err, d.Code)
				}
			case err != nil || !bytes.Equal(got, want) || warnings != d.Warnings:
				t.Errorf("%s %s (%s): %v, %d bytes, want %d; %d warnings, want %d", d.Kind, d.What, how, err, len(got), len(want), warnings, d.Warnings)
			}
		}
	}
	// The connection's own error comes through.
	if _, err := io.ReadAll(&dumpReader{r: iotest.TimeoutReader(strings.NewReader(strings.Repeat("x", 9000))), kind: KindPostgres}); !errors.Is(err, iotest.ErrTimeout) {
		t.Errorf("a read error became %v", err)
	}
}

func memStore(r io.Reader, l *listing) ([]protocol.BlobRef, int64, error) {
	b, err := io.ReadAll(r)
	if err != nil || len(b) == 0 {
		return []protocol.BlobRef{}, 0, err
	}
	return []protocol.BlobRef{{Digest: protocol.Digest(b), Size: int64(len(b))}}, int64(len(b)), l.blob()
}

type member struct {
	name, link, body string
	kind             byte
}

func archive(t *testing.T, ms ...member) []byte {
	t.Helper()
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	for _, m := range ms {
		h := &tar.Header{Name: m.name, Linkname: m.link, Typeflag: m.kind, Mode: 0o104755, Size: int64(len(m.body)), ModTime: time.Unix(1700000000, 0), Format: tar.FormatGNU}
		if err := w.WriteHeader(h); err != nil {
			t.Fatal(err)
		}
		io.WriteString(w, m.body)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// A hostile server's archive becomes a valid manifest or an error, and
// nothing in it gets out of its source.
func TestHostileArchive(t *testing.T) {
	var warned []string
	read := func(b []byte) (*listing, error) {
		warned = nil
		l := &listing{warn: func(s string) { warned = append(warned, s) }}
		return l, readFolder(bytes.NewReader(b), "f", l, memStore)
	}
	dir := member{name: "./", kind: tar.TypeDir}
	l, err := read(archive(t, dir,
		member{name: "./a", body: "hello", kind: tar.TypeReg},
		member{name: "./sub/", kind: tar.TypeDir},
		member{name: "./sub/link", link: "../../../etc/passwd", kind: tar.TypeSymlink},
		member{name: "./sub/hard", link: "./a", kind: tar.TypeLink},
		member{name: "./empty", kind: tar.TypeReg},
		// None of these is taken.
		member{name: "/etc/passwd", body: "x", kind: tar.TypeReg},
		member{name: "../up", body: "x", kind: tar.TypeReg},
		member{name: "./sub/../../up", body: "x", kind: tar.TypeReg},
		member{name: "./a", body: "again", kind: tar.TypeReg},
		member{name: "./bad\xffname", body: "x", kind: tar.TypeReg},
		member{name: "./" + strings.Repeat("n", 300), body: "x", kind: tar.TypeReg},
		member{name: "./fifo", kind: tar.TypeFifo},
		member{name: "./dev", kind: tar.TypeBlock},
		member{name: "./out", link: "/etc/shadow", kind: tar.TypeLink},
		member{name: "./todir", link: "./sub", kind: tar.TypeLink},
		member{name: "./badlink", link: "\xff", kind: tar.TypeSymlink},
	))
	if err != nil {
		t.Fatal(err)
	}
	slices.SortFunc(l.entries, func(a, b protocol.Entry) int { return strings.Compare(a.Path, b.Path) })
	var got []string
	for _, e := range l.entries {
		got = append(got, e.Type+" "+e.Path)
		if e.Path == "f/sub/hard" && (len(e.Blobs) != 1 || e.Blobs[0].Digest != protocol.Digest([]byte("hello"))) {
			t.Errorf("hard link: %+v", e)
		}
		if *e.Mode != 0o4755 {
			t.Errorf("%s: mode %o", e.Path, *e.Mode)
		}
	}
	if want := []string{"dir f", "file f/a", "file f/empty", "dir f/sub", "file f/sub/hard", "symlink f/sub/link"}; !slices.Equal(got, want) {
		t.Errorf("entries %q, want %q", got, want)
	}
	if len(warned) != 11 {
		t.Errorf("%d warnings: %q", len(warned), warned)
	}
	m := &protocol.Manifest{SchemaVersion: 1, MediaType: protocol.ManifestMediaType, Chunker: chunk.ID, Created: protocol.FormatTime(time.Now()),
		Client: protocol.Client{Name: "ferrybox", Version: "dev"}, Sources: []protocol.Source{{Name: "f", Kind: "folder"}}, Entries: l.entries}
	if _, err := m.Encode(); err != nil {
		t.Error(err)
	}

	// Under a symlink: a restore would write through it, so no manifest.
	l, err = read(archive(t, dir, member{name: "x", link: "/etc", kind: tar.TypeSymlink}, member{name: "x/passwd", body: "x", kind: tar.TypeReg}))
	if err == nil {
		m.Entries = l.entries
		if _, err = m.Encode(); err == nil {
			t.Error("a file under a symlink was accepted")
		}
	}

	// A sparse file's few bytes claim an exabyte.
	var b bytes.Buffer
	w := tar.NewWriter(&b)
	w.WriteHeader(&tar.Header{Name: "./", Typeflag: tar.TypeDir, Mode: 0o755})
	const sparse = "1\n1152921504606846975\n1\n"
	w.WriteHeader(&tar.Header{Name: "./big", Typeflag: tar.TypeReg, Mode: 0o644, Size: 513, Format: tar.FormatPAX})
	w.Write(append([]byte(sparse+strings.Repeat("\x00", 512-len(sparse))), 'x'))
	w.Close()
	raw := bytes.Replace(b.Bytes(), []byte("never"), nil, 1)
	if l, err := read(raw); err != nil || *l.entries[1].Size != 513 {
		t.Fatalf("control: %v", err)
	}
	raw = paxSparse(t, sparse)
	if _, err := read(raw); err == nil || !strings.Contains(err.Error(), "sparse") {
		t.Errorf("a sparse file: %v", err)
	}

	for name, b := range map[string][]byte{
		"nothing":           {},
		"no folder in it":   archive(t, member{name: "a", body: "x", kind: tar.TypeReg}),
		"the root a file":   archive(t, member{name: ".", body: "x", kind: tar.TypeReg}),
		"cut in a file":     archive(t, dir, member{name: "a", body: strings.Repeat("x", 5000), kind: tar.TypeReg})[:3000],
		"not an archive":    []byte(strings.Repeat("hello ", 500)),
		"cut in the header": archive(t, dir)[:700],
	} {
		if name == "cut in the header" {
			b = append(archive(t, dir)[:512], []byte("garbage")...)
		}
		if _, err := read(b); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}

	// One file.
	for _, c := range []struct {
		b  []byte
		ok bool
	}{
		{archive(t, member{name: "whatever/../../x", body: "hello", kind: tar.TypeReg}), true},
		{archive(t, member{name: "a", link: "/etc/passwd", kind: tar.TypeSymlink}), false},
		{archive(t, member{name: "a", kind: tar.TypeDir}), false},
		{archive(t, member{name: "a", body: "1", kind: tar.TypeReg}, member{name: "b", body: "2", kind: tar.TypeReg}), false},
	} {
		l := &listing{warn: func(string) {}}
		if err := readFile(bytes.NewReader(c.b), "conf", "one.conf", l, memStore); (err == nil) != c.ok {
			t.Errorf("one file: %v", err)
		} else if c.ok && l.entries[0].Path != "conf/one.conf" {
			t.Errorf("%+v", l.entries)
		}
	}

	// What a run holds in memory has an end.
	l = &listing{warn: func(string) {}}
	for i := range 1 << 20 {
		if err = l.add(protocol.Entry{Path: "f/" + strings.Repeat("d/", 1500) + itoa(int64(i))}); err != nil {
			break
		}
	}
	if err == nil || len(l.entries) > 30_000 {
		t.Errorf("%d long names were taken: %v", len(l.entries), err)
	}
}

// paxSparse is an archive with a file in GNU's sparse format 1.0.
func paxSparse(t *testing.T, sparseMap string) []byte {
	t.Helper()
	rec := func(k, v string) string {
		n := len(k) + len(v) + 3
		for len(itoa(int64(n)))+len(k)+len(v)+3 != n {
			n = len(itoa(int64(n))) + len(k) + len(v) + 3
		}
		return itoa(int64(n)) + " " + k + "=" + v + "\n"
	}
	pax := rec("GNU.sparse.major", "1") + rec("GNU.sparse.minor", "0") + rec("GNU.sparse.name", "./big") + rec("GNU.sparse.realsize", "1152921504606846976")
	var b bytes.Buffer
	b.Write(archive(t, member{name: "./", kind: tar.TypeDir})[:512])
	x := archive(t, member{name: "PaxHeaders/x", body: pax, kind: tar.TypeReg})
	x = x[:len(x)-1024]
	x[156] = 'x'
	// The checksum covers the type.
	copy(x[148:156], "        ")
	sum := 0
	for _, c := range x[:512] {
		sum += int(c)
	}
	copy(x[148:], []byte(octal(sum)))
	b.Write(x)
	b.Write(archive(t, member{name: "./big", body: sparseMap + strings.Repeat("\x00", 512-len(sparseMap)) + "x", kind: tar.TypeReg}))
	return b.Bytes()
}

func octal(n int) string {
	s := ""
	for range 6 {
		s = string(rune('0'+n%8)) + s
		n /= 8
	}
	return s + "\x00 "
}

// The scripts are valid sh whatever the names, and no value is code.
func TestSourceScripts(t *testing.T) {
	odd := "/srv/it's $(touch /tmp/x) `id`;\"&"
	for _, a := range []App{{Runtime: RuntimeHost}, {Runtime: RuntimePM2, Target: "api"}, {Runtime: RuntimeDocker, Target: "web"}} {
		for _, src := range []Source{
			{Kind: "folder", Name: "f", Path: odd}, {Kind: "file", Name: "f", Path: odd}, {Kind: "sqlite", Name: "f", Path: odd},
			{Kind: KindPostgres, Name: "f", Database: odd, User: "$(id)"}, {Kind: KindMongoDB, Name: "f"},
			{Kind: KindRedis, Name: "f", Container: "redis"},
		} {
			s, err := sourceScript(a, src, false)
			if err != nil {
				t.Fatal(err)
			}
			cmd := exec.Command("/bin/sh", "-n")
			cmd.Stdin = strings.NewReader(s)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%s %s: %v %s\n%s", a.Runtime, src.Kind, err, out, s)
			}
		}
	}
	if _, err := sourceScript(App{Runtime: RuntimeDocker, Target: "web"}, Source{Kind: "folder", Name: "f", Path: "~/x"}, false); err == nil {
		t.Error("~ in a container was accepted")
	}
	for _, src := range []Source{
		{Kind: KindPostgres, Name: "a"},
		{Kind: KindPostgres, Name: "a", Database: "x/y"},
		{Kind: KindPostgres, Name: "a", Database: "x", Path: "/x"},
		{Kind: KindPostgres, Name: "a", Database: "x", Container: "a;b"},
		{Kind: "folder", Name: "a", Path: "/x", Database: "x"},
		{Kind: "command", Name: "a"},
	} {
		if checkSources([]Source{src}) == nil {
			t.Errorf("accepted %+v", src)
		}
	}
}

// localStream runs stream mode on this machine, which may well have a Node.
func (r *rig) localStream(srcs ...Source) (*syncapi.PullReport, string, error) {
	r.t.Helper()
	if err := r.addTenant(r.ctx, "shop"); err != nil {
		r.t.Fatal(err)
	}
	var rep *syncapi.PullReport
	var tag, log string
	h, err := r.Sync.PullHandler(&syncapi.Pull{Tenant: "shop", Job: "data",
		OnReport: func(p syncapi.PullReport) { rep = &p },
		OnCommit: func(_, t string, _ []byte, _ bool) { tag = t }})
	if err != nil {
		r.t.Fatal(err)
	}
	s := &session{p: r.Puller, app: App{Tenant: "shop", Runtime: RuntimeHost}, handler: h, log: func(s string) { log += s + "\n" },
		cfg: clientConfig{Tenant: "shop", Job: "data", Sources: srcs}}
	ctx, cancel := context.WithTimeout(r.ctx, time.Minute)
	defer cancel()
	err = s.stream(ctx, "no Node")
	r.t.Log(log)
	return rep, tag, err
}

func TestStreamFromThisMachine(t *testing.T) {
	for _, tool := range []string{"tar", "sqlite3"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("no " + tool)
		}
	}
	h := home(t)
	r := newRig(t, nil)
	data := filepath.Join(h, "it's da ta $(x)")
	big := strings.Repeat("0123456789", 300_000)
	write(t, filepath.Join(data, "a.txt"), "hello")
	write(t, filepath.Join(data, "sub/ü.bin"), big)
	write(t, filepath.Join(data, "-rf"), "dash")
	// A hole of 8 MiB, written out in full.
	if f, err := os.Create(filepath.Join(data, "sparse")); err != nil || f.Truncate(8<<20) != nil || f.Close() != nil {
		t.Fatal(err)
	}
	write(t, filepath.Join(h, "one.conf"), "conf")
	if out, err := exec.Command("sqlite3", filepath.Join(h, "app.db"), "CREATE TABLE t (v TEXT); INSERT INTO t VALUES ('row')").CombinedOutput(); err != nil {
		t.Fatal(string(out))
	}
	srcs := []Source{{Kind: "sqlite", Name: "db", Path: "~/app.db"}, {Kind: "folder", Name: "files", Path: data}, {Kind: "file", Name: "conf", Path: "~/one.conf"}}
	rep, tag, err := r.localStream(srcs...)
	if err != nil || rep == nil || rep.WarningCount != 0 {
		t.Fatalf("%+v %v", rep, err)
	}
	out := r.restore("shop", "data", tag)
	got := tree(t, filepath.Join(out, "files"))
	if len(got) != 4 || got["a.txt"] != "hello" || got["sub/ü.bin"] != big || got["-rf"] != "dash" || got["sparse"] != strings.Repeat("\x00", 8<<20) {
		t.Errorf("restored %d files", len(got))
	}
	if b, _ := os.ReadFile(filepath.Join(out, "conf/one.conf")); string(b) != "conf" {
		t.Errorf("conf %q", b)
	}
	if v := queryText(t, filepath.Join(out, "db/app.db"), "SELECT v FROM t"); v != "row" {
		t.Errorf("database %q", v)
	}
	if l := leftovers(t); len(l) != 0 {
		t.Errorf("left: %v", l)
	}
	n := r.snapshots("shop")
	for want, src := range map[string]Source{
		"is not a folder":   {Kind: "folder", Name: "x", Path: h + "/one.conf"},
		"is not a file":     {Kind: "file", Name: "x", Path: h + "/none"},
		"could not copy":    {Kind: "sqlite", Name: "x", Path: h + "/one.conf"},
		"pg_dump is not in": {Kind: KindPostgres, Name: "x", Database: "nope"},
	} {
		if src.Kind == KindPostgres {
			if _, err := exec.LookPath("pg_dump"); err == nil {
				continue
			}
		}
		if _, _, err := r.localStream(src); err == nil || !strings.Contains(err.Error(), want) || !strings.HasPrefix(err.Error(), "source x: ") {
			t.Errorf("%s: %v, want %q", src.Kind, err, want)
		}
	}
	if r.snapshots("shop") != n || len(leftovers(t)) != 0 {
		t.Error("a failed run left something")
	}
}

// A server that sends nothing, for ever, does not hold a run for ever.
func TestStreamStall(t *testing.T) {
	r := newRig(t, func(p *Puller) { p.Stall = 500 * time.Millisecond })
	s := &session{p: r.Puller, app: App{Tenant: "shop", Runtime: RuntimeHost}, log: func(string) {}}
	began := time.Now()
	_, err := s.remote(r.ctx, "exec sleep 20", reading{use: func(r io.Reader) error { _, err := io.Copy(io.Discard, r); return err }})
	var known *Error
	if !errors.As(err, &known) || known.Code != CodeUnreachable || time.Since(began) > 12*time.Second {
		t.Errorf("%v after %s", err, time.Since(began))
	}
	// Nor does one that never stops after its archive's end.
	_, err = s.remote(r.ctx, "yes", reading{use: func(io.Reader) error { return nil }})
	if !errors.As(err, &known) || known.Code != CodeClient {
		t.Errorf("endless trailer: %v", err)
	}
}
