package selfupdate

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
)

// How far an upgrade is. ferrybox downloads the archive itself and counts
// what arrives. When brew downloads it instead, brew prints nothing while it
// downloads (its own progress needs a terminal), so the size of the file it
// downloads into is read: Homebrew keeps it in its cache as <SHA-256 of the
// address>, ".incomplete" until it is whole.

const (
	// progressEvery is how often the download's size is read.
	progressEvery = time.Second
	// rateOver is the time the speed is measured over.
	rateOver = 15 * time.Second
)

type sample struct {
	at   time.Time
	size int64
}

// progress is the running job's; the Updater's mutex guards it.
type progress struct {
	step    string
	since   time.Time
	archive Asset
	cache   string // brew --cache, once known
	formula string // the formula's file in the tap, once known
	known   bool   // the formula downloads archive, so all of it can be seen
	own     bool   // ferrybox downloads it (Download), not brew
	note    string // how it is downloaded, when not the usual way
	done    int64
	moved   time.Time // when done last grew
	samples []sample
}

func newProgress(now time.Time, archive Asset) *progress {
	return &progress{step: api.UpdateStepFormula, since: now, archive: archive}
}

func (p *progress) start(step string, now time.Time) {
	if step != p.step {
		p.step, p.since = step, now
	}
}

// formulaArchive: the formula downloads a.
func (p *progress) formulaArchive(a FormulaArchive) {
	size := p.archive.Size
	if p.archive.URL != a.URL {
		size = 0
	}
	p.archive = Asset{Name: a.Name, URL: a.URL, Size: size}
	p.known = true
}

// downloaded is how far ferrybox's own download is.
func (p *progress) downloaded(now time.Time, done, total int64) {
	p.own = true
	if total > 0 {
		p.archive.Size = total
	}
	p.grew(now, done)
}

// byBrew: brew downloads it, as said.
func (p *progress) byBrew(reason string) {
	p.own, p.done, p.moved, p.samples = false, 0, time.Time{}, nil
	p.note = "Homebrew downloads it: " + reason
}

func (p *progress) grew(now time.Time, done int64) {
	if done != p.done || p.moved.IsZero() && done > 0 {
		p.done, p.moved = done, now
	}
	p.samples = append(p.samples, sample{now, p.done})
	for len(p.samples) > 2 && now.Sub(p.samples[0].at) > rateOver {
		p.samples = p.samples[1:]
	}
}

// sample reads how much brew has downloaded, and whether the whole file is
// there.
func (p *progress) sample(now time.Time) {
	if p.step != api.UpdateStepDownload || p.cache == "" || p.archive.URL == "" {
		return
	}
	if p.own && (p.archive.Size == 0 || p.done < p.archive.Size) {
		return // ferrybox's download reports itself
	}
	if !p.known && p.formula != "" {
		b, _ := os.ReadFile(p.formula)
		p.known = strings.Contains(string(b), `"`+p.archive.URL+`"`)
	}
	sum := sha256.Sum256([]byte(p.archive.URL))
	base := filepath.Join(p.cache, "downloads", hex.EncodeToString(sum[:]))
	if files, _ := filepath.Glob(base + "--*"); len(files) > 0 {
		whole := false
		for _, f := range files {
			whole = whole || !strings.HasSuffix(f, ".incomplete")
		}
		if whole {
			p.done = p.archive.Size
			p.start(api.UpdateStepInstall, now)
			return
		}
	}
	files, _ := filepath.Glob(base + "*.incomplete")
	if len(files) == 0 {
		return
	}
	fi, err := os.Stat(files[0])
	if err != nil {
		return // it was just renamed
	}
	if p.moved.IsZero() {
		p.done, p.moved = fi.Size(), now
	}
	p.grew(now, fi.Size())
}

