//go:build unix

package sshm

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
)

func TestValidDropName(t *testing.T) {
	for _, ok := range []string{"a", "report: final (2).pdf", ".env", "it's $HOME `x`;*.txt", "übung 東京.txt", "a..b", "~", "%2F", strings.Repeat("x", 255)} {
		if err := ValidDropName(ok); err != nil {
			t.Errorf("%q: %v", ok, err)
		}
	}
	for _, bad := range []string{"", ".", "..", "a/b", "/etc/passwd", "../x", `a\b`, "-rf", "a\nb", "a\x00b", "a\x1b[31m", "a\x7f", "a\u202egpj.exe", "a\u2028b", "a\xffb", strings.Repeat("x", 256)} {
		if ValidDropName(bad) == nil {
			t.Errorf("%q accepted", bad)
		}
	}
}

func TestSizeText(t *testing.T) {
	for n, want := range map[int64]string{0: "0 bytes", 1: "1 byte", 1023: "1023 bytes", 1536: "1.5 KB", 2 << 30: "2 GB", 5 << 20: "5 MB"} {
		if got := sizeText(n); got != want {
			t.Errorf("%d: %q, want %q", n, got, want)
		}
	}
}

func TestLineWriter(t *testing.T) {
	var got []string
	w := &lineWriter{line: func(l string) { got = append(got, l) }}
	io.WriteString(w, "a\r\nb")
	io.WriteString(w, "c\n"+strings.Repeat("x", 3*maxLine))
	io.WriteString(w, "\nend\nunfinished")
	if len(got) != 4 || got[0] != "a" || got[1] != "bc" || len(got[2]) != maxLine || got[3] != "end" {
		t.Errorf("%d lines", len(got))
	}
}

type dropHost struct {
	wsHost
	db *db.DB
}

func (h dropHost) DB() *db.DB { return h.db }

// dropEnv is a Drops service whose ssh runs the remote command on this
// computer, in the folder remote (the server's home).
type dropEnv struct {
	t      *testing.T
	s      *Drops
	srv    *httptest.Server
	remote string
	stop   func(context.Context) error
}

// fakeDropSSH is an ssh that runs its last argument with sh in remote. A
// file "login" there holds shell lines to run first; programs in
// remote/bin are found first.
func fakeDropSSH(t *testing.T, remote string) string {
	bin := filepath.Join(t.TempDir(), "ssh")
	script := "#!/bin/sh\nfor last; do :; done\ncd '" + remote + "' || exit 255\nPATH=\"$PWD/bin:$PATH\"\n[ ! -f login ] || . ./login\nexec sh -c \"$last\"\n"
	if err := os.WriteFile(bin, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	return bin
}

func dropWatcher(t *testing.T) *Watcher {
	p := tempHome(t)
	write(t, filepath.Join(p.Home, ".ssh", "config"), "Host web\n    HostName 192.0.2.1\n")
	w := &Watcher{Paths: p}
	stop, err := w.Start(context.Background(), wsHost{daemon.Workspace{Dir: t.TempDir()}})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { stop(context.Background()) })
	eventually(t, "the ssh config", func() bool { c, _ := w.Config(); return c != nil })
	return w
}

func newDropEnv(t *testing.T, set func(*Drops)) *dropEnv {
	t.Helper()
	e := &dropEnv{t: t, remote: t.TempDir()}
	e.s = &Drops{Watcher: dropWatcher(t), SSH: fakeDropSSH(t, e.remote)}
	if set != nil {
		set(e.s)
	}
	h := dropHost{wsHost{daemon.Workspace{Dir: shortDir(t)}}, testDropDB(t)}
	stop, err := e.s.Start(context.Background(), h)
	if err != nil {
		t.Fatal(err)
	}
	e.stop = stop
	e.srv = httptest.NewServer(api.ForHTTP(api.NewHTTPHandler(statusBackend{}, e.s.Routes()...), nil))
	t.Cleanup(func() { stop(context.Background()); e.srv.Close() })
	return e
}

func testDropDB(t *testing.T) *db.DB {
	r := db.NewRegistry()
	RegisterDropMigrations(r)
	d, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), "m.db"), r)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	return d
}

type dropContent struct{ name, data string }

