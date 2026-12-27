package docker

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/activity"
	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/selfupdate"
)

const mb = int64(1 << 20)

// The things of cleanFake.
var (
	oldID   = strings.Repeat("1", 64)
	upID    = strings.Repeat("2", 64)
	guardID = strings.Repeat("3", 64)
	selfID  = strings.Repeat("4", 64)
	newID   = strings.Repeat("5", 64)
	hexVol  = strings.Repeat("ab", 32)
)

func imgID(c string) string { return "sha256:" + strings.Repeat(c, 64) }

type (
	fakeCleanImage struct {
		tags, digests []string
		size, shared  int64
		labels        map[string]string
	}
	fakeCleanVolume struct {
		made, driver string
		size         int64
		labels       map[string]string
	}
	fakeCleanCache struct {
		kind          string
		size          int64
		inUse, shared bool
		used          string
	}
	fakeCleanBox struct {
		name, image, imageID, state string
		created                     int64
		started, finished           string
		wrote                       int64
		volumes                     []string
		labels                      map[string]string
	}
)

// cleanFake is a Docker that takes a removal only for what the test allows.
type cleanFake struct {
	t        *testing.T
	mu       sync.Mutex
	images   map[string]*fakeCleanImage
	volumes  map[string]*fakeCleanVolume
	boxes    map[string]*fakeCleanBox
	cache    []fakeCleanCache
	layers   int64
	contents bool // containerd's store
	may      map[string]bool
	asks     []string
	dfs, dfNow,
	dfMost int
	before func(key string) // called without the lock, before an answer
	refuse map[string]int   // a removal, and how it is refused
}

func newCleanFake(t *testing.T) *cleanFake {
	const src = "https://github.com/Phuzle/ferrybox"
	return &cleanFake{t: t, may: map[string]bool{}, refuse: map[string]int{}, layers: 5000 * mb,
		images: map[string]*fakeCleanImage{
			imgID("a"): {tags: []string{"web:2"}, size: 900 * mb, shared: 300 * mb}, // up runs it
			imgID("b"): {tags: []string{"web:1"}, size: 800 * mb, shared: 300 * mb},
			imgID("c"): {tags: []string{"job:1", "registry.test/team/job:1"}, size: 200 * mb},
			imgID("d"): {tags: []string{"db:16"}, size: 400 * mb}, // old, which is stopped, was made from it
			imgID("e"): {tags: []string{"<none>:<none>"}, digests: []string{"<none>@<none>"}, size: 100 * mb, shared: 90 * mb},
			imgID("f"): {tags: []string{"ghcr.io/phuzle/ferrybox:1"}, size: 50 * mb, labels: map[string]string{labelSource: src}},
		},
		volumes: map[string]*fakeCleanVolume{
			"shop_pgdata":  {made: "2026-01-02T03:04:05Z", size: 700 * mb, labels: map[string]string{labelProject: "shop"}},
			"live_pgdata":  {made: "2026-01-02T03:04:05Z", size: 700 * mb},
			"stopped_data": {made: "2026-01-02T03:04:05Z", size: 10 * mb},
			hexVol:         {made: "2026-02-02T03:04:05Z", size: 5 * mb, labels: map[string]string{labelAnonymous: ""}},
			"far":          {made: "2026-01-02T03:04:05Z", size: -1, driver: "nfs"},
		},
		boxes: map[string]*fakeCleanBox{
			upID:    {name: "up", image: "web:2", imageID: imgID("a"), state: "running", started: "2026-12-01T00:00:00Z", finished: never, wrote: 40 * mb, volumes: []string{"live_pgdata"}},
			oldID:   {name: "old", image: "db:16", imageID: imgID("d"), state: "exited", started: "2026-11-01T00:00:00Z", finished: "2026-11-02T00:00:00Z", wrote: 30 * mb, volumes: []string{"stopped_data"}},
			guardID: {name: "guard", image: "web:2", imageID: imgID("a"), state: "exited", started: "2026-11-01T00:00:00Z", finished: "2026-11-03T00:00:00Z", wrote: mb},
			selfID:  {name: "box", image: "gone:1", imageID: imgID("9"), state: "exited", started: "2026-11-01T00:00:00Z", finished: "2026-11-03T00:00:00Z", wrote: 2 * mb, labels: map[string]string{labelSource: src}},
		},
		cache: []fakeCleanCache{{"regular", 300 * mb, false, false, "2026-12-20T00:00:00Z"}, {"regular", 100 * mb, false, false, "2026-12-10T00:00:00Z"}, {"regular", 999 * mb, false, true, ""},
			{"regular", 50 * mb, true, false, ""}, {"exec.cachemount", 200 * mb, false, false, ""}},
	}
}

func (f *cleanFake) usedBy(vol string) int {
	n := 0
	for _, b := range f.boxes {
		if slices.Contains(b.volumes, vol) {
			n++
		}
	}
	return n
}

