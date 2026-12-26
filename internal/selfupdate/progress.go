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

// How far an upgrade is. brew prints nothing while it downloads (its own
// progress needs a terminal), so the size of the file it downloads into is
// read instead: Homebrew keeps it in its cache as <SHA-256 of the address>,
// ".incomplete" until it is whole.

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

// sample reads how much brew has downloaded.
func (p *progress) sample(now time.Time) {
	if p.step != api.UpdateStepDownload || p.cache == "" || p.archive.URL == "" {
		return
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
	if fi.Size() != p.done || p.moved.IsZero() {
		p.done, p.moved = fi.Size(), now
	}
	p.samples = append(p.samples, sample{now, p.done})
	for len(p.samples) > 2 && now.Sub(p.samples[0].at) > rateOver {
		p.samples = p.samples[1:]
	}
}

// cancellable: brew has not begun to replace files. Where the download
// cannot be seen, it may have, so then only the first step can be stopped.
func (p *progress) cancellable() bool {
	switch p.step {
	case api.UpdateStepFormula:
		return true
	case api.UpdateStepDownload:
		return p.known || !p.moved.IsZero()
	}
	return false
}

func (p *progress) report(now time.Time) api.UpdateProgress {
	r := api.UpdateProgress{Step: p.step, Since: p.since.UTC(), Cancellable: p.cancellable()}
	if p.step != api.UpdateStepDownload || !p.known && p.moved.IsZero() {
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