// dropBodyOf is a request body as the dashboard sends it.
func dropBodyOf(folder string, save bool, files ...dropContent) (contentType string, body []byte) {
	var b bytes.Buffer
	w := multipart.NewWriter(&b)
	req := DropRequest{Folder: folder, Save: save, Files: []DropFile{}}
	for _, f := range files {
		req.Files = append(req.Files, DropFile{f.name, int64(len(f.data))})
	}
	head, _ := json.Marshal(req)
	w.WriteField("drop", string(head))
	for _, f := range files {
		p, _ := w.CreateFormFile("file", "../../ignored")
		io.WriteString(p, f.data)
	}
	w.Close()
	return w.FormDataContentType(), b.Bytes()
}

func (e *dropEnv) post(ct string, body []byte) (int, string) {
	e.t.Helper()
	res, err := http.Post(e.srv.URL+"/v1/hosts/web/drop", ct, bytes.NewReader(body))
	if err != nil {
		e.t.Fatal(err)
	}
	defer res.Body.Close()
	b, _ := io.ReadAll(res.Body)
	return res.StatusCode, string(b)
}

// drop posts files, which must be accepted, and returns the drop's id.
func (e *dropEnv) drop(folder string, files ...dropContent) string {
	e.t.Helper()
	code, body := e.post(dropBodyOf(folder, false, files...))
	var st DropStarted
	if err := json.Unmarshal([]byte(body), &st); code != http.StatusAccepted || err != nil {
		e.t.Fatalf("%d %s", code, body)
	}
	return st.Activity
}

func (e *dropEnv) item(id string) activity.Item {
	for _, it := range e.s.Activity() {
		if it.ID == id {
			return it
		}
	}
	return activity.Item{}
}

func (e *dropEnv) ended(id string) activity.Item {
	e.t.Helper()
	for end := time.Now().Add(20 * time.Second); time.Now().Before(end); time.Sleep(5 * time.Millisecond) {
		if it := e.item(id); it.State.Finished() {
			return it
		}
	}
	var prompts []PromptView
	if e.s.Askpass != nil {
		prompts = e.s.Askpass.Prompts()
	}
	e.t.Fatalf("not ended: %+v; prompts %+v", e.item(id), prompts)
	return activity.Item{}
}

// clean checks that no temporary folder is left, here or on the "server".
func (e *dropEnv) clean() {
	e.t.Helper()
	if left, err := os.ReadDir(e.s.base); err != nil || len(left) > 0 {
		e.t.Errorf("left in the temporary folder: %v %v", left, err)
	}
	filepath.WalkDir(e.remote, func(p string, _ os.DirEntry, _ error) error {
		if strings.Contains(p, ".ferrybox-drop") {
			e.t.Errorf("left on the server: %s", p)
		}
		return nil
	})
}

func (e *dropEnv) onServer(name, want string) {
	e.t.Helper()
	if b, err := os.ReadFile(filepath.Join(e.remote, name)); err != nil || string(b) != want {
		e.t.Errorf("%s on the server: %d bytes %v, want %d", name, len(b), err, len(want))
	}
}

func TestDropSends(t *testing.T) {
	e := newDropEnv(t, nil)
	big := strings.Repeat("0123456789abcdef", 200_000)
	files := []dropContent{{"it's $HOME `x`;*.txt", "odd"}, {"übung 東京.txt", "utf8"}, {"empty", ""}, {".dot", "d"}, {"big", big}}
	id := e.drop("", files...)
	it := e.ended(id)
	if it.State != activity.Done || it.Detail != "5 files sent to web:~/uploads" || it.Title != "Drop 5 files on web" || it.Link != "/ssh/hosts/web" {
		t.Errorf("%+v", it)
	}
	for _, f := range files {
		e.onServer(filepath.Join("uploads", f.name), f.data)
	}
	if left, _ := os.ReadDir(filepath.Join(e.remote, "uploads")); len(left) != len(files) {
		t.Errorf("uploads has %v", left)
	}
	e.clean()
}

func TestDropFolderSaved(t *testing.T) {
	e := newDropEnv(t, nil)
	code, body := e.post(dropBodyOf("in/a", true, dropContent{"f", "x"}))
	if code != http.StatusAccepted {
		t.Fatal(code, body)
	}
	e.onServer2("in/a/f", "x")
	res, err := http.Get(e.srv.URL + "/v1/hosts/web/drop")
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	var info DropInfo
	json.NewDecoder(res.Body).Decode(&info)
	if info != (DropInfo{"in/a", MaxDropBytes, MaxDropFiles}) {
		t.Errorf("%+v", info)
	}
}

