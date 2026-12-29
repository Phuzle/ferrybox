package selfupdate

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Why ferrybox downloads the archive itself: brew fetches it over one
// connection, and GitHub's file server gives a single connection as little
// as 12 to 260 KB/s on some networks, while it gives eight of them each as
// much. brew's curl also waits on a connection that brings nothing, without
// a limit. So the archive is fetched in 1 MiB pieces, several at a time, a
// piece that stalls is asked again on a new connection, and the whole file
// goes into Homebrew's cache under the name brew looks for. brew then finds
// it ("Already downloaded"), checks its SHA-256 again and installs it.

// Defaults of a Download.
const (
	DefaultParallel  = 8
	DefaultPieceSize = 1 << 20
	DefaultSilence   = 10 * time.Second
	DefaultMinRate   = 20 << 10 // bytes a second
	DefaultRateOver  = 10 * time.Second
	DefaultTries     = 8
	// maxArchive is more than any release archive will be.
	maxArchive = 256 << 20
	// maxResolves is how often an expired signed address is asked for anew.
	maxResolves = 32
)

// Download fetches one release archive into Homebrew's cache.
type Download struct {
	URL    string // the formula's address
	SHA256 string // the formula's, lowercase hex
	Name   string // the file's name (brew's cache file is <sha256 of URL>--<Name>)
	Dir    string // <brew --cache>/downloads
	// Size is the size the release gives, 0 when not known.
	Size int64

	// Client defaults to NewDownloadClient(Parallel).
	Client    *http.Client
	UserAgent string
	Parallel  int           // pieces at a time, DefaultParallel
	PieceSize int64         // DefaultPieceSize
	Silence   time.Duration // a piece with no byte for this long is asked again
	MinRate   int64         // or one under MinRate bytes/s for RateOver
	RateOver  time.Duration
	Tries     int // per piece, DefaultTries
	// Progress is told how far it is, a few times a second. total is 0
	// until the server has answered.
	Progress func(done, total int64)
	// Logf gets lines for the job's log.
	Logf func(format string, args ...any)

	done     atomic.Int64
	total    atomic.Int64
	mu       sync.Mutex
	signed   string // the address after the redirect
	resolves int
	dropped  atomic.Int64
}

// CachePath is where brew looks for the archive of url, named name.
func CachePath(dir, url, name string) string {
	sum := sha256.Sum256([]byte(url))
	return filepath.Join(dir, hex.EncodeToString(sum[:])+"--"+name)
}

// NewDownloadClient is an HTTP client for a Download: the proxy from the
// environment, HTTP/1.1 only (HTTP/2 would carry every piece over one
// connection, which is what is slow), no overall timeout (the watchdog
// drops stalled pieces) and no transparent gzip.
func NewDownloadClient(parallel int) *http.Client {
	t := http.DefaultTransport.(*http.Transport).Clone()
	t.Proxy = http.ProxyFromEnvironment
	t.Protocols = new(http.Protocols)
	t.Protocols.SetHTTP1(true)
	t.ForceAttemptHTTP2 = false
	// Offer only HTTP/1.1 in the TLS handshake as well.
	t.TLSClientConfig = &tls.Config{NextProtos: []string{"http/1.1"}}
	t.TLSNextProto = map[string]func(string, *tls.Conn) http.RoundTripper{}
	t.DisableCompression = true
	t.MaxIdleConnsPerHost = max(parallel, 2)
	t.ResponseHeaderTimeout = 0
	return &http.Client{Transport: t}
}

var (
	errSilent = errors.New("nothing arrived")
	errSlow   = errors.New("too slow")
	// errMismatch: what arrived is not the formula's file.
	errMismatch = errors.New("the file from GitHub does not match the formula")
)

