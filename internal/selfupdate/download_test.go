package selfupdate

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
)

// fileServer is GitHub's release download, misbehaving as asked: the
// release address redirects to a signed one, which serves byte ranges.
type fileServer struct {
	data    []byte
	noRange bool  // answers every request with the whole file
	corrupt bool  // one byte is wrong
	slow    int64 // the first answer for this offset trickles
	silent  int64 // the first answer for this offset stops after silentAfter bytes
	// silentAfter bytes come before silence.
	silentAfter int
	// expireEvery: the signed address changes after this many requests,
	// and the old one is answered 403.
	expireEvery int

	mu       sync.Mutex
	tries    map[int64]int
	starts   []int64
	token    int
	requests int
	forbid   int
	active   atomic.Int32
	srv      *httptest.Server
}

const releasePath = "/Phuzle/ferrybox/releases/download/v1.1.0/"

func newFileServer(t *testing.T, size int, mod func(*fileServer)) *fileServer {
	t.Helper()
	s := &fileServer{data: make([]byte, size), tries: map[int64]int{}, slow: -1, silent: -1}
	rand.Read(s.data)
	if mod != nil {
		mod(s)
	}
	s.srv = httptest.NewServer(http.HandlerFunc(s.serve))
	t.Cleanup(s.srv.Close)
	return s
}

func (s *fileServer) count(start int64) int { s.mu.Lock(); defer s.mu.Unlock(); return s.tries[start] }

// resumed: a piece that began at start was asked again for its rest only.
func (s *fileServer) resumed(start, size int64) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, x := range s.starts {
		if x > start && x < start+size {
			return s.tries[start] == 1
		}
	}
	return false
}

func (s *fileServer) reqs() int { s.mu.Lock(); defer s.mu.Unlock(); return s.requests }

func (s *fileServer) name() string {
	return "ferrybox_1.1.0_" + runtime.GOOS + "_" + runtime.GOARCH + ".tar.gz"
}
func (s *fileServer) url() string { return s.srv.URL + releasePath + s.name() }
func (s *fileServer) sum() string { h := sha256.Sum256(s.data); return hex.EncodeToString(h[:]) }

func (s *fileServer) serve(w http.ResponseWriter, r *http.Request) {
	s.active.Add(1)
	defer s.active.Add(-1)
	if strings.HasPrefix(r.URL.Path, releasePath) {
		s.mu.Lock()
		tok := s.token
		s.mu.Unlock()
		http.Redirect(w, r, "/signed?t="+strconv.Itoa(tok), http.StatusFound)
		return
	}
	s.mu.Lock()
	if r.URL.Query().Get("t") != strconv.Itoa(s.token) {
		s.forbid++
		s.mu.Unlock()
		http.Error(w, "Request has expired", http.StatusForbidden)
		return
	}
	s.requests++
	if s.expireEvery > 0 && s.requests%s.expireEvery == 0 {
		s.token++
	}
	s.mu.Unlock()
	data := s.data
	if s.corrupt {
		data = slices.Clone(data)
		data[len(data)/2] ^= 0xff
	}
	start, end := int64(0), int64(len(data)-1)
	ranged := false
	if rg := r.Header.Get("Range"); rg != "" && !s.noRange {
		a, b, _ := strings.Cut(strings.TrimPrefix(rg, "bytes="), "-")
		start, _ = strconv.ParseInt(a, 10, 64)
		end, _ = strconv.ParseInt(b, 10, 64)
		end = min(end, int64(len(data)-1))
		ranged = true
	}
	s.mu.Lock()
	s.tries[start]++
	s.starts = append(s.starts, start)
	first := s.tries[start] == 1
	s.mu.Unlock()
	body := data[start : end+1]
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	if ranged {
		w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", start, end, len(data)))
		w.WriteHeader(http.StatusPartialContent)
	} else {
		w.WriteHeader(http.StatusOK)
	}
	fl := w.(http.Flusher)
	switch {
	case first && start == s.slow:
		for i := range body {
			if _, err := w.Write(body[i : i+1]); err != nil {
				return
			}
			fl.Flush()
			select {
			case <-r.Context().Done():
				return
			case <-time.After(50 * time.Millisecond):
			}
		}
	case first && start == s.silent:
		w.Write(body[:s.silentAfter])
		fl.Flush()
		<-r.Context().Done()
	default:
		w.Write(body)
	}
}