func (f *cleanFake) list() []map[string]any {
	out := []map[string]any{}
	for id, b := range f.boxes {
		mounts := []map[string]any{}
		for _, v := range b.volumes {
			mounts = append(mounts, map[string]any{"Type": "volume", "Name": v})
		}
		created := b.created
		if created == 0 {
			created = 1_790_000_000
		}
		out = append(out, map[string]any{"Id": id, "Names": []string{"/" + b.name}, "Image": b.image, "ImageID": b.imageID, "State": b.state, "Created": created, "SizeRw": b.wrote, "Labels": b.labels, "Mounts": mounts})
	}
	return out
}

func (f *cleanFake) df() map[string]any {
	images, volumes, cache := []map[string]any{}, []map[string]any{}, []map[string]any{}
	for id, m := range f.images {
		// Docker's own count leaves out what is stopped here, to see that
		// ferrybox looks itself.
		images = append(images, map[string]any{"Id": id, "RepoTags": m.tags, "RepoDigests": m.digests, "Labels": m.labels, "Created": 1_780_000_000, "Size": m.size, "SharedSize": m.shared, "Containers": 0})
	}
	for name, v := range f.volumes {
		volumes = append(volumes, map[string]any{"Name": name, "Driver": map[bool]string{true: "local", false: v.driver}[v.driver == ""], "CreatedAt": v.made, "Labels": v.labels, "UsageData": map[string]any{"Size": v.size, "RefCount": f.usedBy(name)}})
	}
	for i, c := range f.cache {
		r := map[string]any{"ID": fmt.Sprint(i), "Type": c.kind, "Size": c.size, "InUse": c.inUse, "Shared": c.shared, "CreatedAt": "2026-12-01T00:00:00Z", "LastUsedAt": nil}
		if c.used != "" {
			r["LastUsedAt"] = c.used
		}
		cache = append(cache, r)
	}
	layers := f.layers
	if f.contents { // what containers wrote is in it, and the build cache
		for _, b := range f.boxes {
			layers += b.wrote
		}
		for _, c := range f.cache {
			layers += c.size
		}
	}
	return map[string]any{"LayersSize": layers, "Images": images, "Volumes": volumes, "Containers": f.list(), "BuildCache": cache}
}

func (f *cleanFake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimPrefix(r.URL.Path, apiVersion)
	key := r.Method + " " + path
	f.mu.Lock()
	hook := f.before
	f.asks = append(f.asks, key)
	f.mu.Unlock()
	if hook != nil {
		hook(key)
	}
	if path == "/system/df" {
		f.mu.Lock()
		f.dfs++
		f.dfNow++
		f.dfMost = max(f.dfMost, f.dfNow)
		f.mu.Unlock()
		time.Sleep(5 * time.Millisecond)
		defer func() { f.mu.Lock(); f.dfNow--; f.mu.Unlock() }()
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	q := r.URL.Query()
	if r.Method != http.MethodGet {
		if !f.may[key] {
			f.t.Errorf("Docker was asked to %s", key)
			dockerNo(w, 500, "not allowed")
			return
		}
		if q.Get("force") == "1" || q.Get("force") == "true" || q.Get("v") == "1" {
			f.t.Errorf("by force: %s?%s", key, r.URL.RawQuery)
		}
		if code := f.refuse[key]; code != 0 {
			dockerNo(w, code, "no, says Docker")
			return
		}
	}
	switch part := strings.SplitN(strings.TrimPrefix(path, "/"), "/", 2); {
	case path == "/_ping" || r.URL.Path == "/_ping":
		io.WriteString(w, "OK")
	case path == "/system/df":
		json.NewEncoder(w).Encode(f.df())
	case path == "/info":
		status := [][2]string{{"Backing Filesystem", "extfs"}}
		if f.contents {
			status = [][2]string{{"driver-type", "io.containerd.snapshotter.v1"}}
		}
		json.NewEncoder(w).Encode(map[string]any{"DriverStatus": status})
	case path == "/containers/json":
		if q.Get("all") != "1" {
			f.t.Error("stopped containers were left out")
		}
		json.NewEncoder(w).Encode(f.list())
	case path == "/build/prune":
		var filter map[string]map[string]bool
		if err := json.Unmarshal([]byte(q.Get("filters")), &filter); err != nil || len(filter) != 2 || len(filter["type"]) != 1 || filter["private"] == nil {
			f.t.Errorf("the filters are %s", q.Get("filters"))
		}
		gone, size := []string{}, int64(0)
		f.cache = slices.DeleteFunc(f.cache, func(c fakeCleanCache) bool {
			hit := filter["type"][c.kind] && !c.inUse && !c.shared
			if hit {
				gone, size = append(gone, c.kind), size+c.size
			}
			return hit
		})
		json.NewEncoder(w).Encode(map[string]any{"CachesDeleted": gone, "SpaceReclaimed": size})
	case part[0] == "containers":
		id := strings.TrimSuffix(part[1], "/json")
		b := f.boxes[id]
		switch {
		case b == nil:
			dockerNo(w, 404, "No such container")
		case r.Method == http.MethodDelete && b.state == "running":
			dockerNo(w, 409, "it runs")
		case r.Method == http.MethodDelete:
			delete(f.boxes, id)
			w.WriteHeader(204)
		default:
			json.NewEncoder(w).Encode(map[string]any{"Id": id, "Name": "/" + b.name, "State": map[string]any{"Status": b.state, "StartedAt": b.started, "FinishedAt": b.finished}})
		}
	case part[0] == "volumes":
		v := f.volumes[part[1]]
		switch {
		case v == nil:
			dockerNo(w, 404, "no such volume")
		case r.Method == http.MethodDelete && f.usedBy(part[1]) > 0:
			dockerNo(w, 409, "volume is in use")
		case r.Method == http.MethodDelete:
			delete(f.volumes, part[1])
			w.WriteHeader(204)
		default:
			json.NewEncoder(w).Encode(map[string]any{"Name": part[1], "CreatedAt": v.made})
		}
	case part[0] == "images":
		ref := strings.TrimSuffix(part[1], "/json")
		id := ""
		for i, m := range f.images {
			if i == ref || slices.Contains(m.tags, ref) {
				id = i
			}
		}
		m := f.images[id]
		switch {
		case m == nil:
			dockerNo(w, 404, "No such image")
		case r.Method == http.MethodGet:
			json.NewEncoder(w).Encode(map[string]any{"Id": id, "RepoTags": m.tags})
		case q.Get("noprune") != "1":
			f.t.Error("the image's parents would go too")
		case id == ref && len(m.tags) > 1:
			dockerNo(w, 409, "image is referenced in multiple repositories (must be forced)")
		case id != ref && len(m.tags) > 1:
			m.tags = slices.DeleteFunc(m.tags, func(s string) bool { return s == ref })
			io.WriteString(w, `[{"Untagged":"x"}]`)
		default:
			delete(f.images, id)
			f.layers -= m.size - m.shared
			io.WriteString(w, `[{"Deleted":"x"}]`)
		}
	default:
		f.t.Errorf("%s was not expected", key)
		dockerNo(w, 500, "what?")
	}
}

// changes are the requests since the last call that change something.
func (f *cleanFake) changes() []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := []string{}
	for _, a := range f.asks {
		if !strings.HasPrefix(a, "GET ") {
			out = append(out, a)
		}
	}
	f.asks = nil
	return out
}

