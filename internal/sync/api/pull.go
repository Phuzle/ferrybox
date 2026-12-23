package api

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"

	"github.com/Phuzle/ferrybox/internal/sync/store"
)

// PullPhaseHeader says what a pull's client is doing: draining the outbox
// (committing snapshots failed pushes left, of any job), or the backup the
// run is for (PullPhaseBackup: its own job only).
const (
	PullPhaseHeader = "Ferrybox-Pull"
	PullPhaseBackup = "backup"
)

// pullBlock is the least a stored thing is counted as: a file takes a disk
// block and a database row whatever its size, so a server cannot get past
// the limits with a flood of tiny blobs.
const pullBlock = 4096

// Pull is what one pull may do (protocol.md, section 7.13). The daemon
// started its client itself, so the connection stands for the app and there
// is no token: it may ask which blobs are missing, upload blobs and commit
// snapshots as Tenant, and nothing else. It cannot read or list backups.
type Pull struct {
	Tenant, Job string
	// MaxBytes is the most the run may store; 0 means no limit.
	MaxBytes int64
	// MinFree is how much the disk must keep free; Free says how much is.
	MinFree int64
	Free    func() (int64, error)

	// OnCommit hears of each commit: own is the run's own backup, else it
	// is a drained one.
	OnCommit func(job, tag string, receipt []byte, own bool)
	// OnReport hears the client's report (JSON, at most JSONMaxBytes).
	OnReport func(PullReport)
	// OnStored hears how much the run has stored so far.
	OnStored func(total int64)
	// OnRefused hears of requests outside what the pull may do.
	OnRefused func(what string)
	// OnStop hears once that a limit ended the run (see Stopped).
	OnStop func()

	mu       sync.Mutex
	stored   int64 // counted against MaxBytes, uploads in flight included
	inFlight int64
	stopped  error
}

// PullReport is what the client says about its run. The server wrote it, so
// none of it is to be trusted: it is shown, never acted on.
type PullReport struct {
	Error        string        `json:"error"`
	Code         string        `json:"code"`
	Files        int64         `json:"files"`
	Bytes        int64         `json:"bytes"`
	FilesRead    int64         `json:"filesRead"`
	FilesReused  int64         `json:"filesReused"`
	BytesRead    int64         `json:"bytesRead"`
	Drained      int64         `json:"drained"`
	NotDrained   int64         `json:"notDrained"`
	WarningCount int64         `json:"warningCount"`
	Runtime      string        `json:"runtime"`
	Sources      []PullChecked `json:"sources"`
}

// PullChecked is one source as a check found it.
type PullChecked struct {
	Name   string `json:"name"`
	OK     bool   `json:"ok"`
	Detail string `json:"detail"`
}

// PullLimitError says which limit stopped a pull.
type PullLimitError struct {
	// Disk: the disk is too full; else the run stored too much.
	Disk    bool
	Message string
}

func (e *PullLimitError) Error() string { return e.Message }

// PullHandler serves the push API to p's client, and to nobody else: give it
// the pipe of the process the daemon started. It is an error before Start.
func (s *Service) PullHandler(p *Pull) (http.Handler, error) {
	s.mu.Lock()
	h := s.handler
	s.mu.Unlock()
	if h == nil {
		return nil, errNotRunning
	}
	return h.ForPull(p), nil
}

// ForPull is h for one pull. Uploads count against the same caps as pushes.
func (h *Handler) ForPull(p *Pull) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { h.serve(w, r, p) })
}

