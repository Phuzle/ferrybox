package api

import (
	"errors"
	"mime"
	"net/http"
	"path"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/sync/restore"
)

const (
	// downloadWrite bounds one write of a download, so a browser that
	// stopped reading does not hold it open.
	downloadWrite = time.Minute
	// downloadCheck is how often a download checks that the session that
	// started it is still signed in.
	downloadCheck = 15 * time.Second
)

var errSignedOut = errors.New("the dashboard session ended")

// serveDownload streams a file of a snapshot, or a folder (all of it
// without ?path=) as a tar. What a backup holds is untrusted: it is always
// an attachment of a type no browser renders.
func (s *Service) serveDownload(c *call) error {
	select {
	case s.downloads <- struct{}{}:
		defer func() { <-s.downloads }()
	default:
		return refuse(http.StatusServiceUnavailable, "unavailable", "%d downloads are running already: wait for one", MaxSnapshotDownloads)
	}
	ref, snap, src, err := s.find(c)
	if err != nil {
		return err
	}
	p := c.r.URL.Query().Get("path")
	typ, size := "dir", int64(-1)
	if p != "" {
		e, err := snap.Entry(p)
		if err != nil {
			return err
		}
		if typ = e.Type; typ == "file" {
			size = *e.Size
		}
	}
	name := ref.tenant + "-" + ref.job + "-" + ref.Tag
	out := &download{w: c.w, r: c.r, rc: http.NewResponseController(c.w), checked: time.Now()}
	h := map[string]string{"X-Content-Type-Options": "nosniff", "Cache-Control": "no-store",
		"Content-Security-Policy": "sandbox; default-src 'none'", "Accept-Ranges": "none"}
	switch typ {
	case "file":
		h["Content-Type"] = "application/octet-stream"
		h["Content-Length"] = strconv.FormatInt(size, 10)
		h["Content-Disposition"] = attachment(path.Base(p))
	case "dir":
		if p != "" {
			name += "-" + path.Base(p)
		}
		h["Content-Type"] = "application/x-tar"
		h["Content-Disposition"] = attachment(name + ".tar")
	default:
		return badRequest("%q is a symlink: download the folder it is in", p)
	}
	out.header = h
	if c.r.Method == http.MethodHead {
		out.begin()
		return nil
	}
	if typ == "file" {
		err = snap.WriteFile(c.ctx(), p, out)
	} else if snap, err = snap.Sub(p); err == nil {
		_, err = snap.ToTar(c.ctx(), out, restore.Options{})
	}
	if err == nil {
		out.begin() // an empty file wrote nothing
		out.rc.Flush()
		out.rc.SetWriteDeadline(time.Time{}) // the connection may serve more requests
		return nil
	}
	if !out.begun {
		if src.machine == nil {
			err = refuse(http.StatusUnprocessableEntity, "snapshot_damaged", "%v", err)
		}
		return err
	}
	if c.ctx().Err() == nil {
		s.log.Warn("sync: download cut short", "snapshot", ref.String(), "err", err)
	}
	// Part of it is sent: cut the connection, so the browser reports a
	// failed download, not a short file.
	panic(http.ErrAbortHandler)
}

// download writes a download's body, sending the headers with the first
// byte: an error before it can still be answered as one.
type download struct {
	w       http.ResponseWriter
	r       *http.Request
	rc      *http.ResponseController
	header  map[string]string
	begun   bool
	checked time.Time
}

func (d *download) begin() {
	if d.begun {
		return
	}
	d.begun = true
	for k, v := range d.header {
		d.w.Header().Set(k, v)
	}
	d.w.WriteHeader(http.StatusOK)
}

func (d *download) Write(b []byte) (int, error) {
	now := time.Now()
	if now.Sub(d.checked) >= downloadCheck {
		if !api.StillAuthorized(d.r.Context()) {
			return 0, errSignedOut
		}
		d.checked = now
	}
	d.begin()
	d.rc.SetWriteDeadline(now.Add(downloadWrite)) // ErrNotSupported: nothing to bound
	return d.w.Write(b)
}

// attachment is the Content-Disposition for a file called name. The name
// comes from a backup: separators, control characters and the marks that
// reorder text (they hide an extension) are replaced.
func attachment(name string) string {
	name = strings.Map(func(r rune) rune {
		if r == '/' || r == '\\' || r == unicode.ReplacementChar || unicode.IsControl(r) || unicode.Is(unicode.Cf, r) ||
			r == '\u2028' || r == '\u2029' {
			return '_'
		}
		return r
	}, name)
	if v := mime.FormatMediaType("attachment", map[string]string{"filename": name}); v != "" {
		return v
	}
	return "attachment"
}