func (d *Download) defaults() {
	if d.Parallel <= 0 {
		d.Parallel = DefaultParallel
	}
	if d.PieceSize <= 0 {
		d.PieceSize = DefaultPieceSize
	}
	if d.Silence <= 0 {
		d.Silence = DefaultSilence
	}
	if d.MinRate <= 0 {
		d.MinRate = DefaultMinRate
	}
	if d.RateOver <= 0 {
		d.RateOver = DefaultRateOver
	}
	if d.Tries <= 0 {
		d.Tries = DefaultTries
	}
	if d.Client == nil {
		d.Client = NewDownloadClient(d.Parallel)
	}
	if d.Logf == nil {
		d.Logf = func(string, ...any) {}
	}
}

// Run downloads the archive, checks its size and SHA-256, and puts it into
// Homebrew's cache, never over a file that is there. It returns the cache
// file. On any error, or when ctx ends, nothing of it is left behind and
// no request is still running.
func (d *Download) Run(ctx context.Context) (string, error) {
	d.defaults()
	final := CachePath(d.Dir, d.URL, d.Name)
	if have, err := d.cached(final); have != "" || err != nil {
		return have, err
	}
	if err := os.MkdirAll(d.Dir, 0o755); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(d.Dir, ".ferrybox-*.part")
	if err != nil {
		return "", err
	}
	published := false
	defer func() {
		tmp.Close()
		if !published {
			os.Remove(tmp.Name())
		}
	}()

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	var report sync.WaitGroup
	report.Go(func() { d.report(ctx) })
	err = d.fetch(ctx, tmp)
	cancel()
	report.Wait()
	if err != nil {
		return "", err
	}
	if d.Progress != nil {
		d.Progress(d.done.Load(), d.total.Load())
	}
	if err := d.check(tmp); err != nil {
		return "", err
	}
	if err := tmp.Close(); err != nil {
		return "", err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return "", err
	}
	// A link fails when the name is taken: never over another file.
	if err := os.Link(tmp.Name(), final); err != nil {
		if errors.Is(err, fs.ErrExist) {
			return d.cached(final)
		}
		return "", err
	}
	published = true
	os.Remove(tmp.Name())
	return final, nil
}

// cached: brew's cache has the archive already. A file there that is not
// the formula's is left to brew, which checks it again.
func (d *Download) cached(final string) (string, error) {
	files, _ := filepath.Glob(strings.TrimSuffix(final, d.Name) + "*")
	for _, f := range files {
		if strings.HasSuffix(f, ".incomplete") {
			continue
		}
		if sum, err := fileSHA256(f); err == nil && sum == d.SHA256 {
			d.Logf("Already in Homebrew's cache: %s", filepath.Base(f))
			return f, nil
		}
		return "", fmt.Errorf("Homebrew's cache has another file for this address (%s); brew checks it", filepath.Base(f))
	}
	return "", nil
}

func (d *Download) check(f *os.File) error {
	fi, err := f.Stat()
	if err != nil {
		return err
	}
	if t := d.total.Load(); t > 0 && fi.Size() != t {
		return fmt.Errorf("%w: %d of %d bytes", errMismatch, fi.Size(), t)
	}
	if d.Size > 0 && fi.Size() != d.Size {
		return fmt.Errorf("%w: %d bytes, the release says %d", errMismatch, fi.Size(), d.Size)
	}
	sum, err := fileSHA256(f.Name())
	if err != nil {
		return err
	}
	if sum != d.SHA256 {
		return fmt.Errorf("%w (SHA-256 %s, the formula says %s)", errMismatch, sum, d.SHA256)
	}
	return nil
}

func fileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (d *Download) report(ctx context.Context) {
	if d.Progress == nil {
		return
	}
	d.Progress(0, d.Size)
	t := time.NewTicker(250 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			total := d.total.Load()
			if total == 0 {
				total = d.Size
			}
			d.Progress(d.done.Load(), total)
		}
	}
}