// onServer2 waits for the drops to end first.
func (e *dropEnv) onServer2(name, want string) {
	e.t.Helper()
	eventually(e.t, "the drops to end", func() bool {
		for _, it := range e.s.Activity() {
			if !it.State.Finished() {
				return false
			}
		}
		return true
	})
	e.onServer(name, want)
}

// Nothing is overwritten: a taken name (a file, a folder, a dangling link)
// stops the drop before anything is sent, and one taken while the files
// travel leaves that file out.
func TestDropNeverOverwrites(t *testing.T) {
	e := newDropEnv(t, nil)
	up := filepath.Join(e.remote, "uploads")
	os.MkdirAll(filepath.Join(up, "dir"), 0o700)
	os.WriteFile(filepath.Join(up, "a"), []byte("old"), 0o600)
	os.Symlink("nowhere", filepath.Join(up, "link"))
	it := e.ended(e.drop("", dropContent{"a", "new"}, dropContent{"dir", "new"}, dropContent{"link", "new"}, dropContent{"b", "new"}))
	if it.State != activity.Failed || it.Detail != "already in web:~/uploads, and not overwritten: a, dir, link" {
		t.Errorf("%+v", it)
	}
	e.onServer("uploads/a", "old")
	if _, err := os.Lstat(filepath.Join(up, "b")); err == nil {
		t.Error("b was sent")
	}
	if _, err := os.Lstat(filepath.Join(up, "nowhere")); err == nil {
		t.Error("written through the link")
	}
	e.clean()

	// The name is taken while tar runs.
	os.Mkdir(filepath.Join(e.remote, "bin"), 0o700)
	os.WriteFile(filepath.Join(e.remote, "bin", "tar"), []byte("#!/bin/sh\nprintf mine > ./c\nPATH=\"${PATH#*:}\"\nexec tar \"$@\"\n"), 0o700)
	it = e.ended(e.drop("", dropContent{"c", "new"}, dropContent{"d", "new"}))
	if it.State != activity.Failed || !strings.HasPrefix(it.Detail, "1 of 2 files sent; already in ") || !strings.HasSuffix(it.Detail, ": c") {
		t.Errorf("%+v", it)
	}
	e.onServer("uploads/c", "mine")
	e.onServer("uploads/d", "new")
	e.clean()
}

func TestDropRefuses(t *testing.T) {
	e := newDropEnv(t, func(s *Drops) { s.MaxBytes = 1000 })
	ct, ok := dropBodyOf("", false, dropContent{"a", "1234567890"})
	many := make([]dropContent, MaxDropFiles+1)
	for i := range many {
		many[i].name = fmt.Sprint(i)
	}
	for name, c := range map[string]struct {
		code int
		body []byte
		says string
	}{
		"bad name":         {400, dropArgs("", dropContent{"../x", "x"}), "no slashes"},
		"option name":      {400, dropArgs("", dropContent{"-rf", "x"}), "starts with -"},
		"bad folder":       {400, dropArgs("~/../etc", dropContent{"x", "x"}), "no .. in it"},
		"no files":         {400, dropArgs(""), "which files"},
		"too many files":   {400, dropArgs("", many...), "at most 100"},
		"same name twice":  {400, dropArgs("", dropContent{"x", "1"}, dropContent{"x", "2"}), "two files"},
		"too big":          {413, dropArgs("", dropContent{"x", strings.Repeat("x", 600)}, dropContent{"y", strings.Repeat("x", 600)}), "at most 1000 bytes"},
		"more than it was": {400, bytes.Replace(ok, []byte(`"size":10`), []byte(`"size":9`), 1), "not the 9 bytes"},
		"less than it was": {400, bytes.Replace(ok, []byte(`"size":10`), []byte(`"size":11`), 1), "not the 11 bytes"},
		"negative size":    {400, bytes.Replace(ok, []byte(`"size":10`), []byte(`"size":-1`), 1), "no size"},
		"a path":           {400, bytes.Replace(ok, []byte(`"size":10`), []byte(`"size":10,"path":"/etc/passwd"`), 1), "not the JSON"},
		"cut off":          {400, ok[:len(ok)-60], "cut off"},
		"not a form":       {400, []byte("{}"), "cut off"},
	} {
		if code, body := e.post(ct2(c.body, ct), c.body); code != c.code || !strings.Contains(body, c.says) {
			t.Errorf("%s: %d %s", name, code, body)
		}
	}
	if code, body := e.post("application/json", []byte("{}")); code != 400 || !strings.Contains(body, "multipart/form-data") {
		t.Errorf("json: %d %s", code, body)
	}
	res, err := http.Post(e.srv.URL+"/v1/hosts/other/drop", ct, bytes.NewReader(ok))
	if err != nil || res.StatusCode != 404 {
		t.Errorf("unknown host: %v %v", res, err)
	}
	req, _ := http.NewRequest("POST", e.srv.URL+"/v1/hosts/web/drop", bytes.NewReader(ok))
	req.Header.Set("Content-Type", ct)
	req.Header.Set("Sec-Fetch-Site", "same-site") // another port of this computer
	if res, err := http.DefaultClient.Do(req); err != nil || res.StatusCode != 403 {
		t.Errorf("another origin: %v %v", res, err)
	}
	if left, _ := os.ReadDir(e.remote); len(left) > 0 {
		t.Errorf("on the server: %v", left)
	}
	e.clean()
}