// testDownload is a Download with short limits against s.
func testDownload(t *testing.T, s *fileServer) *Download {
	return &Download{
		URL: s.url(), SHA256: s.sum(), Name: s.name(), Dir: filepath.Join(t.TempDir(), "downloads"),
		PieceSize: 64 << 10, Parallel: 4,
		Silence: 400 * time.Millisecond, RateOver: 400 * time.Millisecond, MinRate: 50 << 10,
		Client: NewDownloadClient(4),
	}
}

// left is what is in dir besides want.
func left(t *testing.T, dir, want string) []string {
	t.Helper()
	entries, _ := os.ReadDir(dir)
	var out []string
	for _, e := range entries {
		if filepath.Join(dir, e.Name()) != want {
			out = append(out, e.Name())
		}
	}
	return out
}

func checkDownloaded(t *testing.T, d *Download, s *fileServer, path string, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if want := CachePath(d.Dir, d.URL, d.Name); path != want {
		t.Errorf("path %s, want %s", path, want)
	}
	got, _ := os.ReadFile(path)
	if !bytes.Equal(got, s.data) {
		t.Error("the file differs")
	}
	if l := left(t, d.Dir, path); len(l) > 0 {
		t.Errorf("left behind: %q", l)
	}
	if fi, _ := os.Stat(path); fi.Mode().Perm() != 0o644 {
		t.Errorf("mode %v", fi.Mode())
	}
}

func TestDownloadInPieces(t *testing.T) {
	s := newFileServer(t, 1<<20+12345, nil)
	d := testDownload(t, s)
	var last atomic.Int64
	d.Progress = func(done, total int64) {
		if total != 0 && total != int64(len(s.data)) || done > total && total > 0 {
			t.Errorf("progress %d of %d", done, total)
		}
		last.Store(done)
	}
	path, err := d.Run(context.Background())
	checkDownloaded(t, d, s, path, err)
	if last.Load() != int64(len(s.data)) {
		t.Errorf("last progress %d", last.Load())
	}
	if s.reqs() != 17 {
		t.Errorf("%d requests for 17 pieces", s.reqs())
	}
	// The name brew looks for: <SHA-256 of the address>--<file name>.
	sum := sha256.Sum256([]byte(s.url()))
	if filepath.Base(path) != hex.EncodeToString(sum[:])+"--"+s.name() {
		t.Errorf("name %s", filepath.Base(path))
	}
}

// A piece that trickles is dropped and asked again.
func TestDownloadSlowPiece(t *testing.T) {
	s := newFileServer(t, 512<<10, func(s *fileServer) { s.slow = 3 * 64 << 10 })
	d := testDownload(t, s)
	path, err := d.Run(context.Background())
	checkDownloaded(t, d, s, path, err)
	if !s.resumed(3*64<<10, 64<<10) || d.dropped.Load() != 1 {
		t.Errorf("slow piece not resumed (%v), %d dropped", s.starts, d.dropped.Load())
	}
}

// A piece that goes silent after some bytes is asked again; so is the
// first one, which also says how big the file is.
func TestDownloadSilentPiece(t *testing.T) {
	for _, at := range []int64{0, 5 * 64 << 10} {
		t.Run(strconv.FormatInt(at, 10), func(t *testing.T) {
			s := newFileServer(t, 512<<10, func(s *fileServer) { s.silent, s.silentAfter = at, 1000 })
			d := testDownload(t, s)
			path, err := d.Run(context.Background())
			checkDownloaded(t, d, s, path, err)
			if !s.resumed(at, 64<<10) {
				t.Errorf("silent piece not resumed: %v", s.starts)
			}
		})
	}
}