func (f *cleanFake) do(change func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	change()
}

// cleanRig is a Cleanup on a cleanFake.
type cleanRig struct {
	*ctlRig
	x    *Cleanup
	fake *cleanFake
	now  time.Time
}

func newCleanRig(t *testing.T) *cleanRig {
	g := &cleanRig{ctlRig: newCtlRig(t), fake: newCleanFake(t), now: time.Date(2026, 12, 26, 12, 0, 0, 0, time.UTC)}
	g.cl = fakeDocker(t, g.fake)
	g.Control.Now = func() time.Time { return g.now }
	eng := &Service{kept: map[string]bool{"guard": true}}
	g.x = &Cleanup{Engine: eng, Control: g.Control}
	stop, err := g.x.Start(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := stop(context.Background()); err != nil {
			t.Error(err)
		}
	})
	g.page, g.cli = api.NewHTTPHandler(ctlBackend{}, g.x.Routes()...), api.NewHandler(ctlBackend{}, g.x.Routes()...)
	return g
}

const cleanPath = "/v1/docker/cleanup"

func (g *cleanRig) question(h http.Handler, ids ...string) ConfirmCleanup {
	g.t.Helper()
	var c ConfirmCleanup
	g.ask(h, "POST", cleanPath, idsBody(ids), http.StatusConflict, &c)
	if c.Code != "confirm_needed" || c.Confirm == "" {
		g.t.Fatalf("no question: %+v", c)
	}
	return c
}

func idsBody(ids []string) string {
	b, _ := json.Marshal(CleanupRequest{IDs: ids})
	return string(b)
}

// free asks, confirms and waits for the end.
func (g *cleanRig) free(ids ...string) CleanupJob {
	g.t.Helper()
	c := g.question(g.page, ids...)
	var j CleanupJob
	g.ask(g.page, "POST", cleanPath+"?confirm="+c.Confirm, idsBody(ids), http.StatusAccepted, &j)
	return g.wait(j.ID)
}

func (g *cleanRig) wait(id string) CleanupJob {
	g.t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(2 * time.Millisecond) {
		var j CleanupJob
		g.ask(g.page, "GET", cleanPath+"/jobs/"+id, "", http.StatusOK, &j)
		if j.Ended != nil {
			g.x.wg.Wait() // the timeline is written right after that
			return j
		}
		if time.Now().After(deadline) {
			g.t.Fatalf("it does not end: %+v", j)
		}
	}
}

func outcomes(j CleanupJob) []string {
	out := []string{}
	for _, i := range j.Items {
		out = append(out, strings.TrimSuffix(i.Name+": "+i.State+" "+i.Why, " "))
	}
	return out
}