// fetch asks for the first piece; the answer says whether the server
// gives pieces at all, and how big the file is.
func (d *Download) fetch(ctx context.Context, f *os.File) error {
	var last error
	for try := 1; try <= d.Tries; try++ {
		pctx, cancel := context.WithCancelCause(ctx)
		resp, err := d.get(pctx, cancel, d.URL, 0, d.PieceSize-1)
		if err != nil {
			cancel(nil)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			last = err
			if !retryable(err) {
				return err
			}
			continue
		}
		d.mu.Lock()
		d.signed = resp.Request.URL.String()
		d.mu.Unlock()
		switch resp.StatusCode {
		case http.StatusPartialContent:
			start, end, total, ok := contentRange(resp.Header.Get("Content-Range"))
			if !ok || start != 0 || total <= 0 {
				resp.Body.Close()
				cancel(nil)
				return fmt.Errorf("GitHub answered a range it was not asked for (%q)", resp.Header.Get("Content-Range"))
			}
			if total > maxArchive {
				resp.Body.Close()
				cancel(nil)
				return fmt.Errorf("the file is %d bytes, more than an archive can be", total)
			}
			if d.Size > 0 && total != d.Size {
				resp.Body.Close()
				cancel(nil)
				return fmt.Errorf("%w: GitHub has %d bytes, the release says %d", errMismatch, total, d.Size)
			}
			d.total.Store(total)
			d.Logf("Downloading %s (%.1f MB) in pieces, %d at a time", d.Name, float64(total)/(1<<20), d.Parallel)
			buf, err := d.read(pctx, cancel, resp.Body, end+1)
			resp.Body.Close()
			cancel(nil)
			if err != nil {
				if ctx.Err() != nil {
					return ctx.Err()
				}
				last = err
				d.dropped.Add(1)
				continue
			}
			if _, err := f.WriteAt(buf, 0); err != nil {
				return err
			}
			return d.pieces(ctx, f, end+1, total)
		case http.StatusOK:
			d.Logf("GitHub gives no pieces here; downloading %s over one connection", d.Name)
			err := d.whole(pctx, cancel, f, resp)
			cancel(nil)
			if err == nil || ctx.Err() != nil || !retryable(err) {
				return err
			}
			last = err
			d.dropped.Add(1)
		default:
			resp.Body.Close()
			cancel(nil)
			last = fmt.Errorf("GitHub answered %s", resp.Status)
			if !retryableStatus(resp.StatusCode) {
				return last
			}
			if err := sleep(ctx, time.Second); err != nil {
				return err
			}
		}
	}
	return fmt.Errorf("gave up after %d tries: %w", d.Tries, last)
}

// whole reads a server's whole answer (no Range) into f.
func (d *Download) whole(ctx context.Context, cancel context.CancelCauseFunc, f *os.File, resp *http.Response) error {
	defer resp.Body.Close()
	if resp.ContentLength > maxArchive {
		return fmt.Errorf("the file is %d bytes, more than an archive can be", resp.ContentLength)
	}
	if resp.ContentLength > 0 {
		d.total.Store(resp.ContentLength)
	}
	if err := f.Truncate(0); err != nil {
		return err
	}
	var n atomic.Int64
	stop := d.watch(ctx, cancel, &n)
	defer stop()
	got := int64(0)
	buf := make([]byte, 32<<10)
	for {
		k, err := resp.Body.Read(buf)
		if k > 0 {
			if got+int64(k) > maxArchive {
				return errors.New("the file is bigger than an archive can be")
			}
			if _, werr := f.WriteAt(buf[:k], got); werr != nil {
				return werr
			}
			got += int64(k)
			n.Add(int64(k))
			d.done.Add(int64(k))
		}
		if err == io.EOF {
			if resp.ContentLength <= 0 {
				d.total.Store(got)
			}
			return nil
		}
		if err != nil {
			d.done.Add(-got)
			if c := context.Cause(ctx); c != nil {
				return retryErr{c}
			}
			return retryErr{err}
		}
	}
}

