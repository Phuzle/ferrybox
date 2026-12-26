package docker

import (
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"
)

// cleanItem is a CleanupItem and what is needed to see, right before it goes,
// that it is still the one that was shown.
type cleanItem struct {
	CleanupItem
	ref   string   // what Docker calls it
	stamp string   // differs once it was used or changed
	names []string // of an image: its tags
	known []string // of an image: every way a container can name it
	// volume is a volume's whole name.
	volume string
}

// cleanRead is what Docker keeps, as of one moment.
type cleanRead struct {
	cl    *Client
	at    time.Time
	items []cleanItem
	// there has the stamp of every container, image and volume, used or not.
	there map[string]string
	// shared is the size of all images and of the build cache together. What
	// comes free of them can only be told by comparing it: they share layers.
	shared int64
}

func (r *cleanRead) find(id string) *cleanItem {
	for i := range r.items {
		if r.items[i].ID == id {
			return &r.items[i]
		}
	}
	return nil
}

// cleanReading is a reading that goes on.
type cleanReading struct {
	done chan struct{}
	r    *cleanRead
	err  error
}

// How a reading may be had.
type readHow int

const (
	readKept  readHow = iota // one that is not old
	readFresh                // a new one, or one that goes on already
	readNew                  // one that begins now
)

// read is what Docker keeps. Only one reading goes on at a time; who asks
// meanwhile waits for it. It goes on when whoever asked goes away, so that it
// is there when they are back.
func (x *Cleanup) read(ctx context.Context, how readHow) (*cleanRead, error) {
	for {
		cl, err := x.Control.client()
		if err != nil {
			return nil, err
		}
		x.mu.Lock()
		if l := x.last; how == readKept && l != nil && l.cl == cl && x.Control.Now().Sub(l.at) < cleanupKeep {
			x.mu.Unlock()
			return l, nil
		}
		g, joined := x.reading, x.reading != nil
		if g == nil {
			if x.stopped {
				x.mu.Unlock()
				return nil, errStopping()
			}
			g = &cleanReading{done: make(chan struct{})}
			x.reading = g
			x.wg.Go(func() {
				ctx, cancel := context.WithTimeout(x.ctx, cleanupLimit)
				defer cancel()
				g.r, g.err = x.gather(ctx, cl)
				x.mu.Lock()
				x.reading = nil
				if g.err == nil {
					x.last = g.r
				}
				x.mu.Unlock()
				close(g.done)
			})
		}
		x.mu.Unlock()
		select {
		case <-g.done:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		if !joined || how != readNew {
			return g.r, g.err
		}
	}
}

func errStopping() *ctlError {
	return ctlRefuse(http.StatusServiceUnavailable, "stopping", "ferrybox is stopping.")
}

// dfAnswer is Docker's GET /system/df. Newer ones have more fields, but only
// when they are asked with a newer version of the API.
type dfAnswer struct {
	LayersSize int64
	Images     []struct {
		ID                    string `json:"Id"`
		RepoTags, RepoDigests []string
		Labels                map[string]string
		Created               int64
		Size, SharedSize      int64 // -1: not known
		Containers            int64
	}
	Containers []cleanBox
	Volumes    []struct {
		Name, Driver, CreatedAt string
		Labels                  map[string]string
		UsageData               *struct{ Size, RefCount int64 }
	}
	BuildCache []struct {
		Type          string
		InUse, Shared bool
		Size          int64
		CreatedAt     time.Time
		LastUsedAt    *time.Time
	}
}

// cleanBox is a container in Docker's list, running or not.
type cleanBox struct {
	ID      string `json:"Id"`
	Names   []string
	Image   string
	ImageID string
	State   string
	Created int64
	SizeRw  int64
	Labels  map[string]string
	Mounts  []struct{ Type, Name, Source string }
}

func (b *cleanBox) name() string {
	if len(b.Names) == 0 {
		return shortID(b.ID)
	}
	return strings.TrimPrefix(b.Names[0], "/")
}

func (b *cleanBox) hasVolume(name string) bool {
	return slices.ContainsFunc(b.Mounts, func(m struct{ Type, Name, Source string }) bool { return m.Type == "volume" && m.Name == name })
}

// hasImage says whether it was made from the image that is known by these
// names, or has it mounted. A stopped container needs its image too.
func (b *cleanBox) hasImage(known []string) bool {
	return slices.Contains(known, b.ImageID) || slices.Contains(known, withTag(b.Image)) ||
		slices.ContainsFunc(b.Mounts, func(m struct{ Type, Name, Source string }) bool {
			return m.Type == "image" && (slices.Contains(known, withTag(m.Name)) || slices.Contains(known, withTag(m.Source)))
		})
}

// withTag is an image's name as the list of images has it: "docker run
// postgres" makes a container from "postgres", which is postgres:latest.
func withTag(name string) string {
	if name == "" || strings.HasPrefix(name, "sha256:") || strings.Contains(name, "@") || strings.LastIndexByte(name, ':') > strings.LastIndexByte(name, '/') {
		return name
	}
	return name + ":latest"
}

func shortID(id string) string {
	id = strings.TrimPrefix(id, "sha256:")
	return id[:min(12, len(id))]
}

const (
	labelAnonymous = "com.docker.volume.anonymous"
	labelSource    = "org.opencontainers.image.source"
	ownSource      = "https://github.com/phuzle/ferrybox"
	keptOwn        = "Part of ferrybox"
	keptProtected  = "Protected"
	keptByRule     = "A rule starts it again"
	// justMade is how long a container that never ran is left alone: whoever
	// made it may be about to start it.
	justMade = 10 * time.Minute
)

// isOwn says whether an image, or a container made from it, is ferrybox's.
func isOwn(labels map[string]string) bool {
	return strings.EqualFold(strings.TrimSuffix(labels[labelSource], ".git"), ownSource)
}

// gather asks Docker what it keeps, which can take long, and picks out what
// nothing uses. When it is not sure that nothing does, it leaves it out.
func (x *Cleanup) gather(ctx context.Context, cl *Client) (*cleanRead, error) {
	r := &cleanRead{cl: cl, at: x.Control.Now(), there: map[string]string{}}
	var d dfAnswer
	if err := cl.Get(ctx, "/system/df", nil, &d); err != nil {
		return nil, err
	}
	var info struct{ DriverStatus [][2]string }
	if err := cl.Get(ctx, "/info", nil, &info); err != nil {
		return nil, err
	}
	r.shared = sharedSize(&d, slices.ContainsFunc(info.DriverStatus, func(s [2]string) bool { return s[0] == "driver-type" && strings.Contains(s[1], "snapshotter") }))
	if err := x.readContainers(ctx, cl, r, &d); err != nil {
		return nil, err
	}
	x.readImages(r, &d)
	x.readVolumes(r, &d)
	r.readCache(&d)
	slices.SortStableFunc(r.items, func(a, b cleanItem) int { // the biggest first, and the kept ones last
		if (a.Kept == "") != (b.Kept == "") {
			return map[bool]int{true: -1, false: 1}[a.Kept == ""]
		}
		return cmp.Or(cmp.Compare(b.Size, a.Size), strings.Compare(a.Name, b.Name))
	})
	return r, nil
}

// sharedSize is what all images and the build cache take. With containerd's
// store Docker counts every layer there is in LayersSize: those of the build
// cache too, and what containers wrote. Else only those of images.
func sharedSize(d *dfAnswer, all bool) int64 {
	n := d.LayersSize
	if all {
		for _, b := range d.Containers {
			n -= b.SizeRw
		}
		return n
	}
	for _, c := range d.BuildCache {
		if !c.Shared {
			n += c.Size
		}
	}
	return n
}

func (x *Cleanup) readContainers(ctx context.Context, cl *Client, r *cleanRead, d *dfAnswer) error {
	// The list does not say when one ended.
	found := make([]*cleanItem, len(d.Containers))
	errs := make([]error, len(d.Containers))
	var wg sync.WaitGroup
	few := make(chan struct{}, 4)
	for i := range d.Containers {
		b := &d.Containers[i]
		r.there["container:"+b.ID] = ""
		if b.State != "exited" && b.State != "created" && b.State != "dead" {
			continue
		}
		few <- struct{}{}
		wg.Go(func() {
			defer func() { <-few }()
			in, err := ctlInspect(ctx, cl, b.ID)
			if err != nil {
				if !IsNotFound(err) {
					errs[i] = err
				}
				return
			}
			made := time.Unix(b.Created, 0).UTC()
			if in.state() != StateStopped || !in.started() && r.at.Sub(made) < justMade {
				return
			}
			it := &cleanItem{ref: b.ID, stamp: boxStamp(in), CleanupItem: CleanupItem{ID: "container:" + b.ID, Group: CleanContainers, Name: in.name(),
				Note: "From " + x.Control.words(b.Image), Project: x.Control.words(b.Labels[labelProject]), Size: max(0, b.SizeRw), Made: &made, Final: true}}
			if at := dockerTime(in.State.FinishedAt); in.started() && !at.IsZero() {
				it.Used = &at
			}
			if !in.started() {
				it.Note += ", never started"
			}
			switch {
			case isOwn(b.Labels):
				it.Kept = keptOwn
			case x.StartsAgain != nil && x.StartsAgain(b.ID):
				it.Kept = keptByRule
			case x.Engine != nil && x.Engine.keeps(in.name(), b.Image, b.Labels):
				it.Kept = keptProtected
			}
			found[i] = it
		})
	}
	wg.Wait()
	if err := errors.Join(errs...); err != nil {
		return err
	}
	for _, it := range found {
		if it != nil {
			r.items = append(r.items, *it)
		}
	}
	return nil
}

// boxStamp changes when a container runs again.
func boxStamp(b *ctlBox) string {
	return fmt.Sprintf("%q %q %q", b.Name, b.State.StartedAt, b.State.FinishedAt)
}

func (x *Cleanup) readImages(r *cleanRead, d *dfAnswer) {
	for _, m := range d.Images {
		tags := named(m.RepoTags)
		digests := named(m.RepoDigests)
		it := cleanItem{ref: m.ID, names: tags, stamp: imageStamp(m.RepoTags), known: append(append([]string{m.ID, strings.TrimPrefix(m.ID, "sha256:")}, tags...), digests...)}
		r.there["image:"+m.ID] = it.stamp
		if m.ID == "" || m.Containers > 0 || slices.ContainsFunc(d.Containers, func(b cleanBox) bool { return b.hasImage(it.known) }) {
			continue
		}
		it.CleanupItem = CleanupItem{ID: "image:" + m.ID, Group: CleanImages, Name: shortID(m.ID), Size: m.Size - m.SharedSize, About: true, Shared: m.SharedSize}
		if m.Size < 0 || m.SharedSize < 0 {
			it.Size, it.Shared, it.Unknown = 0, 0, true
		}
		it.Size = max(0, it.Size)
		switch {
		case len(tags) > 0:
			it.Name = tags[0]
			if len(tags) > 1 {
				it.Note = "Also named " + strings.Join(tags[1:], ", ")
			}
		case len(digests) > 0:
			repo, digest, _ := strings.Cut(digests[0], "@")
			it.Name, it.Note = repo+"@"+shortID(digest), "Without a tag"
		default:
			it.Note = "Without a name: left by a build, or replaced by a newer one"
		}
		it.Name, it.Note = x.Control.words(it.Name), x.Control.words(it.Note)
		if m.Created > 0 {
			made := time.Unix(m.Created, 0).UTC()
			it.Made = &made
		}
		if isOwn(m.Labels) {
			it.Kept = keptOwn
		}
		r.items = append(r.items, it)
	}
}

// named leaves out what only stands for a name that is not there.
func named(names []string) []string {
	out := []string{}
	for _, n := range names {
		if n != "" && !strings.Contains(n, "<none>") {
			out = append(out, n)
		}
	}
	slices.Sort(out)
	return out
}

// imageStamp changes when an image gets or loses a name.
func imageStamp(tags []string) string { return fmt.Sprintf("%q", named(tags)) }

var hexName = regexp.MustCompile(`^[0-9a-f]{64}$`)

func (x *Cleanup) readVolumes(r *cleanRead, d *dfAnswer) {
	for _, v := range d.Volumes {
		id := "volume:" + v.Name
		size, unknown := int64(0), true
		if v.UsageData != nil && v.UsageData.Size >= 0 {
			size, unknown = v.UsageData.Size, false
		}
		r.there[id] = v.CreatedAt
		// Without a count, or with a driver that is not on this machine, it
		// is not known who uses it.
		if v.Name == "" || v.UsageData == nil || v.UsageData.RefCount != 0 || v.Driver != "local" ||
			slices.ContainsFunc(d.Containers, func(b cleanBox) bool { return b.hasVolume(v.Name) }) {
			continue
		}
		it := cleanItem{ref: v.Name, volume: v.Name, stamp: fmt.Sprintf("%q %d", v.CreatedAt, size),
			CleanupItem: CleanupItem{ID: id, Group: CleanVolumes, Name: v.Name, Project: x.Control.words(v.Labels[labelProject]), Size: size, Unknown: unknown, Final: true}}
		if _, anonymous := v.Labels[labelAnonymous]; anonymous || hexName.MatchString(v.Name) {
			it.Name, it.Note = shortVolume(v.Name), "Without a name"
		}
		it.Probably = probably(v.Name)
		if at := dockerTime(v.CreatedAt); !at.IsZero() {
			it.Made = &at
		}
		r.items = append(r.items, it)
	}
}

func shortVolume(name string) string {
	if hexName.MatchString(name) {
		return shortID(name)
	}
	return name
}

// volumeHints are words in a volume's name that say what program it is for.
var volumeHints = []struct{ words, what string }{
	{"postgres postgresql pg pgdata pgsql", "a PostgreSQL database"},
	{"mysql", "a MySQL database"},
	{"mariadb", "a MariaDB database"},
	{"mongo mongodb", "a MongoDB database"},
	{"clickhouse", "a ClickHouse database"},
	{"influxdb", "an InfluxDB database"},
	{"redis", "data of Redis"},
	{"valkey", "data of Valkey"},
	{"elasticsearch", "data of Elasticsearch"},
	{"opensearch", "data of OpenSearch"},
	{"meilisearch", "data of Meilisearch"},
	{"rabbitmq", "messages of RabbitMQ"},
	{"kafka", "messages of Kafka"},
	{"minio", "files kept by MinIO"},
	{"grafana", "dashboards and settings of Grafana"},
	{"prometheus", "figures collected by Prometheus"},
	{"ferrybox", "keys, settings and backups of ferrybox"},
}

var notWord = regexp.MustCompile(`[^a-z0-9]+`)

// probably guesses what is in a volume from whole words of its name. A guess
// that is not a good one is worse than none.
func probably(volume string) string {
	low := strings.ToLower(volume)
	if hexName.MatchString(low) {
		return ""
	}
	words := map[string]bool{}
	for _, w := range notWord.Split(low, -1) {
		words[w] = true
		words[strings.TrimRight(w, "0123456789")] = true // postgres17
	}
	what := ""
	for _, h := range volumeHints {
		if slices.ContainsFunc(strings.Fields(h.words), func(w string) bool { return words[w] }) {
			if what != "" {
				return "" // two programs: neither is a good guess
			}
			what = h.what
		}
	}
	switch copies := words["backup"] || words["backups"]; {
	case copies && what != "":
		return "backups of " + what
	case copies:
		return "backups"
	}
	return what
}

// cacheKinds are the kinds of build cache, in words.
var cacheKinds = map[string][2]string{
	"regular":             {"Build steps", "What each step of a build made"},
	"source.local":        {"Copies of project folders", "What was sent to builds"},
	"source.git.checkout": {"Copies of Git repositories", "Downloaded for builds"},
	"exec.cachemount":     {"Folders that builds keep", "Such as downloaded packages"},
	"frontend":            {"Build tools", "They read Dockerfiles"},
	"internal":            {"Files of the builder itself", ""},
}

// readCache puts the build cache together by kind. What a build uses now, or
// an image has too, would not come free and is not counted.
func (r *cleanRead) readCache(d *dfAnswer) {
	by := map[string]*cleanItem{}
	for _, c := range d.BuildCache {
		if c.InUse || c.Shared || c.Size <= 0 || c.Type == "" {
			continue
		}
		it := by[c.Type]
		if it == nil {
			words, ok := cacheKinds[c.Type]
			if !ok {
				words = [2]string{"Other build cache", c.Type}
			}
			it = &cleanItem{ref: c.Type, CleanupItem: CleanupItem{ID: "cache:" + c.Type, Group: CleanCache, Name: words[0], Note: words[1], About: true}}
			by[c.Type] = it
		}
		it.Size += c.Size
		newest(&it.Used, c.LastUsedAt)
		newest(&it.Made, &c.CreatedAt)
	}
	for _, it := range by {
		r.items = append(r.items, *it)
	}
}

func newest(t **time.Time, at *time.Time) {
	if at != nil && at.Year() > 1 && (*t == nil || at.After(**t)) {
		utc := at.UTC()
		*t = &utc
	}
}

// pruneFilter lets Docker's prune take nothing but the build cache of one
// kind that no image has too.
func pruneFilter(kind string) string {
	b, _ := json.Marshal(map[string]map[string]bool{"type": {kind: true}, "private": {}})
	return string(b)
}

// allBoxes lists all containers now, which is quick: without their sizes.
func allBoxes(ctx context.Context, cl *Client) ([]cleanBox, error) {
	var list []cleanBox
	err := cl.Get(ctx, "/containers/json", url.Values{"all": {"1"}}, &list)
	return list, err
}