func TestCleanupList(t *testing.T) {
	g := newCleanRig(t)
	var l CleanupList
	g.ask(g.page, "GET", cleanPath, "", http.StatusOK, &l)
	got := []string{}
	for _, grp := range l.Groups {
		got = append(got, fmt.Sprintf("== %s %d %v", grp.ID, grp.Size/mb, grp.About))
		for _, i := range grp.Items {
			got = append(got, strings.Join(strings.Fields(fmt.Sprintf("%s %d %s %s %s %s", i.Name, i.Size/mb, i.Note, i.Project, i.Probably, i.Kept)), " "))
		}
	}
	// web:1 without what it shares with web:2, db:16 not at all as a stopped
	// container needs it, nor its volume.
	same(t, "the list", got, []string{
		"== cache 600 true",
		"Build steps 400 What each step of a build made",
		"Folders that builds keep 200 Such as downloaded packages",
		"== images 760 true",
		"web:1 500",
		"job:1 200 Also named registry.test/team/job:1",
		"eeeeeeeeeeee 10 Without a name: left by a build, or replaced by a newer one",
		"ghcr.io/phuzle/ferrybox:1 50 Part of ferrybox",
		"== containers 33 false",
		"old 30 From db:16",
		"box 2 From gone:1 Part of ferrybox",
		"guard 1 From web:2 Protected",
		"== volumes 705 false",
		"shop_pgdata 700 shop a PostgreSQL database",
		"abababababab 5 Without a name",
	})
	at := func(id string) CleanupItem {
		for _, grp := range l.Groups {
			for _, i := range grp.Items {
				if i.ID == id {
					return i
				}
			}
		}
		t.Fatalf("no %s", id)
		return CleanupItem{}
	}
	if i := at("cache:regular"); i.Used == nil || i.Used.Day() != 20 || i.Final {
		t.Errorf("the build cache: %+v", i)
	}
	if i := at("cache:exec.cachemount"); i.Used != nil || i.Made == nil {
		t.Errorf("used, though nobody knows: %+v", i)
	}
	if i := at("container:" + oldID); i.Used == nil || i.Used.Format("2006-01-02") != "2026-11-02" || !i.Final {
		t.Errorf("a container: %+v", i)
	}
	if i := at("image:" + imgID("b")); i.Used != nil || i.Made == nil || i.Shared != 300*mb {
		t.Errorf("an image: %+v", i)
	}
	if i := at("volume:shop_pgdata"); i.Used != nil || i.Made == nil || !i.Final {
		t.Errorf("a volume: %+v", i)
	}
	if c := g.fake.changes(); len(c) != 0 {
		t.Errorf("a look changed something: %v", c)
	}

	// The same answer for a while, then a new one, or when asked for it.
	count := func() int { g.fake.mu.Lock(); defer g.fake.mu.Unlock(); return g.fake.dfs }
	g.ask(g.cli, "GET", cleanPath, "", http.StatusOK, nil)
	if count() != 1 {
		t.Errorf("%d readings for two looks", count())
	}
	g.ask(g.page, "GET", cleanPath+"?fresh=1", "", http.StatusOK, nil)
	g.now = g.now.Add(cleanupKeep)
	g.ask(g.page, "GET", cleanPath, "", http.StatusOK, nil)
	if count() != 3 {
		t.Errorf("%d readings", count())
	}
	g.refused(g.page, "GET", cleanPath+"?fresh=yes", "", 400, "bad_request")

	// Many at once: one reading.
	var wg sync.WaitGroup
	for range 8 {
		wg.Go(func() { g.x.read(context.Background(), readFresh) })
	}
	wg.Wait()
	if g.fake.dfMost != 1 {
		t.Errorf("%d readings at once", g.fake.dfMost)
	}
}

func TestCleanupDoubt(t *testing.T) {
	g := newCleanRig(t)
	g.fake.do(func() {
		// By its name only, as for one of another platform; and never run.
		g.fake.boxes[newID] = &fakeCleanBox{name: "fresh", image: "web:1", imageID: imgID("7"), state: "created", created: g.now.Add(-time.Minute).Unix(), started: never, finished: never}
		g.fake.images[imgID("c")].size, g.fake.images[imgID("c")].shared = 100*mb, -1
	})
	r, err := g.x.read(context.Background(), readKept)
	if err != nil {
		t.Fatal(err)
	}
	if r.find("image:"+imgID("b")) != nil {
		t.Error("a container is made from web:1")
	}
	if r.find("container:"+newID) != nil {
		t.Error("that one may be about to start")
	}
	if r.find("volume:far") != nil {
		t.Error("nobody knows who uses that volume")
	}
	if i := r.find("image:" + imgID("c")); i == nil || !i.Unknown || i.Size != 0 {
		t.Errorf("size not known: %+v", i)
	}
	g.now = g.now.Add(justMade)
	if r, _ = g.x.read(context.Background(), readFresh); r.find("container:"+newID) == nil {
		t.Error("that one was never started")
	}
	for name, want := range map[string]string{"shop_postgres17": "a PostgreSQL database", "pg-backup": "backups of a PostgreSQL database", "mongo_redis": "", "imago-mongoose": "", "backups": "backups", "uploads": "", hexVol: ""} {
		if got := probably(name); got != want {
			t.Errorf("%s: %q", name, got)
		}
	}
	if b := (&cleanBox{Image: "registry.test:5000/app"}); !b.hasImage([]string{"registry.test:5000/app:latest"}) {
		t.Error("an image without a tag is :latest")
	}
	b := &cleanBox{}
	b.Mounts = append(b.Mounts, struct{ Type, Name, Source string }{"image", "", "tools:1"})
	if !b.hasImage([]string{"tools:1"}) {
		t.Error("an image can be mounted")
	}
}