// pieces fetches [from, total) in pieces, Parallel at a time.
func (d *Download) pieces(ctx context.Context, f *os.File, from, total int64) error {
	type piece struct{ start, end int64 }
	var list []piece
	for s := from; s < total; s += d.PieceSize {
		list = append(list, piece{s, min(s+d.PieceSize, total) - 1})
	}
	if len(list) == 0 {
		return nil
	}
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	queue := make(chan int, len(list))
	for i := range list {
		queue <- i
	}
	var left atomic.Int64
	left.Store(int64(len(list)))
	tries := make([]atomic.Int32, len(list))
	var wg sync.WaitGroup
	for range min(d.Parallel, len(list)) {
		wg.Go(func() {
			for {
				var i int
				select {
				case <-ctx.Done():
					return
				case j, ok := <-queue:
					if !ok {
						return
					}
					i = j
				}
				p := list[i]
				err := d.piece(ctx, f, p.start, p.end)
				switch {
				case err == nil:
					if left.Add(-1) == 0 {
						close(queue)
					}
				case ctx.Err() != nil:
					return
				case !retryable(err) || tries[i].Add(1) >= int32(d.Tries):
					cancel(fmt.Errorf("bytes %d-%d: %w", p.start, p.end, err))
					return
				default:
					d.dropped.Add(1)
					queue <- i // on a new connection
				}
			}
		})
	}
	wg.Wait()
	if err := context.Cause(ctx); err != nil {
		return err
	}
	if n := d.dropped.Load(); n > 0 {
		d.Logf("%d pieces were slow or silent and were asked again", n)
	}
	return nil
}

// piece fetches bytes start..end (inclusive) and writes them into f.
func (d *Download) piece(ctx context.Context, f *os.File, start, end int64) error {
	pctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	d.mu.Lock()
	addr := d.signed
	d.mu.Unlock()
	resp, err := d.get(pctx, cancel, addr, start, end)
	if err != nil {
		return err
	}
	if resp.StatusCode != http.StatusPartialContent && addr != d.URL && expired(resp.StatusCode) {
		// The signed address after the redirect has expired: ask again.
		resp.Body.Close()
		d.mu.Lock()
		d.resolves++
		n := d.resolves
		d.mu.Unlock()
		if n > maxResolves {
			return fmt.Errorf("GitHub answered %s again and again", resp.Status)
		}
		if resp, err = d.get(pctx, cancel, d.URL, start, end); err != nil {
			return err
		}
		if resp.StatusCode == http.StatusPartialContent {
			d.mu.Lock()
			d.signed = resp.Request.URL.String()
			d.mu.Unlock()
		}
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusPartialContent {
		if retryableStatus(resp.StatusCode) {
			_ = sleep(ctx, time.Second)
			return retryErr{fmt.Errorf("GitHub answered %s", resp.Status)}
		}
		if expired(resp.StatusCode) {
			return retryErr{fmt.Errorf("GitHub answered %s for a new address", resp.Status)}
		}
		return fmt.Errorf("GitHub answered %s for a piece", resp.Status)
	}
	s, e, _, ok := contentRange(resp.Header.Get("Content-Range"))
	if !ok || s != start || e != end {
		return fmt.Errorf("GitHub answered bytes %d-%d for %d-%d", s, e, start, end)
	}
	buf, err := d.read(pctx, cancel, resp.Body, end-start+1)
	if err != nil {
		return err
	}
	_, err = f.WriteAt(buf, start)
	return err
}

// read reads exactly n bytes of body, dropping it when it stalls.
func (d *Download) read(ctx context.Context, cancel context.CancelCauseFunc, body io.Reader, n int64) ([]byte, error) {
	var got atomic.Int64
	stop := d.watch(ctx, cancel, &got)
	defer stop()
	buf := make([]byte, n)
	off := int64(0)
	for off < n {
		k, err := body.Read(buf[off:min(off+32<<10, n)])
		if k > 0 {
			off += int64(k)
			got.Add(int64(k))
			d.done.Add(int64(k))
		}
		if err != nil {
			if err == io.EOF && off == n {
				break
			}
			d.done.Add(-off)
			if c := context.Cause(ctx); c != nil && !errors.Is(c, context.Canceled) {
				return nil, retryErr{c}
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			if err == io.EOF {
				err = io.ErrUnexpectedEOF
			}
			return nil, retryErr{err}
		}
	}
	return buf, nil
}

// get asks for bytes start..end of addr. The answer's headers must come
// within Silence, else cancel drops the request.
func (d *Download) get(ctx context.Context, cancel context.CancelCauseFunc, addr string, start, end int64) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, addr, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Range", fmt.Sprintf("bytes=%d-%d", start, end))
	if d.UserAgent != "" {
		req.Header.Set("User-Agent", d.UserAgent)
	}
	silent := fmt.Errorf("%w for %s", errSilent, d.Silence)
	t := time.AfterFunc(d.Silence, func() { cancel(silent) })
	resp, err := d.Client.Do(req)
	if !t.Stop() {
		if resp != nil {
			resp.Body.Close()
		}
		return nil, retryErr{silent}
	}
	if err != nil {
		return nil, retryErr{err}
	}
	return resp, nil
}

// watch cancels ctx when n has not grown for Silence, or has grown by less
// than MinRate a second over RateOver. stop ends the watch.
func (d *Download) watch(ctx context.Context, cancel context.CancelCauseFunc, n *atomic.Int64) (stop func()) {
	type sample struct {
		at time.Time
		n  int64
	}
	done := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		tick := min(d.Silence, d.RateOver) / 10
		t := time.NewTicker(max(tick, 10*time.Millisecond))
		defer t.Stop()
		start := time.Now()
		moved, last := start, int64(0)
		samples := []sample{{start, 0}}
		for {
			select {
			case <-ctx.Done():
				return
			case <-done:
				return
			case now := <-t.C:
				cur := n.Load()
				if cur != last {
					moved, last = now, cur
				}
				if now.Sub(moved) >= d.Silence {
					cancel(fmt.Errorf("%w for %s", errSilent, d.Silence))
					return
				}
				samples = append(samples, sample{now, cur})
				for len(samples) > 1 && now.Sub(samples[1].at) >= d.RateOver {
					samples = samples[1:]
				}
				if s := samples[0]; now.Sub(s.at) >= d.RateOver {
					rate := float64(cur-s.n) / now.Sub(s.at).Seconds()
					if rate < float64(d.MinRate) {
						cancel(fmt.Errorf("%w: %d bytes/s for %s", errSlow, int64(rate), d.RateOver))
						return
					}
				}
			}
		}
	})
	return func() { close(done); wg.Wait() }
}