// The signed address expires: a 403 makes it ask the release address
// again for a new one.
func TestDownloadSignedAddressExpires(t *testing.T) {
	s := newFileServer(t, 1<<20, func(s *fileServer) { s.expireEvery = 5 })
	d := testDownload(t, s)
	path, err := d.Run(context.Background())
	checkDownloaded(t, d, s, path, err)
	if s.forbid == 0 || d.resolves == 0 {
		t.Errorf("%d answers 403, %d new addresses", s.forbid, d.resolves)
	}
}

// A server without Range: one connection, with the same silence rule.
func TestDownloadNoRange(t *testing.T) {
	s := newFileServer(t, 300<<10, func(s *fileServer) { s.noRange = true })
	d := testDownload(t, s)
	path, err := d.Run(context.Background())
	checkDownloaded(t, d, s, path, err)

	s = newFileServer(t, 300<<10, func(s *fileServer) { s.noRange, s.silent, s.silentAfter = true, 0, 100<<10 })
	d = testDownload(t, s)
	path, err = d.Run(context.Background())
	checkDownloaded(t, d, s, path, err)
	if s.count(0) != 2 {
		t.Errorf("asked %d times", s.count(0))
	}
}

// One wrong byte: the file is thrown away.
func TestDownloadWrongByte(t *testing.T) {
	s := newFileServer(t, 300<<10, func(s *fileServer) { s.corrupt = true })
	d := testDownload(t, s)
	_, err := d.Run(context.Background())
	if !errors.Is(err, errMismatch) || !strings.Contains(err.Error(), "SHA-256") {
		t.Fatalf("err %v", err)
	}
	if l := left(t, d.Dir, ""); len(l) > 0 {
		t.Errorf("left behind: %q", l)
	}
	// The release's size is checked as soon as GitHub answers.
	s = newFileServer(t, 300<<10, nil)
	d = testDownload(t, s)
	d.Size = 300<<10 + 1
	if _, err := d.Run(context.Background()); !errors.Is(err, errMismatch) {
		t.Fatalf("wrong size: %v", err)
	}
}

// Cancelled in the middle: no request still runs, no half file is left.
func TestDownloadCancel(t *testing.T) {
	s := newFileServer(t, 1<<20, func(s *fileServer) { s.silent, s.silentAfter = 2*64<<10, 10 })
	d := testDownload(t, s)
	d.Silence, d.RateOver = time.Minute, time.Minute
	ctx, cancel := context.WithCancel(context.Background())
	d.Progress = func(done, total int64) {
		if done > 0 {
			cancel()
		}
	}
	_, err := d.Run(ctx)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	if l := left(t, d.Dir, ""); len(l) > 0 {
		t.Errorf("left behind: %q", l)
	}
	waitFor(t, func() bool { return s.active.Load() == 0 })
}

// Never over a file that is there: brew's own, or one it checks again.
func TestDownloadNeverOverwrites(t *testing.T) {
	s := newFileServer(t, 100<<10, nil)
	d := testDownload(t, s)
	final := CachePath(d.Dir, d.URL, d.Name)
	os.MkdirAll(d.Dir, 0o755)
	os.WriteFile(final, []byte("someone else's"), 0o644)
	if _, err := d.Run(context.Background()); err == nil || !strings.Contains(err.Error(), "brew checks it") {
		t.Fatalf("err %v", err)
	}
	if b, _ := os.ReadFile(final); string(b) != "someone else's" {
		t.Error("written over")
	}
	os.WriteFile(final, s.data, 0o644)
	if path, err := d.Run(context.Background()); err != nil || path != final || s.reqs() != 0 {
		t.Errorf("whole file there: %s, %v, %d requests", path, err, s.reqs())
	}
	// brew's own .incomplete is left alone.
	os.Remove(final)
	os.WriteFile(final+".incomplete", []byte("brew's"), 0o644)
	path, err := d.Run(context.Background())
	if err != nil || path != final {
		t.Fatal(path, err)
	}
	if b, _ := os.ReadFile(final + ".incomplete"); string(b) != "brew's" {
		t.Error("brew's file changed")
	}
}