func (h *Handler) routePull(q *request, rest string) error {
	p, r := q.pull, q.r
	refuse := func() error {
		if p.OnRefused != nil {
			p.OnRefused(r.Method + " " + r.URL.Path)
		}
		return newErr(http.StatusForbidden, "DENIED", "a pull may only back up its own app")
	}
	if rest == "pull/report" {
		if r.Method != http.MethodPost {
			return methodNotAllowed(q, "POST")
		}
		var rep PullReport
		if err := readJSON(q, &rep); err != nil {
			return err
		}
		if p.OnReport != nil {
			p.OnReport(rep)
		}
		q.bytes(http.StatusOK, "application/json", []byte("{}"))
		return nil
	}
	seg := strings.Split(rest, "/")
	if seg[0] != p.Tenant {
		return refuse()
	}
	if disabled, err := h.st.TenantDisabled(r.Context(), p.Tenant); errors.Is(err, store.ErrTenantUnknown) {
		return newErr(http.StatusForbidden, "DENIED", "app %s was removed", p.Tenant)
	} else if err != nil {
		return err
	} else if disabled {
		return newErr(http.StatusForbidden, "DENIED", "app %s is disabled", p.Tenant)
	}
	q.tenant = p.Tenant
	switch {
	case len(seg) == 3 && seg[1] == "blobs" && seg[2] == "missing" && r.Method == http.MethodPost:
		return h.missing(q)
	case len(seg) == 3 && seg[1] == "blobs" && r.Method == http.MethodPut:
		done, err := p.reserve(r.ContentLength)
		if err != nil {
			return err
		}
		defer func() { done(q.status == http.StatusCreated) }()
		return h.putBlob(q, seg[2])
	case len(seg) == 5 && seg[1] == "jobs" && seg[3] == "snapshots" && r.Method == http.MethodPut:
		if r.Header.Get(PullPhaseHeader) == PullPhaseBackup && seg[2] != p.Job {
			return refuse()
		}
		done, err := p.reserve(0)
		if err != nil {
			return err
		}
		defer func() { done(q.status == http.StatusCreated) }()
		return h.commit(q, seg[2], seg[4])
	}
	return refuse()
}

// reserve counts n bytes about to be stored, or refuses them and stops the
// run. done says whether they were stored.
func (p *Pull) reserve(n int64) (done func(stored bool), err error) {
	n = max(n, 0)
	n = (n/pullBlock + 1) * pullBlock
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.stopped == nil {
		p.stopped = p.over(n)
		if p.stopped != nil && p.OnStop != nil {
			go p.OnStop()
		}
	}
	if p.stopped != nil {
		return nil, newErr(http.StatusForbidden, "PULL_STOPPED", "%v", p.stopped)
	}
	p.stored += n
	p.inFlight += n
	return func(stored bool) {
		p.mu.Lock()
		p.inFlight -= n
		if !stored {
			p.stored -= n
		}
		total := p.stored - p.inFlight
		p.mu.Unlock()
		if stored && p.OnStored != nil {
			p.OnStored(total)
		}
	}, nil
}

// over says why n more bytes are too much, or nil. p.mu is held.
func (p *Pull) over(n int64) error {
	if p.MaxBytes > 0 && p.stored+n > p.MaxBytes {
		return &PullLimitError{Message: fmt.Sprintf("this backup would store more than its limit of %s in one run; raise the job's size limit if that is right", sizeText(p.MaxBytes))}
	}
	if p.Free == nil {
		return nil
	}
	free, err := p.Free()
	if err != nil {
		return &PullLimitError{Disk: true, Message: fmt.Sprintf("cannot tell how much disk space is free: %v", err)}
	}
	if free-p.inFlight-n < p.MinFree {
		return &PullLimitError{Disk: true, Message: fmt.Sprintf("the disk has %s free; ferrybox stops a pull that would leave less than %s", sizeText(free), sizeText(p.MinFree))}
	}
	return nil
}

func (p *Pull) committed(job, tag string, receipt []byte, own bool) {
	if p.OnCommit != nil {
		p.OnCommit(job, tag, receipt, own)
	}
}

// Stopped is the *PullLimitError that ended the run, or nil.
func (p *Pull) Stopped() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.stopped
}

func sizeText(n int64) string {
	switch {
	case n >= 1<<30:
		return fmt.Sprintf("%.1f GiB", float64(n)/(1<<30))
	case n >= 1<<20:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d bytes", n)
}
