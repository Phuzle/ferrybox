package backup

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/Phuzle/ferrybox/internal/apps"
)

// Swaps on a real host: a local container with systemd and Docker inside
// (plugins/testdata/Dockerfile, run --privileged with volumes for
// /var/lib/docker and /var/lib/containerd, docker.io installed, the images
// below loaded). It is never started here: name a running one.
//
//	FERRYBOX_APPS_TEST_SERVER=<container> go test -count=1 -v -run TestRealHost ./internal/apps/backup
//
// For each kind, an app's data service and a web container that writes
// numbered rows all the time: swap and back under the host lock, a host
// that is busy, and ferrybox killed in the middle of a swap. No row is ever
// missing in a database (count = highest number). It removes what it made
// on that server.

// onHost runs commands on the test server as root, as a host login would.
type onHost string

func (h onHost) Run(ctx context.Context, argv []string, stdin io.Reader, stdout io.Writer) error {
	return Local{}.Run(ctx, append([]string{"docker", "exec", "-i", string(h)}, argv...), stdin, stdout)
}

type hostKind struct {
	kind, image string
	data        []string // docker run options and command of the data service
	writer      string   // the web container's loop
	count       func(h *hostRun, db string) (n, top int64)
	ready       string // a command in the data container that answers when it is ready
	db          string
}

type hostRun struct {
	t  *testing.T
	h  onHost
	pw string
}

func (r *hostRun) sh(script string) string {
	r.t.Helper()
	var out bytes.Buffer
	if err := r.h.Run(context.Background(), []string{"sh", "-c", script}, nil, &out); err != nil {
		r.t.Fatalf("%s: %v\n%s", script, err, out.String())
	}
	return strings.TrimSpace(out.String())
}

func two(s string) (int64, int64) {
	f := strings.Fields(strings.NewReplacer("|", " ", "\t", " ").Replace(s))
	if len(f) < 2 {
		return -1, -1
	}
	a, _ := strconv.ParseInt(f[0], 10, 64)
	b, _ := strconv.ParseInt(f[1], 10, 64)
	return a, b
}

const (
	dataName = "shop_production_db"
	webName  = "shop_production_web"
	netName  = "fbx_shop_production"
)