func TestContentRange(t *testing.T) {
	for h, want := range map[string][4]int64{
		"bytes 0-1048575/16884123": {0, 1048575, 16884123, 1},
		"bytes 5-9/*":              {5, 9, 0, 1},
		"bytes 9-5/10":             {},
		"bytes 0-10/10":            {},
		"items 0-1/2":              {},
	} {
		s, e, n, ok := contentRange(h)
		if got := [4]int64{s, e, n, map[bool]int64{true: 1}[ok]}; got != want {
			t.Errorf("%q = %v, want %v", h, got, want)
		}
	}
}

const testFormula = `class Ferrybox < Formula
  version "1.1.0"
  on_macos do
    if Hardware::CPU.intel?
      url "https://github.com/Phuzle/ferrybox/releases/download/v1.1.0/ferrybox_1.1.0_darwin_amd64.tar.gz"
      sha256 "08aff539e800b2c22baafdbe7f4eadc05a49587aac014af5485762de6e290c95"
    end
    if Hardware::CPU.arm?
      url "https://github.com/Phuzle/ferrybox/releases/download/v1.1.0/ferrybox_1.1.0_darwin_arm64.tar.gz"
      sha256 "3305DD42350E3549CA4E2C6FCD612AB0556619AF17BB27F2D8BA28D554147DE4"
    end
  end
  on_linux do
    if Hardware::CPU.intel? && Hardware::CPU.is_64_bit?
      url "https://github.com/Phuzle/ferrybox/releases/download/v1.1.0/ferrybox_1.1.0_linux_amd64.tar.gz"
      sha256 "facfc082e727fa7b32392dc4915aadf9ebc972b7334ceffc5c02b218f45fb916"
    end
  end
end
`

func TestParseFormula(t *testing.T) {
	a, err := ParseFormula(testFormula, "darwin", "arm64")
	if err != nil || a.Name != "ferrybox_1.1.0_darwin_arm64.tar.gz" || a.Tag != "v1.1.0" ||
		a.SHA256 != "3305dd42350e3549ca4e2c6fcd612ab0556619af17bb27f2d8ba28d554147de4" ||
		a.URL != ReleaseDownloadPrefix+"v1.1.0/ferrybox_1.1.0_darwin_arm64.tar.gz" {
		t.Fatalf("%+v, %v", a, err)
	}
	if a, _ := ParseFormula(testFormula, "linux", "amd64"); a.SHA256 != "facfc082e727fa7b32392dc4915aadf9ebc972b7334ceffc5c02b218f45fb916" {
		t.Errorf("linux: %+v", a)
	}
	if _, err := ParseFormula(testFormula, "linux", "arm64"); !errors.Is(err, errNoArchive) {
		t.Errorf("no archive: %v", err)
	}
	for _, bad := range []string{
		"http://github.com/Phuzle/ferrybox/releases/download/v1.1.0/ferrybox_1.1.0_darwin_arm64.tar.gz",
		"https://github.com/Other/ferrybox/releases/download/v1.1.0/ferrybox_1.1.0_darwin_arm64.tar.gz",
		"https://github.com/Phuzle/ferrybox/releases/download/v1.1.0/ferrybox_1.1.0_darwin_arm64.tar.gz?x=1",
		"https://github.com/Phuzle/ferrybox/releases/download/v1.1.0/../ferrybox_1.1.0_darwin_arm64.tar.gz",
		"https://github.com/Phuzle/ferrybox/releases/download/ferrybox_1.1.0_darwin_arm64.tar.gz",
		"https://github.com.evil.test/Phuzle/ferrybox/releases/download/v1.1.0/ferrybox_1.1.0_darwin_arm64.tar.gz",
	} {
		f := "url \"" + bad + "\"\nsha256 \"" + strings.Repeat("a", 64) + "\"\n"
		if a, err := ParseFormula(f, "darwin", "arm64"); err == nil {
			t.Errorf("%s accepted: %+v", bad, a)
		}
	}
}