func TestCleanupConfirm(t *testing.T) {
	g := newCleanRig(t)
	web, job, vol := "image:"+imgID("b"), "image:"+imgID("c"), "volume:shop_pgdata"
	for name, h := range map[string]http.Handler{"page": g.page, "cli": g.cli} {
		c := g.question(h, vol, web)
		if len(c.Items) != 2 || c.Items[0].ID != web || c.Size != 1200*mb || !c.About || !slices.Equal(c.Lost, []string{"All data in the volume shop_pgdata."}) {
			t.Errorf("%s: %+v", name, c)
		}
		// Not for another list, longer or shorter; and it is used up by that.
		for _, ids := range [][]string{{web}, {vol, web, job}, {vol, job}} {
			c := g.question(h, vol, web)
			g.refused(h, "POST", cleanPath+"?confirm="+c.Confirm, idsBody(ids), 409, "confirm_stale")
			g.refused(h, "POST", cleanPath+"?confirm="+c.Confirm, idsBody([]string{vol, web}), 409, "confirm_stale")
		}
		c = g.question(h, web)
		g.now = g.now.Add(3 * time.Minute)
		g.refused(h, "POST", cleanPath+"?confirm="+c.Confirm, idsBody([]string{web}), 409, "confirm_stale")
	}
	if c := g.question(g.page, "container:"+oldID); !slices.Equal(c.Lost, []string{"What the container wrote inside itself, and its log."}) || c.About {
		t.Errorf("%+v", c)
	}
	for body, code := range map[string]string{`{"ids":[]}`: "bad_request", `{}`: "bad_request", `{"ids":["` + web + `","` + web + `"]}`: "bad_request", `{"ids":["` + web + `"],"force":true}`: "bad_request", `[]`: "bad_request"} {
		g.refused(g.page, "POST", cleanPath, body, 400, code)
	}
	// What is used, not known or made up is not taken.
	for _, id := range []string{"image:" + imgID("a"), "image:" + imgID("d"), "volume:live_pgdata", "volume:stopped_data", "container:" + upID, "cache:nope", "volume:../x", "network:x"} {
		g.refused(g.page, "POST", cleanPath, idsBody([]string{web, id}), 409, "changed")
	}
	g.refused(g.page, "GET", cleanPath+"/jobs/nope", "", 404, "not_found")
	g.refused(g.page, "POST", cleanPath+"/jobs/nope/cancel", "", 404, "not_found")
	if c := g.fake.changes(); len(c) != 0 {
		t.Errorf("that changed something: %v", c)
	}
	if h := g.history.Take(); len(h) != 0 {
		t.Errorf("the timeline: %v", h)
	}

	g.cl, g.st = nil, Status{Health: Unreachable, Why: "The way is broken."}
	for _, ask := range [][3]string{{"GET", cleanPath, ""}, {"GET", cleanPath + "?fresh=1", ""}, {"POST", cleanPath, idsBody([]string{web})}, {"POST", cleanPath + "?confirm=x", idsBody([]string{web})}} {
		if no := g.refused(g.page, ask[0], ask[1], ask[2], 503, "unavailable"); no.Health != Unreachable || no.Error != "The way is broken." {
			t.Errorf("%v: %+v", ask, no)
		}
	}
}

func TestCleanupFree(t *testing.T) {
	for _, contents := range []bool{false, true} {
		g := newCleanRig(t)
		g.fake.contents = contents
		g.fake.may = map[string]bool{"DELETE /containers/" + oldID: true, "DELETE /images/" + imgID("b"): true, "DELETE /images/registry.test/team/job:1": true, "DELETE /images/" + imgID("c"): true,
			"DELETE /volumes/shop_pgdata": true, "POST /build/prune": true}
		j := g.free("cache:regular", "volume:shop_pgdata", "container:"+oldID, "image:"+imgID("b"), "image:"+imgID("c"))
		same(t, "the results", outcomes(j), []string{"old: removed", "web:1: removed", "job:1: removed", "shop_pgdata: removed", "Build steps: removed"})
		// 30 + 500 + 200 + 700 + 400, as Docker counts it.
		if j.State != CleanDone || !j.Measured || j.Freed != 1830*mb || j.Cancellable || j.Error != "" {
			t.Errorf("containerd's store %v: %+v", contents, j)
		}
		same(t, "asked", g.fake.changes(), []string{"DELETE /containers/" + oldID, "DELETE /images/" + imgID("b"), "DELETE /images/registry.test/team/job:1", "DELETE /images/" + imgID("c"), "DELETE /volumes/shop_pgdata", "POST /build/prune"})
		same(t, "the timeline", g.history.Take(), []string{"docker ok Cleanup: Freed 1.8 GB of Docker's disk from the dashboard (volume shop_pgdata, container old, 2 images, build cache)"})
		// The rest is there, and db:16 is free now.
		r, err := g.x.read(context.Background(), readKept)
		if err != nil || r.find("image:"+imgID("d")) == nil || r.find("volume:stopped_data") == nil || r.find("image:"+imgID("b")) != nil {
			t.Errorf("the next list: %v %+v", err, r)
		}
	}
}