func dropArgs(folder string, files ...dropContent) []byte {
	_, b := dropBodyOf(folder, false, files...)
	return b
}

// ct2 is the content type with body's own boundary.
func ct2(body []byte, ct string) string {
	if l, _, ok := bytes.Cut(body, []byte("\r\n")); ok {
		return "multipart/form-data; boundary=" + strings.TrimPrefix(string(l), "--")
	}
	return ct
}

// slowUpload opens a connection and sends all but the end of a drop.
func (e *dropEnv) slowUpload() net.Conn {
	e.t.Helper()
	ct, body := dropBodyOf("", false, dropContent{"slow", strings.Repeat("x", 50_000)})
	c, err := net.Dial("tcp", e.srv.Listener.Addr().String())
	if err != nil {
		e.t.Fatal(err)
	}
	e.t.Cleanup(func() { c.Close() })
	c.SetDeadline(time.Now().Add(20 * time.Second))
	fmt.Fprintf(c, "POST /v1/hosts/web/drop HTTP/1.1\r\nHost: localhost\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n", ct, len(body))
	c.Write(body[:len(body)-10_000])
	eventually(e.t, "the upload to show", func() bool {
		its := e.s.Activity()
		return len(its) > 0 && strings.Contains(its[len(its)-1].Detail, "Uploading to ferrybox: ") && !strings.Contains(its[len(its)-1].Detail, "(0%)")
	})
	return c
}

func TestDropUploadCutOff(t *testing.T) {
	e := newDropEnv(t, func(s *Drops) { s.Stall = 300 * time.Millisecond })
	// The browser goes away.
	c := e.slowUpload()
	c.Close()
	it := e.ended("drop:1")
	if it.State != activity.Failed || !strings.Contains(it.Detail, "the upload was cut off") {
		t.Errorf("%+v", it)
	}
	e.clean()
	// It stays, and sends nothing more.
	c = e.slowUpload()
	out, _ := io.ReadAll(c)
	if !strings.Contains(string(out), " 408 ") || !strings.Contains(string(out), "nothing came for 300ms") {
		t.Errorf("answer %q", out)
	}
	if it := e.ended("drop:2"); it.State != activity.Failed {
		t.Errorf("%+v", it)
	}
	e.clean()
}

func TestDropCancelUpload(t *testing.T) {
	e := newDropEnv(t, nil)
	c := e.slowUpload()
	if err := e.s.Act(context.Background(), "drop:1", activity.Cancel); err != nil {
		t.Fatal(err)
	}
	if out, _ := io.ReadAll(c); !strings.Contains(string(out), " 409 ") {
		t.Errorf("answer %q", out)
	}
	if it := e.ended("drop:1"); it.State != activity.Stopped || it.Detail != "Cancelled" {
		t.Errorf("%+v", it)
	}
	e.clean()
	// An upload that is refused at once, and then stalls, is answered soon.
	ct, body := dropBodyOf("", false, dropContent{"-bad", strings.Repeat("x", 50_000)})
	c, err := net.Dial("tcp", e.srv.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(20 * time.Second))
	fmt.Fprintf(c, "POST /v1/hosts/web/drop HTTP/1.1\r\nHost: localhost\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n", ct, len(body))
	c.Write(body[:len(body)-10_000])
	if out, _ := io.ReadAll(c); !strings.Contains(string(out), " 400 ") {
		t.Errorf("a refused, stalled upload: %q", out)
	}
	if err := e.s.Act(context.Background(), "drop:1", activity.Cancel); err == nil {
		t.Error("a finished drop was cancelled")
	}
	if err := e.s.Act(context.Background(), "drop:9", activity.Cancel); err == nil {
		t.Error("an unknown drop was cancelled")
	}
}