// toServer sends github.com's requests to s.
type toServer struct{ s *fileServer }

func (r toServer) RoundTrip(req *http.Request) (*http.Response, error) {
	if req.URL.Host == "github.com" {
		u, _ := url.Parse(r.s.srv.URL)
		req = req.Clone(req.Context())
		req.URL.Scheme, req.URL.Host = u.Scheme, u.Host
	}
	return r.s.srv.Client().Transport.RoundTrip(req)
}

// brewRig is a tap with a formula, a cache, and a fake brew.
type brewRig struct {
	tap, cache string
	upgrades   atomic.Int32
	upgrade    func(ctx context.Context, n int32, out io.Writer) error
}

func newBrewRig(t *testing.T, formula string) *brewRig {
	r := &brewRig{tap: t.TempDir(), cache: t.TempDir()}
	os.Mkdir(filepath.Join(r.tap, ".git"), 0o755)
	if formula != "" {
		os.MkdirAll(filepath.Join(r.tap, "Formula"), 0o755)
		os.WriteFile(filepath.Join(r.tap, "Formula", "ferrybox.rb"), []byte(formula), 0o644)
	}
	return r
}

func (r *brewRig) exec(ctx context.Context, name string, args, _ []string, out io.Writer) error {
	switch {
	case args[0] == "--repository":
		io.WriteString(out, r.tap+"\n")
	case args[0] == "--cache":
		io.WriteString(out, r.cache+"\n")
	case args[0] == "upgrade":
		return r.upgrade(ctx, r.upgrades.Add(1), out)
	}
	return nil
}

func formulaFor(s *fileServer) string {
	u := strings.Replace(s.url(), s.srv.URL, "https://github.com", 1)
	return "url \"" + u + "\"\nsha256 \"" + s.sum() + "\"\n"
}

// The whole path: ferrybox downloads, then brew finds the file in its cache.
func TestBrewUpgradeDownloadsFirst(t *testing.T) {
	s := newFileServer(t, 600<<10, nil)
	r := newBrewRig(t, formulaFor(s))
	final := ""
	r.upgrade = func(_ context.Context, _ int32, out io.Writer) error {
		if b, err := os.ReadFile(final); err != nil || !bytes.Equal(b, s.data) {
			return errors.New("not in the cache")
		}
		io.WriteString(out, "Already downloaded: "+final+"\n")
		return nil
	}
	var log bytes.Buffer
	var steps []string
	var archive FormulaArchive
	var done, total atomic.Int64
	b := &BrewUpgrade{Run: r.exec, Brew: "/fake/brew", Out: &log, Current: "1.0.0",
		Client:   &http.Client{Transport: toServer{s}},
		Download: func(d *Download) { d.PieceSize = 64 << 10; final = CachePath(d.Dir, d.URL, d.Name) },
		Hooks: Hooks{
			Step:       func(s string) { steps = append(steps, s) },
			Archive:    func(a FormulaArchive) { archive = a },
			Downloaded: func(d, n int64) { done.Store(d); total.Store(n) },
			ByBrew:     func(reason string) { t.Errorf("brew downloads: %s", reason) },
		}}
	if err := b.Do(context.Background()); err != nil {
		t.Fatal(err, log.String())
	}
	if done.Load() != int64(len(s.data)) || total.Load() != int64(len(s.data)) || archive.Name != s.name() {
		t.Errorf("progress %d of %d, archive %+v", done.Load(), total.Load(), archive)
	}
	if !slices.Equal(steps, []string{api.UpdateStepFormula, api.UpdateStepDownload}) || r.upgrades.Load() != 1 {
		t.Errorf("steps %q, %d upgrades", steps, r.upgrades.Load())
	}
	for _, want := range []string{"==> Connecting to GitHub", "SHA-256 matches", "Already downloaded"} {
		if !strings.Contains(log.String(), want) {
			t.Errorf("log has no %q:\n%s", want, log.String())
		}
	}
	// Not newer than what runs: nothing to download, brew decides.
	b.Current = "1.1.0"
	os.Remove(final)
	s.mu.Lock()
	s.requests = 0
	s.mu.Unlock()
	r.upgrade = func(context.Context, int32, io.Writer) error { return nil }
	if err := b.Do(context.Background()); err != nil || s.reqs() != 0 {
		t.Errorf("same version: %v, %d requests", err, s.reqs())
	}
}