// What is used or changed between the question and its turn stays.
func TestCleanupChanged(t *testing.T) {
	g := newCleanRig(t)
	ids := []string{"container:" + oldID, "container:" + guardID, "container:" + selfID, "image:" + imgID("b"), "image:" + imgID("c"), "image:" + imgID("e"), "volume:shop_pgdata", "volume:" + hexVol}
	c := g.question(g.cli, ids...)
	first := false
	g.fake.before = func(key string) {
		if key == "GET /containers/"+guardID+"/json" && first {
			// During the job, after the new list.
			g.fake.do(func() { g.fake.boxes[guardID].state, g.fake.boxes[guardID].started = "running", "2026-12-26T00:00:00Z" })
		}
		if key == "GET /info" {
			first = true
		}
	}
	g.fake.do(func() {
		g.fake.boxes[oldID].finished = "2026-12-26T01:00:00Z" // ran again
		delete(g.fake.boxes, selfID)
		g.fake.images[imgID("c")].tags = []string{"job:1", "registry.test/team/job:1", "keep:1"}
		g.fake.boxes[newID] = &fakeCleanBox{name: "new", image: "eeeeeeeeeeee", imageID: imgID("e"), state: "created", started: never, finished: never, volumes: []string{hexVol}}
		g.fake.volumes["shop_pgdata"].size += 1
		g.fake.may["DELETE /images/"+imgID("b")] = true
		g.fake.refuse["DELETE /images/"+imgID("b")] = 409
	})
	var j CleanupJob
	g.ask(g.cli, "POST", cleanPath+"?confirm="+c.Confirm, idsBody(ids), http.StatusAccepted, &j)
	j = g.wait(j.ID)
	got := outcomes(j)
	slices.Sort(got)
	want := []string{
		"old: skipped It changed since you saw it.", "guard: skipped It is running now.", "box: skipped It was gone already.",
		"web:1: skipped Docker says: no, says Docker", "job:1: skipped It changed since you saw it.", "eeeeeeeeeeee: skipped It is in use now.",
		"shop_pgdata: skipped It changed since you saw it.", "abababababab: skipped It is in use now.",
	}
	slices.Sort(want)
	// The new list may see guard run already.
	same(t, "the results", strings.Split(strings.ReplaceAll(strings.Join(got, "\n"), "guard: skipped It is in use now.", "guard: skipped It is running now."), "\n"), want)
	if j.State != CleanDone || j.Freed != 0 {
		t.Errorf("%+v", j)
	}
	if h := g.history.Take(); len(h) != 0 {
		t.Errorf("nothing was done, and the timeline has %v", h)
	}
}

// Between the job's own list and an item's turn.
func TestCleanupLastLook(t *testing.T) {
	g := newCleanRig(t)
	n := 0
	g.fake.before = func(key string) {
		if key == "GET /containers/json" {
			g.fake.do(func() {
				if n++; n == 1 {
					g.fake.boxes[newID] = &fakeCleanBox{name: "quick", image: "web:1", imageID: imgID("b"), state: "running", started: "2026-12-26T00:00:00Z", finished: never, volumes: []string{"shop_pgdata"}}
				}
			})
		}
	}
	j := g.free("image:"+imgID("b"), "volume:shop_pgdata")
	same(t, "the results", outcomes(j), []string{"web:1: skipped The container quick uses it now.", "shop_pgdata: skipped The container quick uses it now."})

}

// One that is still being started, which Docker does not know of.
func TestCleanupStarting(t *testing.T) {
	g := newCleanRig(t)
	g.Control.mu.Lock()
	g.Control.runs = []*runJob{{Run: Run{Image: "web:1"}, mounts: []RunMount{{Volume: "shop_pgdata"}}}}
	g.Control.mu.Unlock()
	const why = ": skipped A container that is being started will use it."
	same(t, "the results", outcomes(g.free("image:"+imgID("b"), "volume:shop_pgdata")), []string{"web:1" + why, "shop_pgdata" + why})
}

// An image with several names loses them one by one: when it has to stay in the
// middle of that, it says which are gone.
func TestCleanupNames(t *testing.T) {
	g := newCleanRig(t)
	c := imgID("c")
	g.fake.images[c].tags = []string{"job:1", "job:2", "job:3"}
	g.fake.may["DELETE /images/job:2"] = true
	g.fake.before = func(key string) {
		if key == "DELETE /images/job:2" { // and another one takes job:3
			g.fake.do(func() {
				g.fake.images[c].tags = []string{"job:1", "job:2"}
				g.fake.images[imgID("e")].tags = []string{"job:3"}
			})
		}
	}
	same(t, "moved", outcomes(g.free("image:"+c)), []string{"job:1: failed It changed since you saw it. It is not named job:2 any more."})
	same(t, "the timeline", g.history.Take(), []string{"docker failed Cleanup: Could not free space on Docker's disk from the dashboard (1 failed)"})

	g = newCleanRig(t)
	n := 0
	g.fake.before = func(key string) {
		if key == "GET /images/registry.test/team/job:1/json" {
			g.fake.do(func() { n++; g.fake.images[c].tags = []string{"job:1"} })
		}
	}
	same(t, "a name gone", outcomes(g.free("image:"+c)), []string{"job:1: skipped It changed since you saw it."})
	if n != 1 {
		t.Errorf("looked at %d times", n)
	}
}

// One that a schedule stopped for the night is not unused.
func TestCleanupStoppedByRule(t *testing.T) {
	g := newCleanRig(t)
	x := &Rules{rules: map[string]*rule{"r": {id: "r", on: true, stopped: map[string]stoppedBox{"old": {name: "old", id: oldID}}}}}
	g.x.StartsAgain = x.StartsAgain
	ids := []string{"container:" + oldID}
	if c := g.question(g.page, ids...); c.Items[0].Kept != keptByRule {
		t.Errorf("%+v", c.Items)
	}
	x.rules["r"].on = false // it is not started again then
	g.now = g.now.Add(time.Hour)
	if c := g.question(g.page, ids...); c.Items[0].Kept != "" {
		t.Errorf("%+v", c.Items)
	}
}

// One that was protected after the question stays.
func TestCleanupProtectedSince(t *testing.T) {
	g := newCleanRig(t)
	ids := []string{"container:" + oldID}
	c := g.question(g.page, ids...)
	g.x.Engine.protect("old", true)
	var j CleanupJob
	g.ask(g.page, "POST", cleanPath+"?confirm="+c.Confirm, idsBody(ids), http.StatusAccepted, &j)
	same(t, "the results", outcomes(g.wait(j.ID)), []string{"old: skipped Protected: it was not when you were asked."})
	// Asked about by itself, it goes.
	g.fake.may["DELETE /containers/"+oldID] = true
	same(t, "the results", outcomes(g.free(ids...)), []string{"old: removed"})
}

func TestCleanupPartly(t *testing.T) {
	g := newCleanRig(t)
	del := func(s string) string { return "DELETE /images/" + s }
	g.fake.may = map[string]bool{del(imgID("b")): true, del("registry.test/team/job:1"): true, del(imgID("c")): true, "DELETE /volumes/shop_pgdata": true, "POST /build/prune": true}
	g.fake.refuse = map[string]int{del(imgID("c")): 500, "DELETE /volumes/shop_pgdata": 500}
	g.fake.before = func(key string) {
		if key == "POST /build/prune" { // a build took it all
			g.fake.do(func() {
				for i := range g.fake.cache {
					g.fake.cache[i].inUse = true
				}
			})
		}
	}
	j := g.free("image:"+imgID("b"), "image:"+imgID("c"), "volume:shop_pgdata", "cache:regular")
	same(t, "the results", outcomes(j), []string{"web:1: removed", "job:1: failed Docker says: no, says Docker. It is not named registry.test/team/job:1 any more.",
		"shop_pgdata: failed Docker says: no, says Docker", "Build steps: skipped Docker kept it: a build or an image uses it."})
	if j.State != CleanDone || j.Freed != 500*mb || !j.Measured {
		t.Errorf("%+v", j)
	}
	same(t, "the timeline", g.history.Take(), []string{"docker ok Cleanup: Freed 500 MB of Docker's disk from the dashboard (image web:1, 1 skipped, 2 failed)"})
	items := g.x.Activity()
	if len(items) != 1 || items[0].State != activity.Failed || items[0].Detail != "Freed 500 MB, 2 failed, 1 skipped" {
		t.Errorf("activity: %+v", items)
	}
}