// cancellable: brew has not begun to replace files. Where the download
// cannot be seen, it may have, so then only the first step can be stopped.
func (p *progress) cancellable() bool {
	switch p.step {
	case api.UpdateStepFormula:
		return true
	case api.UpdateStepDownload:
		return p.own || p.known || !p.moved.IsZero()
	}
	return false
}

func (p *progress) report(now time.Time) api.UpdateProgress {
	r := api.UpdateProgress{Step: p.step, Since: p.since.UTC(), Cancellable: p.cancellable()}
	if p.step != api.UpdateStepDownload {
		return r
	}
	r.Note = p.note
	r.Connecting = p.done == 0
	if !p.known && !p.own && p.moved.IsZero() {
		return r
	}
	r.Done = p.done
	if p.archive.Size >= p.done {
		r.Total = p.archive.Size
	}
	if n := len(p.samples); n > 1 {
		a, b := p.samples[0], p.samples[n-1]
		if s := b.at.Sub(a.at).Seconds(); s > 0 && b.size > a.size {
			r.Rate = int64(float64(b.size-a.size) / s)
		}
	}
	// A connection that is never made brings nothing either.
	last := p.moved
	if last.IsZero() {
		last = p.since
	}
	r.IdleSeconds = max(0, int64(now.Sub(last).Seconds()))
	return r
}

// follow samples the download until the job ends.
func (u *Updater) follow(ctx context.Context, brew string) {
	env := BrewEnv(os.Environ(), brew)
	cache, err := brewPath(ctx, u.RunBrew, brew, env, "--cache")
	if err != nil {
		if ctx.Err() == nil {
			u.log.Debug("no download progress", "err", err)
		}
		return
	}
	formula := ""
	if tap, err := brewPath(ctx, u.RunBrew, brew, env, "--repository", Tap); err == nil {
		formula = filepath.Join(tap, "Formula", "ferrybox.rb")
	}
	u.mu.Lock()
	p := u.progress
	p.cache, p.formula = cache, formula
	u.mu.Unlock()
	t := time.NewTicker(progressEvery)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			u.mu.Lock()
			p.sample(u.now())
			u.mu.Unlock()
		}
	}
}

// StallAfter is how long a download brings nothing before it is said so.
const StallAfter = 20

// ProgressText is p in words: "Downloading 2.4 of 9.2 MB (26%), 41 KB/s,
// about 3 min left".
func ProgressText(p api.UpdateProgress) string {
	switch p.Step {
	case api.UpdateStepFormula:
		return "Getting the newest formula"
	case api.UpdateStepInstall:
		return "Installing"
	}
	if p.Connecting {
		if p.IdleSeconds >= StallAfter {
			return "Connecting to GitHub, no answer for " + span(p.IdleSeconds)
		}
		return "Connecting to GitHub"
	}
	if p.Done == 0 && p.Total == 0 {
		return "Downloading"
	}
	const mb = 1 << 20
	if p.Total == 0 {
		return fmt.Sprintf("Downloading, %.1f MB so far", float64(p.Done)/mb)
	}
	s := fmt.Sprintf("Downloading %.1f of %.1f MB (%d%%)", float64(p.Done)/mb, float64(p.Total)/mb, p.Done*100/p.Total)
	if p.IdleSeconds >= StallAfter {
		return s + fmt.Sprintf(", nothing has arrived for %s", span(p.IdleSeconds))
	}
	if p.Rate > 0 {
		s += ", " + rateText(p.Rate)
		if left := (p.Total - p.Done) / p.Rate; left > 0 {
			s += ", about " + span(left) + " left"
		}
	}
	return s
}

func rateText(n int64) string {
	if n >= 1<<20 {
		return fmt.Sprintf("%.1f MB/s", float64(n)/(1<<20))
	}
	return fmt.Sprintf("%d KB/s", max(1, n>>10))
}

// span is seconds as "40 s" or "3 min" (rounded up).
func span(s int64) string {
	if s < 60 {
		return fmt.Sprintf("%d s", s)
	}
	return fmt.Sprintf("%d min", (s+59)/60)
}
