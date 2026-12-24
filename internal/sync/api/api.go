// Package api serves the Sync push API of docs/protocol.md, section 7, on
// its own listener (config push_addr, default 127.0.0.1:7320): clients
// upload blobs and commit snapshots with a per-tenant token, and read them
// back to restore.
package api

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"

	"github.com/Phuzle/ferrybox/internal/history"
	"github.com/Phuzle/ferrybox/internal/sync/protocol"
	"github.com/Phuzle/ferrybox/internal/sync/store"
)

// isSQLiteFull reports whether err is SQLite's "database or disk is full".
func isSQLiteFull(err error) bool {
	var se *sqlite.Error
	return errors.As(err, &se) && se.Code()&0xff == sqlite3.SQLITE_FULL
}

// JSONMaxBytes caps JSON request bodies (protocol.md, section 7.3).
const JSONMaxBytes = 1 << 20

// UploadConcurrency is the uploads in flight per client the daemon asks for.
const UploadConcurrency = 6

// Auth failures: more than authMaxFailures from one address within
// authWindow get 429 until the window passes.
const (
	authMaxFailures = 20
	authWindow      = time.Minute
	// authMaxTracked bounds the addresses remembered at once.
	authMaxTracked = 10_000
)

// Handler serves /v1/.
type Handler struct {
	st  *store.Store
	log *slog.Logger
	now func() time.Time
	// history, when set, gets a line for each backup a client pushed.
	history history.Recorder

	// Work in flight, across all clients: past these, 503 with Retry-After.
	uploads, downloads, commits chan struct{}

	mu       sync.Mutex
	failures map[string]*failCount
}

type failCount struct {
	n     int
	since time.Time
}

// NewHandler returns the push API on st.
func NewHandler(st *store.Store, log *slog.Logger) *Handler {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Handler{st: st, log: log, now: time.Now, failures: map[string]*failCount{},
		uploads: make(chan struct{}, MaxUploads), downloads: make(chan struct{}, MaxDownloads),
		commits: make(chan struct{}, MaxCommits)}
}

// Caps on work in flight. An upload holds a zstd decoder (up to 8 MiB of
// window) and a temp file; a commit may hold a 64 MiB manifest.
const (
	MaxUploads   = 32
	MaxDownloads = 32
	MaxCommits   = 4
)

// Deadlines: every request gets RequestTimeout to send its headers-to-body
// and receive its answer; blob transfers get more, at MinTransferRate.
const (
	RequestTimeout  = time.Minute
	MinTransferRate = 32 << 10 // bytes per second
)

// transferDeadline is how long moving n bytes may take.
func transferDeadline(n int64) time.Duration {
	return RequestTimeout + time.Duration(n/MinTransferRate)*time.Second
}

// acquire takes a slot of sem, or answers 503 when every slot is taken.
func acquire(q *request, sem chan struct{}, what string) (release func(), err error) {
	select {
	case sem <- struct{}{}:
		return func() { <-sem }, nil
	default:
		q.w.Header().Set("Retry-After", "5")
		return nil, newErr(http.StatusServiceUnavailable, "UNAVAILABLE", "too many %s in progress; retry shortly", what)
	}
}

// apiError is one entry of an error response.
type apiError struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Detail  any    `json:"detail,omitempty"`
}

func newErr(status int, code, format string, a ...any) *store.Error {
	return &store.Error{Status: status, Code: code, Message: fmt.Sprintf(format, a...)}
}

// request carries what the handlers share.
type request struct {
	w      http.ResponseWriter
	r      *http.Request
	id     string
	tenant string
	status int
	pull   *Pull // the pull this request belongs to; nil on the listener
}

func (q *request) json(status int, v any) {
	b, err := json.Marshal(v)
	if err != nil {
		status = http.StatusInternalServerError
		b = []byte(`{"errors":[{"code":"INTERNAL","message":"internal error"}]}`)
	}
	q.bytes(status, "application/json", b)
}

func (q *request) bytes(status int, contentType string, b []byte) {
	h := q.w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Content-Length", strconv.Itoa(len(b)))
	q.status = status
	q.w.WriteHeader(status)
	if q.r.Method != http.MethodHead {
		q.w.Write(b)
	}
}