// slowTar makes the server take a little of the stream and then nothing.
func (e *dropEnv) slowTar() {
	os.Mkdir(filepath.Join(e.remote, "bin"), 0o700)
	os.WriteFile(filepath.Join(e.remote, "bin", "tar"), []byte("#!/bin/sh\nhead -c 1000 >/dev/null\n: > '"+filepath.Join(e.remote, "tar-runs")+"'\nsleep 60\n"), 0o700)
}

// tarRuns waits for slowTar's tar. The fake ssh is the script itself, so a
// cancel signals the script too, and a tar it started just after that would
// sleep on; a real server's script only sees its input end (the end-to-end
// test).
func (e *dropEnv) tarRuns() {
	e.t.Helper()
	eventually(e.t, "tar to run", func() bool { _, err := os.Stat(filepath.Join(e.remote, "tar-runs")); return err == nil })
}

func (e *dropEnv) sending(id string) {
	e.t.Helper()
	eventually(e.t, id+" to send", func() bool { return strings.HasPrefix(e.item(id).Detail, "Sending to web:") })
}

func TestDropCancelSending(t *testing.T) {
	e := newDropEnv(t, nil)
	e.slowTar()
	id := e.drop("", dropContent{"big", strings.Repeat("x", 3<<20)})
	e.sending(id)
	e.tarRuns()
	if it := e.item(id); it.State != activity.Running || len(it.Actions) != 1 || it.Actions[0] != activity.Cancel {
		t.Errorf("%+v", it)
	}
	e.s.Act(context.Background(), id, activity.Cancel)
	if it := e.ended(id); it.State != activity.Stopped || it.Detail != "Cancelled" {
		t.Errorf("%+v", it)
	}
	if left, _ := os.ReadDir(filepath.Join(e.remote, "uploads")); len(left) != 0 {
		t.Errorf("on the server: %v", left)
	}
	e.clean()
}

// Two drops at once do not mix, even with the same file names, and there
// is a limit.
func TestDropsAtOnce(t *testing.T) {
	e := newDropEnv(t, nil)
	write(t, filepath.Join(e.remote, "login"), "while [ ! -e go ]; do sleep 0.05; done\n")
	var ids []string
	for i := range maxDrops {
		ids = append(ids, e.drop(fmt.Sprintf("in%d", i), dropContent{"f", strings.Repeat(fmt.Sprint(i), 300_000)}))
	}
	if code, body := e.post(dropBodyOf("", false, dropContent{"f", "x"})); code != http.StatusTooManyRequests {
		t.Errorf("one too many: %d %s", code, body)
	}
	write(t, filepath.Join(e.remote, "go"), "")
	for i, id := range ids {
		if it := e.ended(id); it.State != activity.Done {
			t.Errorf("%+v", it)
		}
		e.onServer(fmt.Sprintf("in%d/f", i), strings.Repeat(fmt.Sprint(i), 300_000))
	}
	// Both want the same name: one gets it, the other says so.
	a, b := e.drop("same", dropContent{"f", "one"}), e.drop("same", dropContent{"f", "two"})
	x, y := e.ended(a), e.ended(b)
	if (x.State == activity.Done) == (y.State == activity.Done) {
		t.Errorf("same name twice: %+v %+v", x, y)
	}
	e.clean()
}