// retryErr marks an error after which the piece is asked again.
type retryErr struct{ err error }

func (e retryErr) Error() string { return e.err.Error() }
func (e retryErr) Unwrap() error { return e.err }

func retryable(err error) bool {
	var r retryErr
	return errors.As(err, &r)
}

func retryableStatus(code int) bool {
	return code == http.StatusTooManyRequests || code >= 500
}

// expired: the signed address no longer works.
func expired(code int) bool {
	return code == http.StatusForbidden || code == http.StatusUnauthorized || code == http.StatusNotFound || code == http.StatusGone || code == http.StatusBadRequest
}

// contentRange parses "bytes 0-1048575/16884123".
func contentRange(h string) (start, end, total int64, ok bool) {
	rest, found := strings.CutPrefix(h, "bytes ")
	if !found {
		return 0, 0, 0, false
	}
	span, size, found := strings.Cut(rest, "/")
	if !found {
		return 0, 0, 0, false
	}
	a, b, found := strings.Cut(span, "-")
	if !found {
		return 0, 0, 0, false
	}
	var err error
	if start, err = strconv.ParseInt(a, 10, 64); err != nil {
		return 0, 0, 0, false
	}
	if end, err = strconv.ParseInt(b, 10, 64); err != nil || end < start {
		return 0, 0, 0, false
	}
	if size == "*" {
		return start, end, 0, true
	}
	if total, err = strconv.ParseInt(size, 10, 64); err != nil || total <= end {
		return 0, 0, 0, false
	}
	return start, end, total, true
}

func sleep(ctx context.Context, d time.Duration) error {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