func shortStall(t *testing.T) {
	old := brewPoll
	brewPoll = 20 * time.Millisecond
	t.Cleanup(func() { brewPoll = old })
}

// ferrybox cannot download it: brew does, and a brew whose download stops
// growing is stopped and started once more, then the job fails.
func TestBrewFallbackStall(t *testing.T) {
	shortStall(t)
	for _, c := range []struct {
		name     string
		recovers bool
	}{{"recovers", true}, {"stalls twice", false}} {
		t.Run(c.name, func(t *testing.T) {
			s := newFileServer(t, 100<<10, func(s *fileServer) { s.corrupt = true })
			r := newBrewRig(t, formulaFor(s))
			incomplete := CachePath(filepath.Join(r.cache, "downloads"), strings.Replace(s.url(), s.srv.URL, "https://github.com", 1), "f.tar.gz") + ".incomplete"
			r.upgrade = func(ctx context.Context, n int32, out io.Writer) error {
				io.WriteString(out, "==> Downloading\n")
				os.WriteFile(incomplete, make([]byte, n*100), 0o644)
				if c.recovers && n == 2 {
					return nil
				}
				<-ctx.Done() // a silent connection
				return errors.New("signal: interrupt")
			}
			var reason string
			var log bytes.Buffer
			b := &BrewUpgrade{Run: r.exec, Brew: "/fake/brew", Out: &log, StallAfter: 200 * time.Millisecond,
				Client: &http.Client{Transport: toServer{s}}, Hooks: Hooks{ByBrew: func(s string) { reason = s }}}
			err := b.Do(context.Background())
			if c.recovers != (err == nil) || !c.recovers && !errors.Is(err, ErrBrewStalled) {
				t.Fatalf("err %v\n%s", err, log.String())
			}
			if r.upgrades.Load() != 2 || !strings.Contains(reason, "does not match") || !strings.Contains(log.String(), "starting brew again") {
				t.Errorf("%d upgrades, reason %q\n%s", r.upgrades.Load(), reason, log.String())
			}
		})
	}
}

// brew fails: the job says brew's own Error: line, not only the exit status.
func TestBrewErrorLine(t *testing.T) {
	r := newBrewRig(t, "")
	r.upgrade = func(_ context.Context, _ int32, out io.Writer) error {
		io.WriteString(out, "==> Downloading https://github.com/...\nError: Failed to download resource \"ferrybox (1.1.0)\"\nDownload failed: https://github.com/...\n")
		return errors.New("exit status 1")
	}
	b := &BrewUpgrade{Run: r.exec, Brew: "/fake/brew", Out: io.Discard}
	err := b.Do(context.Background())
	var be *BrewError
	if !errors.As(err, &be) || be.Line != `Error: Failed to download resource "ferrybox (1.1.0)"` || len(be.Tail) != 3 ||
		err.Error() != `Error: Failed to download resource "ferrybox (1.1.0)" (brew upgrade phuzle/tap/ferrybox: exit status 1)` {
		t.Fatalf("%#v: %v", be, err)
	}
	r.upgrade = func(_ context.Context, _ int32, out io.Writer) error {
		io.WriteString(out, "something odd\n")
		return errors.New("exit status 1")
	}
	if err := b.Do(context.Background()); err == nil || !strings.HasPrefix(err.Error(), "something odd (") {
		t.Errorf("no Error: line: %v", err)
	}
}