func TestRealHost(t *testing.T) {
	server := os.Getenv("FERRYBOX_APPS_TEST_SERVER")
	if server == "" {
		t.Skip("set FERRYBOX_APPS_TEST_SERVER to a running test container")
	}
	pw := randomHex(12)
	r := &hostRun{t: t, h: onHost(server), pw: pw}
	r.sh("mkdir -p /opt/ferrybox/apps")
	labels := func(project string) string {
		return fmt.Sprintf("--label %s=shop --label %s=production --label com.docker.compose.project=%s", apps.LabelApp, apps.LabelEnvironment, project)
	}
	kinds := []hostKind{{
		kind: Postgres, image: "postgres:17-alpine", db: "shop",
		data:  []string{"-e POSTGRES_PASSWORD=" + pw + " -e POSTGRES_USER=app -e POSTGRES_DB=shop"},
		ready: "psql -U app -d shop -c 'CREATE TABLE IF NOT EXISTS w (i int PRIMARY KEY)'",
		writer: `export PGPASSWORD=` + pw + `; q() { psql -h ` + dataName + ` -U app -d shop -tAqc "$1"; }
i=$(q "SELECT coalesce(max(i), 0) FROM w") || exit 1
while :; do i=$((i + 1)); q "INSERT INTO w VALUES ($i)" >/dev/null 2>&1 || { i=$((i - 1)); sleep 0.2; }; sleep 0.05; done`,
		count: func(r *hostRun, db string) (int64, int64) {
			return two(r.sh("docker exec " + dataName + " psql -U app -d " + db + " -tAc 'SELECT count(*), coalesce(max(i), 0) FROM w'"))
		},
	}, {
		kind: MySQL, image: "mariadb:11.8", db: "shop",
		data:  []string{"-e MARIADB_ROOT_PASSWORD=" + pw + " -e MARIADB_DATABASE=shop"},
		ready: "mariadb -uroot -p" + pw + " shop -e 'CREATE TABLE IF NOT EXISTS w (i int PRIMARY KEY)'",
		writer: `q() { mariadb -h ` + dataName + ` -uroot -p` + pw + ` -N shop -e "$1"; }
i=$(q "SELECT coalesce(max(i), 0) FROM w") || exit 1
while :; do i=$((i + 1)); q "INSERT INTO w VALUES ($i)" >/dev/null 2>&1 || { i=$((i - 1)); sleep 0.2; }; sleep 0.05; done`,
		count: func(r *hostRun, db string) (int64, int64) {
			return two(r.sh("docker exec " + dataName + " mariadb -uroot -p" + r.pw + " -N " + db + " -e 'SELECT count(*), coalesce(max(i), 0) FROM w'"))
		},
	}, {
		kind: MongoDB, image: "mongo:8", db: "shop",
		data:  []string{"-e MONGO_INITDB_ROOT_USERNAME=root -e MONGO_INITDB_ROOT_PASSWORD=" + pw},
		ready: "mongosh --quiet -u root -p " + pw + " --authenticationDatabase admin --eval 'db.getSiblingDB(\"shop\").w.insertOne({_id: 0, start: true})'",
		writer: `while :; do mongosh --quiet "mongodb://root:` + pw + `@` + dataName + `:27017/shop?authSource=admin" --eval '
let i = (db.w.find({_id: {$gt: 0}}).sort({_id: -1}).limit(1).toArray()[0] || {_id: 0})._id;
while (true) { i++; try { db.w.insertOne({_id: i}); } catch (e) { i--; sleep(200); } sleep(50); }' >/dev/null 2>&1; sleep 0.2; done`,
		count: func(r *hostRun, db string) (int64, int64) {
			return two(r.sh("docker exec " + dataName + " mongosh --quiet -u root -p " + r.pw + " --authenticationDatabase admin --eval 'const d = db.getSiblingDB(\"" + db + "\"); print(d.w.countDocuments({_id: {$gt: 0}}) + \" \" + (d.w.find({_id: {$gt: 0}}).sort({_id: -1}).limit(1).toArray()[0] || {_id: 0})._id)'"))
		},
	}, {
		kind: Redis, image: "redis:8-alpine",
		ready:  "redis-cli PING",
		writer: `while :; do redis-cli -h ` + dataName + ` EVAL "local n = redis.call('INCR', 'n'); redis.call('SET', 'k:' .. n, 1); return n" 0 >/dev/null 2>&1 || sleep 0.2; sleep 0.05; done`,
		count: func(r *hostRun, container string) (int64, int64) {
			n, top := two(r.sh("docker exec " + container + " sh -c 'echo $(( $(redis-cli DBSIZE) - 1 )) $(redis-cli GET n)'"))
			return n, top
		},
	}}
	for _, k := range kinds {
		t.Run(k.kind, func(t *testing.T) {
			r := &hostRun{t: t, h: r.h, pw: pw}
			defer r.sh("ids=$(docker ps -aq); [ -z \"$ids\" ] || docker rm -f -v $ids >/dev/null; docker volume prune -af >/dev/null; docker network rm " + netName + " >/dev/null 2>&1; true")
			realHost(t, r, k, labels)
		})
	}
}