func TestCleanupCancel(t *testing.T) {
	g := newCleanRig(t)
	g.fake.may["DELETE /containers/"+oldID] = true
	at, on := make(chan struct{}), make(chan struct{})
	g.fake.before = func(key string) {
		if strings.HasPrefix(key, "DELETE") {
			close(at)
			<-on
		}
	}
	ids := []string{"container:" + oldID, "image:" + imgID("b"), "volume:shop_pgdata"}
	c := g.question(g.page, ids...)
	var j CleanupJob
	g.ask(g.page, "POST", cleanPath+"?confirm="+c.Confirm, idsBody(ids), http.StatusAccepted, &j)
	<-at
	var l CleanupList
	g.ask(g.page, "GET", cleanPath, "", http.StatusOK, &l)
	if l.Job != j.ID {
		t.Errorf("the list has no job: %+v", l.Job)
	}
	items := g.x.Activity()
	if len(items) != 1 || items[0].State != activity.Running || items[0].Detail != "1 of 3" || !slices.Equal(items[0].Actions, []string{activity.Cancel}) {
		t.Errorf("activity: %+v", items)
	}
	same(t, "busy", selfupdate.ActivityBusy(g.x).Busy(), []string{"Free space on Docker's disk"})
	other := g.question(g.page, "cache:regular")
	g.refused(g.page, "POST", cleanPath+"?confirm="+other.Confirm, idsBody([]string{"cache:regular"}), 409, "busy")
	if err := g.x.Act(context.Background(), items[0].ID, activity.Cancel); err != nil {
		t.Fatal(err)
	}
	g.refused(g.page, "POST", cleanPath+"/jobs/"+j.ID+"/cancel", "", 409, "too_late")
	close(on)
	j = g.wait(j.ID)
	same(t, "the results", outcomes(j), []string{"old: removed", "web:1: left", "shop_pgdata: left"})
	if j.State != CleanCancelled || j.Freed != 30*mb || !j.Measured {
		t.Errorf("%+v", j)
	}
	same(t, "the timeline", g.history.Take(), []string{"docker ok Cleanup: Freed 30 MB of Docker's disk from the dashboard (container old, 2 not reached)"})
	if b := selfupdate.ActivityBusy(g.x).Busy(); len(b) != 0 {
		t.Errorf("still busy: %v", b)
	}
}

// Docker goes away in the middle of it: nothing more is asked, and what is
// not known is said to be.
func TestCleanupDockerGone(t *testing.T) {
	g := newCleanRig(t)
	g.fake.may = map[string]bool{"DELETE /containers/" + oldID: true, "DELETE /images/" + imgID("b"): true}
	gone := false
	g.fake.before = func(key string) {
		g.fake.mu.Lock()
		defer g.fake.mu.Unlock()
		if gone = gone || key == "DELETE /images/"+imgID("b"); gone {
			panic(http.ErrAbortHandler)
		}
	}
	j := g.free("container:"+oldID, "image:"+imgID("b"), "volume:shop_pgdata", "cache:regular")
	same(t, "the results", outcomes(j), []string{"old: removed", "web:1: failed Docker did not answer, so it is not known whether it is gone.", "shop_pgdata: left", "Build steps: left"})
	if j.State != CleanFailed || j.Measured || j.Freed != 30*mb || !strings.HasPrefix(j.Error, "Docker stopped answering") {
		t.Errorf("%+v", j)
	}
	same(t, "the timeline", g.history.Take(), []string{"docker ok Cleanup: Freed about 30 MB of Docker's disk from the dashboard (container old, 1 failed, 2 not reached)"})

}

// The same before anything began.
func TestCleanupDockerGoneFirst(t *testing.T) {
	g := newCleanRig(t)
	n := 0
	g.fake.before = func(key string) {
		if key == "GET /system/df" {
			g.fake.mu.Lock()
			n++
			last := n > 1
			g.fake.mu.Unlock()
			if last {
				panic(http.ErrAbortHandler)
			}
		}
	}
	j := g.free("image:" + imgID("b"))
	same(t, "the results", outcomes(j), []string{"web:1: left"})
	if j.State != CleanFailed || j.Freed != 0 {
		t.Errorf("%+v", j)
	}
	same(t, "the timeline", g.history.Take(), []string{"docker failed Cleanup: Could not free space on Docker's disk from the dashboard (1 not reached)"})
}

func TestCleanupStop(t *testing.T) {
	g := newCleanRig(t)
	g.fake.may["DELETE /containers/"+oldID] = true
	at := make(chan struct{})
	g.fake.before = func(key string) {
		if strings.HasPrefix(key, "DELETE") {
			close(at)
			time.Sleep(50 * time.Millisecond)
		}
	}
	ids := []string{"container:" + oldID, "image:" + imgID("b")}
	c := g.question(g.page, ids...)
	var j CleanupJob
	g.ask(g.page, "POST", cleanPath+"?confirm="+c.Confirm, idsBody(ids), http.StatusAccepted, &j)
	<-at
	g.x.mu.Lock()
	g.x.stopped = true
	g.x.mu.Unlock()
	g.x.stop()
	j = g.wait(j.ID)
	if j.State != CleanFailed || j.Items[1].State != ItemLeft || j.Error == "" {
		t.Errorf("%+v", j)
	}
	if _, err := g.x.read(context.Background(), readFresh); err == nil {
		t.Error("it reads after the end")
	}
}

func TestPruneFilter(t *testing.T) {
	if got := pruneFilter("source.local"); got != `{"private":{},"type":{"source.local":true}}` {
		t.Error(got)
	}
	if u := (url.Values{"filters": {pruneFilter("regular")}}).Encode(); !strings.Contains(u, "private") {
		t.Error(u)
	}
}