func TestDropServerErrors(t *testing.T) {
	e := newDropEnv(t, nil)
	login := filepath.Join(e.remote, "login")
	for _, c := range []struct{ login, want string }{
		{"echo 'Host key verification failed.' >&2; exit 255\n", "Host key verification failed."},
		{"printf 'bad \\033[31m thing\\n' >&2; exit 255\n", "bad ?[31m thing"},
		{"exit 255\n", "ssh: exit status 255"},
		{"echo 'ferrybox-drop: placed 7'; echo 'ferrybox-drop: placed x'; exit 0\n", "the host did not say that the files arrived"},
	} {
		write(t, login, c.login)
		if it := e.ended(e.drop("", dropContent{"f", "x"})); it.State != activity.Failed || it.Detail != c.want {
			t.Errorf("%q: %+v", c.login, it)
		}
	}
	// A login shell that talks does not matter.
	write(t, login, "echo Welcome; echo 'Last login: today' >&2\n")
	if it := e.ended(e.drop("", dropContent{"f", "x"})); it.State != activity.Done {
		t.Errorf("%+v", it)
	}
	e.clean()
}

func TestDropSweepsAtStart(t *testing.T) {
	ws := daemon.Workspace{Dir: shortDir(t)}
	write(t, filepath.Join(ws.Dir, "tmp", "drops", "drop-1", "1"), "left by a killed daemon")
	write(t, filepath.Join(ws.Dir, "tmp", "other"), "not ours")
	s := &Drops{Watcher: &Watcher{}}
	stop, err := s.Start(context.Background(), dropHost{wsHost{ws}, nil})
	if err != nil {
		t.Fatal(err)
	}
	defer stop(context.Background())
	if left, err := os.ReadDir(s.base); err != nil || len(left) != 0 {
		t.Errorf("left: %v %v", left, err)
	}
	if fi, _ := os.Stat(s.base); fi.Mode().Perm() != 0o700 {
		t.Errorf("mode %v", fi.Mode())
	}
	if _, err := os.Stat(filepath.Join(ws.Dir, "tmp", "other")); err != nil {
		t.Error(err)
	}
}

// A daemon that stops ends an upload and a sending drop at once, and leaves
// no temporary folder; the route needs a signed-in browser.
func TestDropDaemonStops(t *testing.T) {
	e := &dropEnv{t: t, remote: t.TempDir()}
	e.s = &Drops{Watcher: dropWatcher(t), SSH: fakeDropSSH(t, e.remote)}
	e.slowTar()
	ws := daemon.Workspace{Dir: shortDir(t)}
	d, err := daemon.Start(context.Background(), daemon.Options{Workspace: ws, HTTPAddr: "127.0.0.1:0", Services: []daemon.Service{e.s}})
	if err != nil {
		t.Fatal(err)
	}
	defer d.Shutdown(context.Background())
	ct, body := dropBodyOf("", false, dropContent{"big", strings.Repeat("x", 3<<20)})
	if res, err := http.Post("http://"+d.HTTPAddr()+"/v1/hosts/web/drop", ct, bytes.NewReader(body)); err == nil && res.StatusCode != http.StatusUnauthorized {
		t.Errorf("without a session: %s", res.Status)
	}
	if len(e.s.Activity()) != 0 {
		t.Fatal("a drop started without a session")
	}

	dial := func() net.Conn {
		c, err := net.Dial("unix", ws.SocketPath())
		if err != nil {
			t.Fatal(err)
		}
		fmt.Fprintf(c, "POST /v1/hosts/web/drop HTTP/1.1\r\nHost: x\r\nContent-Type: %s\r\nContent-Length: %d\r\n\r\n", ct, len(body))
		return c
	}
	c := dial()
	defer c.Close()
	c.Write(body)
	e.sending("drop:1")
	e.tarRuns()
	up := dial() // an upload that never ends
	defer up.Close()
	up.Write(body[:1<<20])
	eventually(t, "the upload", func() bool { return e.item("drop:2").State == activity.Running })

	began := time.Now()
	if err := d.Shutdown(context.Background()); err != nil {
		t.Error(err)
	}
	if took := time.Since(began); took > 8*time.Second {
		t.Errorf("stopping took %s", took)
	}
	for _, id := range []string{"drop:1", "drop:2"} {
		if it := e.item(id); it.State != activity.Stopped || !strings.HasPrefix(it.Detail, "ferrybox stopped") {
			t.Errorf("%+v", it)
		}
	}
	if _, err := os.Stat(e.s.base); !os.IsNotExist(err) {
		t.Errorf("the temporary folder is still there: %v", err)
	}
	if left, _ := os.ReadDir(filepath.Join(e.remote, "uploads")); len(left) != 0 {
		t.Errorf("on the server: %v", left)
	}
}