func realHost(t *testing.T, r *hostRun, k hostKind, labels func(string) string) {
	ctx := context.Background()
	r.sh("docker network create " + netName + " >/dev/null")
	r.sh(fmt.Sprintf("docker run -d --name %s --network %s %s %s %s >/dev/null", dataName, netName, labels("shop_production_data"), strings.Join(k.data, " "), k.image))
	if err := wait(ctx, 2*time.Minute, time.Second, func() (bool, error) {
		return r.h.Run(ctx, []string{"docker", "exec", dataName, "sh", "-c", k.ready}, nil, nil) == nil, nil
	}); err != nil {
		t.Fatal("not ready: ", err)
	}
	if k.kind == MongoDB || k.kind == MySQL {
		time.Sleep(3 * time.Second) // the image's first start restarts the server once
		_ = wait(ctx, time.Minute, time.Second, func() (bool, error) {
			return r.h.Run(ctx, []string{"docker", "exec", dataName, "sh", "-c", k.ready}, nil, nil) == nil, nil
		})
	}
	r.sh(fmt.Sprintf("docker run -d --name %s --network %s --stop-timeout 3 %s --entrypoint sh %s -c %s >/dev/null", webName, netName, labels("shop_production_v1"), k.image, shQuote(k.writer)))
	count := func(db string) (int64, int64) { return k.count(r, db) }
	live := k.db
	if k.kind == Redis {
		live = dataName
	}
	rows := func(what string) int64 { n, _ := count(what); return n }
	gapless := func(when, db string) int64 {
		t.Helper()
		n, top := count(db)
		t.Logf("%s: %s has %d rows, the highest %d", when, db, n, top)
		if n != top || n < 0 {
			t.Fatalf("%s: %s lost rows (%d rows, the highest %d)", when, db, n, top)
		}
		return n
	}
	if err := wait(ctx, time.Minute, 500*time.Millisecond, func() (bool, error) { return rows(live) >= 30, nil }); err != nil {
		t.Fatal("the app does not write: ", err, r.sh("docker logs --tail 5 "+webName+" 2>&1"))
	}

	e := &Engine{Run: r.h}
	target := Target{Kind: k.kind, Container: dataName, Database: k.db, App: "shop", Environment: "production"}
	var dump bytes.Buffer
	if err := e.Dump(ctx, target, &dump); err != nil {
		t.Fatal("dump: ", err)
	}
	p, err := e.Prepare(ctx, target, bytes.NewReader(dump.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	l, err := e.Load(ctx, p, bytes.NewReader(dump.Bytes()))
	if err != nil {
		t.Fatal("load: ", err)
	}
	t.Logf("loaded %s: %d rows while the app writes", p.Aside, l.Rows())
	started := func() string { return r.sh("docker inspect -f '{{.State.StartedAt}} {{.State.Running}}' " + webName) }
	running := func(when string) {
		t.Helper()
		if s := started(); !strings.HasSuffix(s, " true") {
			t.Fatalf("%s: the app does not run: %s", when, s)
		}
	}

	// The swap: the app is stopped and started again around it.
	before := started()
	warn, err := e.Swap(ctx, target, p.Aside, p.Before, p.Key)
	if err != nil {
		t.Fatal("swap: ", err)
	}
	if after := started(); after == before {
		t.Fatalf("the app was not stopped and started: %s", after)
	}
	running("after the swap")
	t.Logf("swap warnings: %v", warn)
	if k.kind != Redis {
		gapless("after the swap, the old one", p.Before)
	}
	time.Sleep(2 * time.Second)
	gapless("after the swap, the restored one in use", live)

	// Back.
	if _, err := e.Swap(ctx, target, p.Before, p.Aside, p.Key); err != nil {
		t.Fatal("back: ", err)
	}
	running("after going back")
	time.Sleep(2 * time.Second)
	gapless("after going back, the old one in use", live)
	if k.kind != Redis {
		gapless("after going back, the restored one", p.Aside)
	}

	// A busy host: nothing is touched.
	// One process that holds the lock (a child of flock would keep it).
	pid := r.sh("nohup sh -c 'exec 9>" + apps.HostLock + "; flock 9; exec sleep 120' >/dev/null 2>&1 & echo $!")
	time.Sleep(500 * time.Millisecond)
	was := started()
	if _, err := e.Swap(ctx, target, p.Aside, p.Before, p.Key); !errors.Is(err, ErrBusy) || !errors.Is(err, apps.ErrDeploying) {
		t.Fatalf("a busy host: %v", err)
	}
	if started() != was {
		t.Fatal("the app was stopped while the host was busy")
	}
	r.sh("kill " + pid + "; sleep 0.5")
	if r.h.Run(ctx, []string{"flock", "-n", apps.HostLock, "true"}, nil, nil) != nil {
		t.Fatal("the lock stays taken after its holder ended")
	}

	// ferrybox killed in the middle of a swap: the host ends it, and what is
	// there says it took place.
	cctx, cancel := context.WithTimeout(ctx, 400*time.Millisecond)
	_, err = e.Swap(cctx, target, p.Aside, p.Before, p.Key)
	cancel()
	t.Logf("swap cut off: %v; the app then: %s", err, started())
	if err := wait(ctx, 3*time.Minute, 500*time.Millisecond, func() (bool, error) {
		return r.h.Run(ctx, []string{"flock", "-n", apps.HostLock, "true"}, nil, nil) == nil, nil
	}); err != nil {
		t.Fatal("the host's lock stays taken: ", err)
	}
	ok, err := e.Swapped(ctx, target, p.Aside, p.Before, p.Key)
	if err != nil || !ok {
		t.Fatalf("after ferrybox was killed: swapped %v, %v", ok, err)
	}
	running("after ferrybox was killed")
	time.Sleep(2 * time.Second)
	gapless("after ferrybox was killed, the restored one in use", live)
	if k.kind != Redis {
		gapless("after ferrybox was killed, the old one", p.Before)
	}
	// The old one goes.
	if err := e.Drop(ctx, target, p.Before, p.Key); err != nil {
		t.Fatal("remove old: ", err)
	}
}

func shQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }
