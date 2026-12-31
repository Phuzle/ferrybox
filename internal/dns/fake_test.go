package dns

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/api"
	"github.com/Phuzle/ferrybox/internal/apps"
	"github.com/Phuzle/ferrybox/internal/apps/appstest"
	"github.com/Phuzle/ferrybox/internal/cloud/aws"
	"github.com/Phuzle/ferrybox/internal/daemon"
	"github.com/Phuzle/ferrybox/internal/db"
)

// TestMain: this binary is the fake aws too (rig gives it to aws.CLI).
func TestMain(m *testing.M) {
	if dir := os.Getenv("FAKE_AWS"); dir != "" && len(os.Args) > 2 && os.Args[1] == "route53" {
		os.Exit(fakeAWS(dir, os.Args[1:]))
	}
	os.Exit(m.Run())
}

const (
	cfToken = "cfTestToken_0123456789-abcdefghijklmnopqr"
	cfZone  = "0a1b2c3d4e5f60718293a4b5c6d7e8f9"
	cfOther = "ffffffffffffffffffffffffffffffff"
	r53Zone = "Z0EXAMPLE1"
)

// ---- Cloudflare

// fakeCF is Cloudflare's API as its docs describe it. A batch is done whole
// or not at all.
type fakeCF struct {
	*httptest.Server
	mu      sync.Mutex
	zones   []map[string]any
	records map[string][]map[string]any // by zone id
	next    int
	batches []string // the bodies of the writes that arrived
	paths   []string
	// before runs just before a batch is done; how is what then happens:
	// "" does and answers; "lost" does it and drops the connection;
	// "dropped" drops it without doing it; "refuse"; "500" (done all the
	// same); "stuck": taken, and not shown.
	before func()
	how    string
	// reads fail while broken is not "".
	broken string
	per    int // the longest page, 0: as asked
	hides  int // it says it has so many more than it gives
}

func newFakeCF(t *testing.T) *fakeCF {
	t.Helper()
	f := &fakeCF{next: 1, records: map[string][]map[string]any{}, zones: []map[string]any{
		{"id": cfZone, "name": "example.test", "status": "active", "type": "full"},
	}}
	f.Server = httptest.NewServer(f)
	t.Cleanup(f.Close)
	return f
}

// add puts a record in the example.test zone.
func (f *fakeCF) add(name, typ, content string, more ...any) string {
	id := fmt.Sprintf("%032x", f.next)
	f.next++
	r := map[string]any{"id": id, "name": name, "type": typ, "content": content, "ttl": 300, "proxied": false, "proxiable": typ == "A",
		"comment": nil, "tags": []any{}, "settings": map[string]any{}, "meta": map[string]any{"x": f.next},
		"created_on": "2026-01-01T00:00:00Z", "modified_on": "2026-01-01T00:00:00Z"}
	for i := 0; i+1 < len(more); i += 2 {
		r[more[i].(string)] = more[i+1]
	}
	f.records[cfZone] = append(f.records[cfZone], r)
	return id
}

func (f *fakeCF) find(id string) map[string]any {
	for _, r := range f.records[cfZone] {
		if r["id"] == id {
			return r
		}
	}
	return nil
}

func (f *fakeCF) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.paths = append(f.paths, r.Method+" "+r.URL.Path)
	say := func(code int, v map[string]any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		json.NewEncoder(w).Encode(v)
	}
	refuse := func(code int, msg string) {
		say(code, map[string]any{"success": false, "errors": []any{map[string]any{"code": 9000, "message": msg}}})
	}
	if tok := r.Header.Get("Authorization"); tok != "Bearer "+cfToken {
		refuse(403, "Authentication error for "+tok) // the worst: it says the token
		return
	}
	list := func(all []map[string]any) {
		per, _ := strconv.Atoi(r.URL.Query().Get("per_page"))
		if f.per > 0 {
			per = min(per, f.per)
		}
		page, _ := strconv.Atoi(r.URL.Query().Get("page"))
		from := min((page-1)*per, len(all))
		say(200, map[string]any{"success": true, "errors": []any{}, "result": all[from:min(from+per, len(all))],
			"result_info": map[string]any{"page": page, "total_count": len(all) + f.hides}})
	}
	path := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	switch {
	case r.Method == "GET" && f.broken != "":
		refuse(502, f.broken)
	case r.Method == "GET" && len(path) == 1:
		list(f.zones)
	case r.Method == "GET" && len(path) == 3:
		list(f.records[path[1]])
	case r.Method == "POST" && len(path) == 4 && path[3] == "batch":
		body, _ := io.ReadAll(r.Body)
		f.batches = append(f.batches, string(body))
		if f.before != nil {
			do := f.before
			f.before = nil
			do()
		}
		switch f.how {
		case "refuse":
			refuse(400, "DNS Validation Error, your token is "+cfToken)
			return
		case "dropped":
			panic(http.ErrAbortHandler)
		case "stuck":
			say(200, map[string]any{"success": true, "result": map[string]any{}})
			return
		}
		if msg := f.batch(path[1], body); msg != "" {
			refuse(400, msg)
			return
		}
		switch f.how {
		case "lost":
			panic(http.ErrAbortHandler)
		case "500", "408":
			code, _ := strconv.Atoi(f.how)
			refuse(code, "internal")
			return
		}
		say(200, map[string]any{"success": true, "result": map[string]any{}})
	default:
		refuse(404, "no such route")
	}
}

func (f *fakeCF) batch(zone string, body []byte) string {
	var b struct {
		Deletes, Patches, Puts, Posts []map[string]any
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if err := d.Decode(&b); err != nil {
		return err.Error()
	}
	if b.Puts != nil {
		return "a put would write over everything"
	}
	var rs []map[string]any
	for _, r := range f.records[zone] {
		c := map[string]any{}
		for k, v := range r {
			c[k] = v
		}
		rs = append(rs, c)
	}
	index := func(id any) int {
		return slices.IndexFunc(rs, func(r map[string]any) bool { return r["id"] == id })
	}
	for _, x := range b.Deletes {
		i := index(x["id"])
		if i < 0 {
			return "Record does not exist."
		}
		rs = slices.Delete(rs, i, i+1)
	}
	for _, x := range b.Patches {
		i := index(x["id"])
		if i < 0 {
			return "Record does not exist."
		}
		for k, v := range x {
			rs[i][k] = v
		}
		rs[i]["modified_on"] = "2026-12-31T00:00:00Z"
	}
	for _, x := range b.Posts {
		for _, r := range rs {
			if r["name"] == x["name"] && (r["type"] == "CNAME" || x["type"] == "CNAME" || r["type"] == x["type"] && r["content"] == x["content"]) {
				return "An identical record already exists."
			}
		}
		n := map[string]any{"id": fmt.Sprintf("%032x", f.next), "comment": nil, "tags": []any{}, "settings": map[string]any{}, "proxied": false, "meta": map[string]any{}, "created_on": "2026-12-31T00:00:00Z", "modified_on": "2026-12-31T00:00:00Z"}
		f.next++
		for k, v := range x {
			n[k] = v
		}
		rs = append(rs, n)
	}
	f.records[zone] = rs
	return ""
}

// ---- aws

// awsState is the fake Route 53, in a file.
type awsState struct {
	Zones   []map[string]any
	Records []map[string]any
	// How is as in fakeCF; Change is done just before the next write.
	How    string
	Change []map[string]any
}

func readAWS(dir string) (s awsState) {
	b, _ := os.ReadFile(filepath.Join(dir, "state"))
	json.Unmarshal(b, &s)
	return s
}

func writeAWS(dir string, s awsState) {
	b, _ := json.Marshal(s)
	os.WriteFile(filepath.Join(dir, "state"), b, 0o600)
}

// fakeAWS is `aws route53 …` as its docs describe it: a batch is done whole
// or not at all, a DELETE needs all the same values, a CREATE nothing there.
func fakeAWS(dir string, args []string) int {
	log, _ := os.OpenFile(filepath.Join(dir, "log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	fmt.Fprintln(log, strings.Join(args, " "))
	fail := func(code, msg string) int {
		fmt.Fprintf(os.Stderr, "\nAn error occurred (%s) when calling the X operation: %s\n", code, msg)
		return 254
	}
	var in struct {
		HostedZoneId string
		ChangeBatch  struct {
			Changes []struct {
				Action            string
				ResourceRecordSet map[string]any
			}
		}
	}
	for i, a := range args {
		if a == "--cli-input-json" {
			b, _ := os.ReadFile(strings.TrimPrefix(args[i+1], "file://"))
			if json.Unmarshal(b, &in) != nil {
				return fail("ParamValidation", "input")
			}
			if args[1] == aws.ChangeResourceRecordSets {
				fmt.Fprintln(log, "write "+string(b))
			}
		}
	}
	s := readAWS(dir)
	say := func(v any) int {
		json.NewEncoder(os.Stdout).Encode(v)
		return 0
	}
	switch args[1] {
	case aws.ListHostedZones:
		return say(map[string]any{"HostedZones": s.Zones})
	case aws.ListResourceRecordSets:
		if in.HostedZoneId != r53Zone {
			return fail("NoSuchHostedZone", in.HostedZoneId)
		}
		return say(map[string]any{"ResourceRecordSets": s.Records})
	case aws.ChangeResourceRecordSets:
	default:
		return fail("AccessDenied", args[1])
	}
	if s.Change != nil {
		s.Records, s.Change = s.Change, nil
		writeAWS(dir, s)
	}
	switch s.How {
	case "refuse":
		return fail("AccessDenied", "User is not authorized")
	case "dropped":
		fmt.Fprintln(os.Stderr, "Read timeout on endpoint URL")
		return 255
	case "stuck":
		return say(map[string]any{"ChangeInfo": map[string]any{"Status": "PENDING"}})
	}
	key := func(r map[string]any) string { return strings.ToLower(fmt.Sprint(r["Name"], " ", r["Type"])) }
	for _, c := range in.ChangeBatch.Changes {
		i := slices.IndexFunc(s.Records, func(r map[string]any) bool { return key(r) == key(c.ResourceRecordSet) })
		switch c.Action {
		case "DELETE":
			if i < 0 || !reflect.DeepEqual(s.Records[i], c.ResourceRecordSet) {
				return fail("InvalidChangeBatch", "[Tried to delete resource record set but the values provided do not match the current values]")
			}
			s.Records = slices.Delete(s.Records, i, i+1)
		case "CREATE":
			if i >= 0 {
				return fail("InvalidChangeBatch", "[Tried to create resource record set but it already exists]")
			}
			s.Records = append(s.Records, c.ResourceRecordSet)
		default:
			return fail("InvalidInput", "action "+c.Action)
		}
	}
	writeAWS(dir, s)
	if s.How == "lost" {
		fmt.Fprintln(os.Stderr, "Connection was closed before we received a valid response from endpoint URL")
		return 255
	}
	return say(map[string]any{"ChangeInfo": map[string]any{"Status": "PENDING"}})
}

func set(name, typ string, ttl int, values ...string) map[string]any {
	rr := []any{}
	for _, v := range values {
		rr = append(rr, map[string]any{"Value": v})
	}
	return map[string]any{"Name": name, "Type": typ, "TTL": float64(ttl), "ResourceRecords": rr}
}

// ---- the service

type fakeApps struct {
	store *apps.Store
	mu    sync.Mutex
	kinds []string
}

func (f *fakeApps) Store() *apps.Store { return f.store }
func (f *fakeApps) Changed(kind string, _ int64) {
	f.mu.Lock()
	f.kinds = append(f.kinds, kind)
	f.mu.Unlock()
}

type rig struct {
	t        *testing.T
	s        *Service
	cf       *fakeCF
	awsDir   string
	log      *logBuffer
	unlocked bool
	clock    time.Time
	web      http.Handler
}

func newRig(t *testing.T) *rig {
	t.Helper()
	d, err := db.OpenFile(context.Background(), filepath.Join(t.TempDir(), db.FileName), func() *db.Registry {
		r := db.NewRegistry()
		r.Register(apps.MigrationDomain, apps.Migrations()...)
		r.Register(MigrationDomain, Migrations()...)
		return r
	}())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { d.Close() })
	st := appstest.Store(t) // its secret store
	st.DB = d.DB
	r := &rig{t: t, cf: newFakeCF(t), awsDir: t.TempDir(), log: &logBuffer{}, unlocked: true, clock: time.Date(2026, 12, 31, 12, 0, 0, 0, time.UTC)}
	if err := os.MkdirAll(filepath.Join(r.awsDir, ".aws"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.awsDir, ".aws", "config"), []byte("[profile corp]\nregion = eu-west-1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("FAKE_AWS", r.awsDir)
	t.Setenv("GORACE", "atexit_sleep_ms=0") // the fake aws is this binary: with -race it would wait a second at each end
	me, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	r.s = &Service{Apps: &fakeApps{store: st}, Unlocked: func(*http.Request) bool { return r.unlocked }, Now: func() time.Time { return r.clock },
		log: slog.New(slog.NewTextHandler(r.log, nil)), cloudflare: r.cf.URL, waits: []time.Duration{0},
		aws: func() (*aws.CLI, error) {
			return &aws.CLI{Paths: aws.Paths{Home: r.awsDir}, Path: me, TempDir: filepath.Join(r.awsDir, "tmp"), Log: r.s.log}, nil
		}}
	r.s.setup()
	r.web = api.NewHTTPHandler(nil, r.s.Routes()...)
	r.saveAWS(awsState{Zones: []map[string]any{{"Id": "/hostedzone/" + r53Zone, "Name": "example.org.", "Config": map[string]any{"PrivateZone": false}}},
		Records: []map[string]any{set("example.org.", "NS", 172800, "ns-1.example.net."), set("example.org.", "SOA", 900, "ns-1.example.net. host.example.net. 1 2 3 4 5")}})
	return r
}

func (r *rig) saveAWS(s awsState) { writeAWS(r.awsDir, s) }

func (r *rig) editAWS(f func(*awsState)) {
	s := readAWS(r.awsDir)
	f(&s)
	writeAWS(r.awsDir, s)
}

func (r *rig) awsLog() string {
	b, _ := os.ReadFile(filepath.Join(r.awsDir, "log"))
	return string(b)
}

type answer struct {
	status int
	body   string
	m      map[string]any
}

func (a answer) str(k string) string { s, _ := a.m[k].(string); return s }

// call is a request from the dashboard. Whatever the answer, it and the log
// must not have the token.
func (r *rig) call(method, path string, body any) answer {
	r.t.Helper()
	var in io.Reader
	if s, ok := body.(string); ok {
		in = strings.NewReader(s)
	} else if body != nil {
		b, _ := json.Marshal(body)
		in = bytes.NewReader(b)
	}
	req := httptest.NewRequest(method, path, in)
	w := httptest.NewRecorder()
	r.web.ServeHTTP(w, req)
	a := answer{status: w.Code, body: w.Body.String()}
	json.Unmarshal(w.Body.Bytes(), &a.m)
	r.noToken(a.body)
	return a
}

func (r *rig) noToken(s string) {
	r.t.Helper()
	if strings.Contains(s, cfToken) || strings.Contains(r.log.String(), cfToken) || strings.Contains(r.awsLog(), cfToken) {
		r.t.Fatalf("the token got out: %s\nlog: %s", s, r.log.String())
	}
}

// connect adds the provider and gives its zone's key.
func (r *rig) connect(kind string) string {
	r.t.Helper()
	body := map[string]any{"kind": kind, "name": "My " + kind}
	if kind == KindCloudflare {
		body["token"] = cfToken
	} else {
		body["profile"] = "corp"
	}
	a := r.call("POST", "/v1/dns/providers", body)
	if a.status != 201 {
		r.t.Fatalf("connect: %d %s", a.status, a.body)
	}
	return a.m["zones"].([]any)[0].(map[string]any)["id"].(string)
}

func (r *rig) list(zone string) []apps.Record {
	r.t.Helper()
	a := r.call("GET", "/v1/dns/zones/"+zone+"/records", nil)
	var out struct{ Records []apps.Record }
	if err := json.Unmarshal([]byte(a.body), &out); err != nil || a.status != 200 {
		r.t.Fatalf("records: %d %s", a.status, a.body)
	}
	return out.Records
}

func (r *rig) at(zone, name, typ string) *apps.Record {
	r.t.Helper()
	return at(r.list(zone), name, typ)
}

func ref(x *apps.Record) map[string]any {
	return map[string]any{"name": x.Name, "type": x.Type, "sum": x.Sum}
}

func rec(name, typ string, ttl int, values ...string) map[string]any {
	return map[string]any{"name": name, "type": typ, "ttl": ttl, "values": values}
}

func change(was *apps.Record, want map[string]any) map[string]any {
	b := map[string]any{}
	if was != nil {
		b["was"] = ref(was)
	}
	if want != nil {
		b["want"] = want
	}
	return b
}

// yes goes through every question of a change and gives the last answer.
func (r *rig) yes(path string, body any) (last answer, asked int) {
	r.t.Helper()
	last = r.call("POST", path, body)
	for last.status == 409 && last.str("confirm") != "" && asked < 5 {
		asked++
		last = r.call("POST", path+"?confirm="+last.str("confirm"), body)
	}
	return last, asked
}

// do is yes for a change that has to be done.
func (r *rig) do(zone string, body any) Change {
	r.t.Helper()
	a, _ := r.yes("/v1/dns/zones/"+zone+"/changes", body)
	return r.done(a)
}

func (r *rig) done(a answer) Change {
	r.t.Helper()
	var c Change
	if err := json.Unmarshal([]byte(a.body), &c); err != nil || a.status != 200 || c.State != StateDone {
		r.t.Fatalf("not done: %d %s", a.status, a.body)
	}
	return c
}

// writes is how many writes arrived at both providers.
func (r *rig) writes() int { return len(r.cf.batches) + strings.Count(r.awsLog(), "\nwrite ") }

// everything is what both providers have, but for one name, byte for byte.
func (r *rig) everything(but string) string {
	keep := func(rs []map[string]any) (out []map[string]any) {
		for _, x := range rs {
			if strings.TrimSuffix(fmt.Sprint(first(x["name"], x["Name"])), ".") != but {
				out = append(out, x)
			}
		}
		return out
	}
	b, _ := json.Marshal([]any{keep(r.cf.records[cfZone]), keep(readAWS(r.awsDir).Records)})
	return string(b)
}

func first(a, b any) any {
	if a != nil {
		return a
	}
	return b
}

// fakeHost is the daemon, for Start.
type fakeHost struct{ dir string }

func (h fakeHost) Workspace() daemon.Workspace { return daemon.Workspace{Dir: h.dir} }
func (h fakeHost) DB() *db.DB                  { return nil }
func (h fakeHost) Logger() *slog.Logger        { return slog.New(slog.DiscardHandler) }

// redirects is a server that sends every request to another one.
func redirects(t *testing.T, to string) string {
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, to+r.URL.Path, http.StatusTemporaryRedirect)
	}))
	t.Cleanup(s.Close)
	return s.URL
}

func addDomain(t *testing.T, r *rig, name string) int64 {
	t.Helper()
	ctx := context.Background()
	a, err := r.s.Apps.Store().CreateApp(ctx, apps.App{Name: "shop"}, "app-1")
	if err != nil {
		t.Fatal(err)
	}
	id, err := r.s.Apps.Store().AddDomain(ctx, a.Environments[0].ID, apps.Domain{Name: name, Service: "web"})
	if err != nil {
		t.Fatal(err)
	}
	return id
}

type logBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}