// fail answers with err: a *store.Error as itself, a full disk as 507, and
// anything else as 500 (logged, not shown).
func (h *Handler) fail(q *request, err error) {
	e, ok := store.AsError(err)
	switch {
	case ok:
	case errors.Is(err, syscall.ENOSPC) || isSQLiteFull(err):
		e = newErr(http.StatusInsufficientStorage, "STORAGE_FULL", "the daemon's disk is full")
		q.w.Header().Set("Retry-After", "600")
	case errors.Is(err, context.Canceled):
		e = newErr(http.StatusServiceUnavailable, "UNAVAILABLE", "the request was cancelled")
	default:
		h.log.Error("sync api: internal error", "request", q.id, "method", q.r.Method, "path", q.r.URL.Path, "err", err)
		e = newErr(http.StatusInternalServerError, "INTERNAL", "internal error (request %s)", q.id)
	}
	if e.Status == http.StatusUnauthorized {
		q.w.Header().Set("WWW-Authenticate", `Bearer realm="ferrybox"`)
	}
	q.json(e.Status, map[string]any{"errors": []apiError{{Code: e.Code, Message: e.Message, Detail: e.Detail}}})
}

// requestIDOK accepts a client's request id: 1 to 128 printable ASCII
// characters.
func requestIDOK(s string) bool {
	if s == "" || len(s) > 128 {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < 0x21 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func newRequestID() string {
	b := make([]byte, 8)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// ServeHTTP implements http.Handler.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.serve(w, r, nil) }

func (h *Handler) serve(w http.ResponseWriter, r *http.Request, pull *Pull) {
	start := h.now()
	q := &request{w: w, r: r, pull: pull, id: r.Header.Get("Ferrybox-Request-Id")}
	if !requestIDOK(q.id) {
		q.id = newRequestID()
	}
	w.Header().Set("Ferrybox-Request-Id", q.id)
	w.Header().Set("Ferrybox-Protocol", strconv.Itoa(protocol.Version))
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	rc := http.NewResponseController(w)
	rc.SetReadDeadline(start.Add(RequestTimeout))
	rc.SetWriteDeadline(start.Add(RequestTimeout))
	defer func() {
		h.log.Debug("sync api", "request", q.id, "method", r.Method, "path", r.URL.Path, "tenant", q.tenant,
			"status", q.status, "ms", h.now().Sub(start).Milliseconds())
	}()
	if err := h.route(q); err != nil {
		h.fail(q, err)
	}
}

// route checks the protocol version and the token, then dispatches.
func (h *Handler) route(q *request) error {
	r := q.r
	if v := r.Header.Get("Ferrybox-Protocol"); v != "" && v != strconv.Itoa(protocol.Version) {
		e := newErr(http.StatusBadRequest, "PROTOCOL_UNSUPPORTED", "protocol %q is not supported", v)
		e.Detail = map[string]any{"supported": []int{protocol.Version}}
		return e
	}
	if ce := r.Header.Get("Content-Encoding"); ce != "" && !strings.EqualFold(ce, "identity") {
		return newErr(http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE",
			"Content-Encoding %q is not used: send blobs as application/zstd", ce)
	}
	rest, ok := strings.CutPrefix(r.URL.Path, "/v1/")
	if !ok {
		return newErr(http.StatusNotFound, "NOT_FOUND", "no such endpoint; the API is under /v1/")
	}
	if rest == "" {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			return methodNotAllowed(q, "GET, HEAD")
		}
		return h.capabilities(q)
	}
	if q.pull != nil {
		return h.routePull(q, rest)
	}

	tenant, disabled, err := h.authenticate(q)
	if err != nil {
		return err
	}
	seg := strings.Split(rest, "/")
	if seg[0] != tenant {
		return newErr(http.StatusForbidden, "DENIED", "this token is not valid for tenant %q", seg[0])
	}
	if disabled {
		return newErr(http.StatusForbidden, "DENIED", "tenant %s is disabled", tenant)
	}
	q.tenant = tenant
	switch {
	case len(seg) == 3 && seg[1] == "blobs" && seg[2] == "missing":
		if r.Method != http.MethodPost {
			return methodNotAllowed(q, "POST")
		}
		return h.missing(q)
	case len(seg) == 3 && seg[1] == "blobs":
		switch r.Method {
		case http.MethodPut:
			return h.putBlob(q, seg[2])
		case http.MethodGet, http.MethodHead:
			return h.getBlob(q, seg[2])
		}
		return methodNotAllowed(q, "PUT, GET, HEAD")
	case len(seg) == 4 && seg[1] == "jobs" && seg[3] == "snapshots":
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			return methodNotAllowed(q, "GET, HEAD")
		}
		return h.listSnapshots(q, seg[2])
	case len(seg) == 5 && seg[1] == "jobs" && seg[3] == "snapshots":
		switch r.Method {
		case http.MethodPut:
			return h.commit(q, seg[2], seg[4])
		case http.MethodGet, http.MethodHead:
			return h.getSnapshot(q, seg[2], seg[4])
		}
		return methodNotAllowed(q, "PUT, GET, HEAD")
	}
	return newErr(http.StatusNotFound, "NOT_FOUND", "no such endpoint")
}

func methodNotAllowed(q *request, allow string) error {
	q.w.Header().Set("Allow", allow)
	return newErr(http.StatusMethodNotAllowed, "METHOD_NOT_ALLOWED", "use %s", allow)
}

// authenticate returns the tenant of the request's bearer token. The token
// is always checked first, so a valid one is never refused because others
// failed from the same address (behind a tunnel every client is 127.0.0.1).
// Failures are counted per address; past authMaxFailures a minute they are
// answered 429 instead of 401, which tells a misconfigured client to back
// off.
func (h *Handler) authenticate(q *request) (string, bool, error) {
	token, ok := bearer(q.r.Header.Get("Authorization"))
	var tenant string
	var disabled bool
	var err error
	if ok {
		tenant, disabled, err = h.st.Authenticate(q.r.Context(), token)
	}
	if ok && !errors.Is(err, store.ErrUnauthorized) {
		return tenant, disabled, err
	}
	if h.countFailure(remoteIP(q.r)) {
		q.w.Header().Set("Retry-After", strconv.Itoa(int(authWindow/time.Second)))
		return "", false, newErr(http.StatusTooManyRequests, "TOO_MANY_REQUESTS", "too many failed authentications; check the token, wait and retry")
	}
	return "", false, newErr(http.StatusUnauthorized, "UNAUTHORIZED", "send Authorization: Bearer <the tenant's token>")
}

// countFailure records a failed authentication from ip and reports whether
// that address is over the limit.
func (h *Handler) countFailure(ip string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	now := h.now()
	fc := h.failures[ip]
	if fc != nil && now.Sub(fc.since) > authWindow {
		delete(h.failures, ip)
		fc = nil
	}
	if fc == nil {
		if len(h.failures) >= authMaxTracked {
			for k, v := range h.failures {
				if now.Sub(v.since) > authWindow {
					delete(h.failures, k)
				}
			}
		}
		if len(h.failures) >= authMaxTracked {
			return true // too many addresses failing at once: slow them all
		}
		fc = &failCount{since: now}
		h.failures[ip] = fc
	}
	fc.n++
	return fc.n > authMaxFailures
}

func bearer(h string) (string, bool) {
	scheme, token, ok := strings.Cut(h, " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return "", false
	}
	token = strings.TrimSpace(token)
	return token, token != "" && len(token) <= store.TokenMaxBytes
}

func remoteIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

func (h *Handler) capabilities(q *request) error {
	keys, err := h.st.EnsureReceiptKey(q.r.Context())
	if err != nil {
		return err
	}
	type key struct {
		Key    string `json:"key"`
		Status string `json:"status"`
	}
	rk := make([]key, len(keys))
	for i, k := range keys {
		rk[i] = key{k.Key, k.Status}
	}
	q.json(http.StatusOK, map[string]any{
		"protocol":  protocol.Version,
		"versions":  []int{protocol.Version},
		"chunkers":  []string{"fastcdc-v1"},
		"blobTypes": []string{"application/zstd", "application/octet-stream"},
		"limits": map[string]int{
			"blobMaxBytes": store.BlobMaxBytes, "blobMaxBodyBytes": store.BlobMaxBodyBytes,
			"chunkMaxBytes": store.ChunkMaxBytes, "missingMaxDigests": store.MissingMaxDigests,
			"manifestMaxEntries": protocol.ManifestMaxEntries, "listMaxResults": store.ListMaxResults,
			"uploadConcurrency": UploadConcurrency,
		},
		"receiptKeys": rk,
	})
	return nil
}

// readJSON decodes a JSON request body of at most JSONMaxBytes into v.
func readJSON(q *request, v any) error {
	if mt, _, err := mime.ParseMediaType(q.r.Header.Get("Content-Type")); err != nil || mt != "application/json" {
		return newErr(http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE", "send Content-Type: application/json")
	}
	if q.r.ContentLength > JSONMaxBytes {
		return newErr(http.StatusRequestEntityTooLarge, "TOO_LARGE", "a JSON body is at most %d bytes", JSONMaxBytes)
	}
	b, err := io.ReadAll(io.LimitReader(q.r.Body, JSONMaxBytes+1))
	if err != nil {
		return newErr(http.StatusBadRequest, "BAD_REQUEST", "reading the body: %v", err)
	}
	if len(b) > JSONMaxBytes {
		return newErr(http.StatusRequestEntityTooLarge, "TOO_LARGE", "a JSON body is at most %d bytes", JSONMaxBytes)
	}
	if err := json.Unmarshal(b, v); err != nil {
		return newErr(http.StatusBadRequest, "BAD_REQUEST", "the body is not the JSON this endpoint takes: %v", err)
	}
	return nil
}

func (h *Handler) missing(q *request) error {
	var body struct {
		Digests *[]string `json:"digests"`
	}
	if err := readJSON(q, &body); err != nil {
		return err
	}
	if body.Digests == nil {
		return newErr(http.StatusBadRequest, "BAD_REQUEST", `the body needs "digests"`)
	}
	if len(*body.Digests) > store.MissingMaxDigests {
		return newErr(http.StatusRequestEntityTooLarge, "TOO_LARGE", "at most %d digests per request", store.MissingMaxDigests)
	}
	missing, err := h.st.Missing(q.r.Context(), q.tenant, *body.Digests)
	if err != nil {
		return err
	}
	q.json(http.StatusOK, map[string]any{"missing": missing})
	return nil
}

// parseSize reads a non-negative decimal header value.
func parseSize(s string) (int64, bool) {
	if s == "" || len(s) > 18 {
		return 0, false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseInt(s, 10, 64)
	return n, err == nil
}

func (h *Handler) putBlob(q *request, digest string) error {
	r := q.r
	var enc store.Encoding
	switch mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt {
	case "application/zstd":
		enc = store.Zstd
	case "application/octet-stream":
		enc = store.Raw
	default:
		return newErr(http.StatusUnsupportedMediaType, "UNSUPPORTED_MEDIA_TYPE",
			"a blob is application/zstd or application/octet-stream")
	}
	if r.ContentLength < 0 || r.Header.Get("Content-Length") == "" {
		return newErr(http.StatusLengthRequired, "LENGTH_REQUIRED", "send Content-Length; chunked uploads are not taken")
	}
	if r.ContentLength > store.BlobMaxBodyBytes {
		return newErr(http.StatusRequestEntityTooLarge, "TOO_LARGE", "a blob upload is at most %d bytes", store.BlobMaxBodyBytes)
	}
	size, ok := parseSize(r.Header.Get("Ferrybox-Blob-Size"))
	if !ok {
		return newErr(http.StatusBadRequest, "SIZE_INVALID", "send Ferrybox-Blob-Size: the content's size in bytes")
	}
	if enc == store.Raw && r.ContentLength != size {
		return newErr(http.StatusBadRequest, "SIZE_INVALID",
			"an application/octet-stream body is the content: Content-Length %d, Ferrybox-Blob-Size %d", r.ContentLength, size)
	}
	release, err := acquire(q, h.uploads, "uploads")
	if err != nil {
		return err
	}
	defer release()
	http.NewResponseController(q.w).SetReadDeadline(time.Now().Add(transferDeadline(r.ContentLength)))
	body := http.MaxBytesReader(q.w, r.Body, store.BlobMaxBodyBytes)
	created, err := h.st.PutBlob(r.Context(), q.tenant, digest, size, enc, body)
	var be *store.BodyError
	if errors.As(err, &be) {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			return newErr(http.StatusRequestEntityTooLarge, "TOO_LARGE", "a blob upload is at most %d bytes", store.BlobMaxBodyBytes)
		}
		return newErr(http.StatusBadRequest, "BAD_REQUEST", "%v", be)
	}
	if err != nil {
		return err
	}
	q.w.Header().Set("Ferrybox-Digest", digest)
	if !created {
		// Already stored, so the body was not read. Read it anyway: some
		// clients (fetch in particular) report an answer that arrives
		// before the body is sent as a network error.
		io.Copy(io.Discard, body)
		q.bytes(http.StatusOK, "application/json", []byte("{}"))
		return nil
	}
	q.bytes(http.StatusCreated, "application/json", []byte("{}"))
	return nil
}

// acceptQ returns the quality the Accept header gives the media type mt.
func acceptQ(accept, mt string) float64 {
	if strings.TrimSpace(accept) == "" {
		return 1
	}
	typ, _, _ := strings.Cut(mt, "/")
	best, bestSpec := 0.0, -1
	for _, part := range strings.Split(accept, ",") {
		m, params, err := mime.ParseMediaType(strings.TrimSpace(part))
		if err != nil {
			continue
		}
		spec := -1
		switch {
		case m == mt:
			spec = 2
		case m == typ+"/*":
			spec = 1
		case m == "*/*":
			spec = 0
		}
		if spec < bestSpec || spec < 0 {
			continue
		}
		qv := 1.0
		if s, ok := params["q"]; ok {
			if f, err := strconv.ParseFloat(s, 64); err == nil && f >= 0 && f <= 1 {
				qv = f
			}
		}
		best, bestSpec = qv, spec
	}
	return best
}

func (h *Handler) getBlob(q *request, digest string) error {
	accept := q.r.Header.Get("Accept")
	qz, qr := acceptQ(accept, "application/zstd"), acceptQ(accept, "application/octet-stream")
	if qz == 0 && qr == 0 {
		return newErr(http.StatusNotAcceptable, "NOT_ACCEPTABLE", "a blob is sent as application/zstd or application/octet-stream")
	}
	raw := qr > qz
	release, err := acquire(q, h.downloads, "downloads")
	if err != nil {
		return err
	}
	defer release()
	b, err := h.st.OpenBlob(q.r.Context(), q.tenant, digest)
	if err != nil {
		return err
	}
	defer b.Close()
	hd := q.w.Header()
	hd.Set("Ferrybox-Digest", digest)
	hd.Set("Ferrybox-Blob-Size", strconv.FormatInt(b.Size, 10))
	hd.Set("Vary", "Accept")
	n := b.StoredSize
	if raw {
		hd.Set("Content-Type", "application/octet-stream")
		n = b.Size
	} else {
		hd.Set("Content-Type", "application/zstd")
	}
	hd.Set("Content-Length", strconv.FormatInt(n, 10))
	http.NewResponseController(q.w).SetWriteDeadline(time.Now().Add(transferDeadline(n)))
	q.status = http.StatusOK
	q.w.WriteHeader(http.StatusOK)
	if q.r.Method == http.MethodHead {
		return nil
	}
	var src io.Reader = b
	if raw {
		dec, err := store.NewDecoder(b)
		if err != nil {
			h.log.Error("sync api: blob decoder", "err", err)
			return nil
		}
		defer dec.Close()
		src = dec
	}
	if _, err := io.CopyN(q.w, src, n); err != nil && !errors.Is(err, syscall.EPIPE) {
		// Headers are sent: all we can do is cut the response short.
		h.log.Warn("sync api: sending a blob failed", "request", q.id, "digest", digest, "err", err)
		panic(http.ErrAbortHandler)
	}
	return nil
}

func (h *Handler) commit(q *request, job, tag string) error {
	var body struct {
		Manifest *string `json:"manifest"`
		Size     *int64  `json:"size"`
	}
	if err := readJSON(q, &body); err != nil {
		return err
	}
	if body.Manifest == nil || body.Size == nil {
		return newErr(http.StatusBadRequest, "BAD_REQUEST", `the body needs "manifest" and "size"`)
	}
	release, err := acquire(q, h.commits, "commits")
	if err != nil {
		return err
	}
	defer release()
	receipt, created, err := h.st.Commit(q.r.Context(), q.tenant, job, tag, *body.Manifest, *body.Size)
	if err != nil {
		return err
	}
	status := http.StatusOK
	if created {
		status = http.StatusCreated
		h.log.Info("sync: snapshot committed", "tenant", q.tenant, "job", job, "tag", tag, "request", q.id)
	}
	q.bytes(status, "application/json", receipt)
	own := q.pull != nil && q.r.Header.Get(PullPhaseHeader) == PullPhaseBackup
	if created && !own && h.history != nil { // a pull's own backup gets its line when the run ends
		h.history.Record(pushedLine(q.tenant, job, tag, receipt))
	}
	if q.pull != nil {
		q.pull.committed(job, tag, receipt, own)
	}
	return nil
}

func (h *Handler) getSnapshot(q *request, job, tag string) error {
	receipt, err := h.st.Snapshot(q.r.Context(), q.tenant, job, tag)
	if err != nil {
		return err
	}
	q.bytes(http.StatusOK, "application/json", receipt)
	return nil
}

func (h *Handler) listSnapshots(q *request, job string) error {
	v := q.r.URL.Query()
	n := 100
	if s := v.Get("n"); s != "" {
		i, ok := parseSize(s)
		if !ok || i < 1 || i > store.ListMaxResults {
			return newErr(http.StatusBadRequest, "BAD_REQUEST", "n is 1 to %d", store.ListMaxResults)
		}
		n = int(i)
	}
	list, next, err := h.st.ListSnapshots(q.r.Context(), q.tenant, job, n, v.Get("last"))
	if err != nil {
		return err
	}
	resp := map[string]any{"snapshots": list}
	if next != "" {
		resp["next"] = next
	}
	q.json(http.StatusOK, resp)
	return nil
}