// The dashboard's upgrade, cancelled while ferrybox downloads: nothing runs
// any more, no half file is left, brew never upgraded.
func TestUpdaterCancelDuringDownload(t *testing.T) {
	s := newFileServer(t, 1<<20, func(s *fileServer) { s.silent, s.silentAfter = 64<<10, 10 })
	br := newBrewRig(t, formulaFor(s))
	br.upgrade = func(context.Context, int32, io.Writer) error { return errors.New("brew must not upgrade") }
	rg := newRig(t, func(u *Updater) {
		u.FindBrew = func(string) string { return "/fake/brew" }
		u.RunBrew = br.exec
		u.Client = &http.Client{Transport: toServer{s}}
		u.Download = func(d *Download) { d.PieceSize, d.Silence, d.RateOver = 64<<10, time.Minute, time.Minute }
	})
	if err := rg.u.Upgrade(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool {
		p := rg.u.Status().Progress
		return p != nil && p.Step == api.UpdateStepDownload && p.Done > 0 && p.Total == 1<<20 && p.Cancellable && !p.Connecting
	})
	if it := rg.u.Activity()[0]; !strings.HasPrefix(it.Detail, "Downloading ") {
		t.Errorf("activity %q", it.Detail)
	}
	if err := rg.u.Cancel(); err != nil {
		t.Fatal(err)
	}
	waitFor(t, func() bool { j := rg.u.snapshot().Job; return j != nil && !j.Running })
	if j := rg.u.snapshot().Job; !j.Cancelled || j.Error != "" {
		t.Errorf("job %+v", j)
	}
	waitFor(t, func() bool { return s.active.Load() == 0 })
	if l := left(t, filepath.Join(br.cache, "downloads"), ""); len(l) > 0 {
		t.Errorf("left behind: %q", l)
	}
	if br.upgrades.Load() != 0 {
		t.Error("brew upgraded")
	}
}

// A server that speaks HTTP/2 still gets HTTP/1.1, so each piece has a
// connection of its own. (GitHub closed the connection, EOF, until the
// handshake offered only http/1.1; the real run checks that.)
func TestDownloadClientHTTP1(t *testing.T) {
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, r.Proto)
	}))
	srv.EnableHTTP2 = true
	srv.StartTLS()
	defer srv.Close()
	c := NewDownloadClient(2)
	c.Transport.(*http.Transport).TLSClientConfig.RootCAs = srv.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	resp, err := c.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	if resp.Proto != "HTTP/1.1" || string(b) != "HTTP/1.1" {
		t.Errorf("%s, server saw %s", resp.Proto, b)
	}
}

// sharedLine is one slow line shared by every connection (a phone, a VPN):
// each gets its share.
type sharedLine struct {
	http.RoundTripper
	mu   sync.Mutex
	next time.Time
	rate int
}

type sharedBody struct {
	io.ReadCloser
	l *sharedLine
}

func (l *sharedLine) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := l.RoundTripper.RoundTrip(r)
	if err == nil {
		resp.Body = sharedBody{resp.Body, l}
	}
	return resp, err
}

func (b sharedBody) Read(p []byte) (int, error) {
	if len(p) > 1024 {
		p = p[:1024]
	}
	n, err := b.ReadCloser.Read(p)
	b.l.mu.Lock()
	now := time.Now()
	if b.l.next.Before(now) {
		b.l.next = now
	}
	b.l.next = b.l.next.Add(time.Duration(n) * time.Second / time.Duration(b.l.rate))
	at := b.l.next
	b.l.mu.Unlock()
	time.Sleep(time.Until(at))
	return n, err
}

// A slow line shared by all pieces (each gets a few KB/s): nothing is
// dropped as slow, nothing is thrown away, and it takes about as long as
// one connection would. The limits are the real ones in a tenth of the
// time (1 s silence, 20 KB/s).
func TestDownloadSlowLine(t *testing.T) {
	const size = 1 << 20
	for _, kb := range []int{400, 120, 60} {
		t.Run(strconv.Itoa(kb), func(t *testing.T) {
			t.Parallel()
			s := newFileServer(t, size, nil)
			d := testDownload(t, s)
			d.PieceSize, d.Parallel = 128<<10, 8
			d.Silence, d.RateOver, d.MinRate = time.Second, time.Second, 20<<10
			c := NewDownloadClient(8)
			c.Transport = &sharedLine{RoundTripper: c.Transport, rate: kb << 10}
			d.Client = c
			var mu sync.Mutex
			var last, back int64
			d.Progress = func(done, _ int64) {
				mu.Lock()
				defer mu.Unlock()
				if done < last {
					back += last - done
				}
				last = done
			}
			alone := time.Duration(float64(size) / float64(kb<<10) * float64(time.Second))
			ctx, cancel := context.WithTimeout(context.Background(), 3*alone)
			defer cancel()
			t0 := time.Now()
			path, err := d.Run(ctx)
			took := time.Since(t0)
			checkDownloaded(t, d, s, path, err)
			t.Logf("%d KB/s: %.1f s, alone %.1f s, %d dropped", kb, took.Seconds(), alone.Seconds(), d.dropped.Load())
			if took > alone*13/10 || back != 0 {
				t.Errorf("%d KB/s: %.1f s (alone %.1f s), %d dropped, progress went back by %d bytes",
					kb, took.Seconds(), alone.Seconds(), d.dropped.Load(), back)
			}
		})
	}
}

// The formula cannot be read, so brew does it alone, and it installs
// quietly for longer than the stall time: it must not be cut off.
func TestBrewStallSparesInstall(t *testing.T) {
	shortStall(t)
	for _, line := range []string{"==> Upgrading phuzle/tap/ferrybox\n", "==> Pouring ferrybox--1.1.0.tar.gz\n", ""} {
		r := newBrewRig(t, "class Ferrybox\nend\n")
		var cut atomic.Int32
		r.upgrade = func(ctx context.Context, n int32, out io.Writer) error {
			io.WriteString(out, line)
			select {
			case <-ctx.Done():
				cut.Add(1)
				return errors.New("signal: interrupt")
			case <-time.After(500 * time.Millisecond):
				return nil
			}
		}
		b := &BrewUpgrade{Run: r.exec, Brew: "/fake/brew", Out: io.Discard, StallAfter: 200 * time.Millisecond}
		if err := b.Do(context.Background()); err != nil || cut.Load() != 0 {
			t.Errorf("%q: err %v, cut off %d times", line, err, cut.Load())
		}
	}
	// Older brew says this before it downloads: still watched.
	if brewInstalls.MatchString("==> Upgrading 1 outdated package:\n") || !brewInstalls.MatchString("x\n==> Installing ferrybox\n") {
		t.Error("brewInstalls")
	}
}

// A temp file left by a daemon that died is removed after a day; a new one
// (another download running) is not.
func TestDownloadRemovesOldParts(t *testing.T) {
	s := newFileServer(t, 100<<10, nil)
	d := testDownload(t, s)
	os.MkdirAll(d.Dir, 0o755)
	old, fresh := filepath.Join(d.Dir, ".ferrybox-1.part"), filepath.Join(d.Dir, ".ferrybox-2.part")
	os.WriteFile(old, []byte("x"), 0o600)
	os.WriteFile(fresh, []byte("x"), 0o600)
	day := time.Now().Add(-25 * time.Hour)
	os.Chtimes(old, day, day)
	path, err := d.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if exists(old) || !exists(fresh) || !exists(path) {
		t.Errorf("old %v, fresh %v", exists(old), exists(fresh))
	}
}
