package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"
)

// Redis keeps one server's data in one file, so a restore of it is a new
// container next to the one in use, with a volume of its own that has the
// same name. The swap first saves what the one in use holds into a new
// volume (the way back), then lets it copy the restored one by replication
// (REPLICAOF) and makes it stand on its own again. The app keeps its
// container, its address and its settings.

// redisScript runs redis-cli in a container, with the password of the
// variables the official images use.
const redisScript = prelude + `first REDISCLI_AUTH REDIS_PASSWORD
if [ -n "$v" ]; then export REDISCLI_AUTH="$v"; fi
command -v redis-cli >/dev/null 2>&1 || fail "redis-cli is not in the container"
op=$1; shift
case $op in
cli) exec redis-cli --no-auth-warning "$@" ;;
rdb) exec redis-cli --no-auth-warning --rdb - ;;
rdbfile) f=$(mktemp); trap 'rm -f "$f"' EXIT
  # Into a file, which redis-cli ends where the data ends (to stdout it
  # leaves the end mark of a diskless copy).
  redis-cli --no-auth-warning --rdb "$f" >/dev/null && cat "$f" ;;
mem) awk '/^MemAvailable:/ { print $2 * 1024 }' /proc/meminfo ;;
free) d=$(redis-cli --no-auth-warning CONFIG GET dir 2>/dev/null | tail -n 1); free "${d:-/data}" ;;
esac
`

type redisDriver struct {
	r     Runner
	q     Runner // swaps
	t     Target
	image string
	net   string
}

func (d *redisDriver) cli(ctx context.Context, container string, args ...string) (string, error) {
	var out strings.Builder
	err := shell(ctx, d.r, container, redisScript, append([]string{"cli"}, args...), nil, &out)
	return out.String(), err
}

// info reads fields of INFO section from container.
func (d *redisDriver) info(ctx context.Context, container, section string) (map[string]string, error) {
	out, err := d.cli(ctx, container, "INFO", section)
	if err != nil {
		return nil, err
	}
	m := map[string]string{}
	for _, l := range strings.Split(out, "\n") {
		if k, v, ok := strings.Cut(strings.TrimSpace(l), ":"); ok {
			m[k] = v
		}
	}
	return m, nil
}

func (d *redisDriver) server(ctx context.Context) (string, error) {
	m, err := d.info(ctx, d.t.Container, "server")
	if err != nil || m["redis_version"] == "" {
		return "", errors.Join(errors.New("redis does not answer"), err)
	}
	return m["redis_version"], nil
}

func (d *redisDriver) tool(context.Context) (string, error) { return "", nil }

func (d *redisDriver) free(ctx context.Context) (int64, error) {
	var out strings.Builder
	err := shell(ctx, d.r, d.t.Container, redisScript, []string{"free"}, nil, &out)
	return freeOf(out.String(), err)
}

// A Redis holds all its data in memory, so a restore's own container gets a
// limit: what the dump's server used and half of that again, and at least
// redisBase. memoryLeft is what stays free for the rest of the host.
const (
	redisBase  = 64 << 20
	memoryLeft = 128 << 20
)

// redisLimit is the memory limit for a dump of size whose server used
// memory (0 if it does not say: an RDB file is packed, so four times it).
func redisLimit(size, memory int64) int64 {
	if memory == 0 {
		memory = 4 * size
	}
	memory = min(max(memory, size), 1<<50) // the dump's word, so within reason
	return memory + memory/2 + redisBase
}

// room refuses when less than need is free of the host's memory, which every
// container sees in /proc/meminfo.
func (d *redisDriver) room(ctx context.Context, need int64) error {
	var out strings.Builder
	err := shell(ctx, d.r, d.t.Container, redisScript, []string{"mem"}, nil, &out)
	if err != nil {
		return err
	}
	free := atoi(out.String())
	if free < 0 {
		return fmt.Errorf("could not read the free memory (%q)", clip(strings.TrimSpace(out.String())))
	}
	if free < need+memoryLeft {
		return refuse("too little memory: redis keeps its data in memory, so this needs %s free and there is %s", bytesText(need+memoryLeft), bytesText(free))
	}
	return nil
}

// used is the memory container's redis uses now.
func (d *redisDriver) used(ctx context.Context, container string) (int64, error) {
	m, err := d.info(ctx, container, "memory")
	return max(atoi(m["used_memory"]), 0), err
}

// canHold refuses a dump there is no memory for: the restore's own
// container, and what the one in use grows by when it copies it.
func (d *redisDriver) canHold(ctx context.Context, dump Dump) error {
	now, err := d.used(ctx, d.t.Container)
	if err != nil {
		return err
	}
	return d.room(ctx, redisLimit(dump.Size, dump.Memory)+max(dump.Memory-now, 0))
}

// docker runs a docker command and gives its output.
func (d *redisDriver) docker(ctx context.Context, args ...string) (string, error) {
	out, err := output(ctx, d.r, append([]string{"docker"}, args...), nil)
	return strings.TrimSpace(out), err
}

// setup reads the image and the first network of the one in use.
func (d *redisDriver) setup(ctx context.Context) error {
	if d.image != "" {
		return nil
	}
	out, err := d.docker(ctx, "inspect", "-f", "{{.Config.Image}}\t{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}", d.t.Container)
	if err != nil {
		return err
	}
	image, nets, _ := strings.Cut(out, "\t")
	d.image = image
	if f := strings.Fields(nets); len(f) > 0 {
		d.net = f[0]
	}
	if d.image == "" || d.net == "" {
		return fmt.Errorf("could not read the image and network of %s", d.t.Container)
	}
	return nil
}

func (d *redisDriver) exists(ctx context.Context, name string) (bool, error) {
	out, err := d.docker(ctx, "ps", "-a", "--filter", "name=^/"+name+"$", "--format", "{{.Names}}")
	if err != nil || out != "" {
		return out != "", err
	}
	out, err = d.docker(ctx, "volume", "ls", "--filter", "name=^"+name+"$", "--format", "{{.Name}}")
	return out != "", err
}

func (d *redisDriver) create(ctx context.Context, name, key string) error {
	if err := d.setup(ctx); err != nil {
		return err
	}
	_, err := d.docker(ctx, "volume", "create", "--label", LabelRestore+"="+key, name)
	return err
}

// write puts an RDB file into volume name, through a container of the
// image that ends with the copy.
func (d *redisDriver) write(ctx context.Context, name string, rdb io.Reader) error {
	_, err := output(ctx, d.r, []string{"docker", "run", "--rm", "-i", "--network", "none", "-v", name + ":/data", "--entrypoint", "sh", d.image,
		"-c", `cat >/data/dump.rdb.part && mv /data/dump.rdb.part /data/dump.rdb && chmod 644 /data/dump.rdb`}, rdb)
	return err
}

func (d *redisDriver) load(ctx context.Context, name string, _ Dump, dump io.Reader) error {
	if err := d.setup(ctx); err != nil {
		return err
	}
	if err := d.write(ctx, name, dump); err != nil {
		return err
	}
	return d.up(ctx, name)
}

// up makes sure a container name runs on its volume, and waits until it has
// read its file.
func (d *redisDriver) up(ctx context.Context, name string) error {
	if err := d.setup(ctx); err != nil {
		return err
	}
	key, err := d.docker(ctx, "volume", "inspect", "-f", `{{index .Labels "`+LabelRestore+`"}}`, name)
	if err != nil || key == "" {
		return errors.Join(fmt.Errorf("%s is not a volume a restore made", name), err)
	}
	var limit int64
	state, err := d.docker(ctx, "inspect", "-f", "{{.State.Running}}", name)
	missing := err != nil
	if missing || state != "true" {
		if limit, err = d.limitOf(ctx, name); err != nil {
			return err
		}
		if err := d.room(ctx, limit); err != nil {
			return err
		}
	}
	switch {
	case missing:
		mem := strconv.FormatInt(limit, 10)
		_, err = d.docker(ctx, "run", "-d", "--name", name, "--label", LabelRestore+"="+key, "--network", d.net, "--memory", mem, "--memory-swap", mem,
			"-v", name+":/data", d.image, "redis-server", "--appendonly", "no", "--save", "")
	case state != "true":
		_, err = d.docker(ctx, "start", name)
	}
	if err != nil {
		return err
	}
	return wait(ctx, 2*time.Minute, 300*time.Millisecond, func() (bool, error) {
		if run, _ := d.docker(ctx, "inspect", "-f", "{{.State.Running}}", name); run != "true" {
			if oom, _ := d.docker(ctx, "inspect", "-f", "{{.State.OOMKilled}}", name); oom == "true" {
				return false, errors.New("redis needs more memory for this dump than the dump says")
			}
			logs, _ := output(ctx, d.r, []string{"docker", "logs", "--tail", "5", name}, nil)
			return false, fmt.Errorf("redis did not start with the dump: %s", clip(strings.TrimSpace(logs)))
		}
		m, err := d.info(ctx, name, "persistence")
		return err == nil && m["loading"] == "0", nil
	})
}

// limitOf is the memory limit for the RDB file in volume name.
func (d *redisDriver) limitOf(ctx context.Context, name string) (int64, error) {
	var head strings.Builder
	err := d.r.Run(ctx, []string{"docker", "run", "--rm", "--network", "none", "-v", name + ":/data:ro", "--entrypoint", "sh", d.image,
		"-c", `wc -c </data/dump.rdb && head -c 4096 /data/dump.rdb`}, nil, &head)
	if err != nil {
		return 0, err
	}
	size, rdb, _ := strings.Cut(head.String(), "\n")
	_, memory := redisHead([]byte(rdb))
	return redisLimit(max(atoi(size), 0), memory), nil
}

func (d *redisDriver) look(ctx context.Context, name string, _ bool) (Look, error) {
	container := name
	if name == "" {
		container = d.t.Container
	} else if err := d.up(ctx, name); err != nil {
		return Look{}, err
	}
	keys, err := d.info(ctx, container, "keyspace")
	if err != nil {
		return Look{}, err
	}
	mem, err := d.info(ctx, container, "memory")
	if err != nil {
		return Look{}, err
	}
	var l Look
	for i := range 16 {
		db := fmt.Sprintf("db%d", i)
		if v, ok := keys[db]; ok {
			k, _, _ := strings.Cut(strings.TrimPrefix(v, "keys="), ",")
			l.Tables = append(l.Tables, Table{Name: db, Rows: atoi(k), Size: -1})
		}
	}
	l.Size = atoi(mem["used_memory"])
	return l, nil
}

func (d *redisDriver) dbsize(ctx context.Context, container string) (int64, error) {
	name := container
	if container == d.t.Container {
		name = ""
	}
	l, err := d.look(ctx, name, false)
	return l.Rows(), err
}

// redisSwapScript is the swap, run on the host as one command (under the
// host's lock with the app stopped, see quietRunner). Its arguments: the
// redis-cli script, the one in use, in (a restore's container), out (the
// volume for the way back), the restore's key, the image, the network and
// the label. Keys expire, so the count after the copy may be a little
// lower; a larger gap is a warning, never a failure, once the data is in
// use.
const redisSwapScript = `set -u
rs=$1 live=$2 in=$3 out=$4 key=$5 image=$6 net=$7 label=$8
cli() { c=$1; shift; docker exec "$c" sh -c "$rs" sh cli "$@"; }
fail() { echo "ferrybox: $1" >&2; exit 1; }
keys() { cli "$1" INFO keyspace | tr -d '\r' | awk -F'[=,:]' '/^db[0-9]+:keys=/ { n += $3 } END { print n + 0 }'; }
ours() { [ "$(docker $1 inspect -f "{{index $2 \"$label\"}}" "$3" 2>/dev/null)" = "$key" ]; }
n=$(cli "$live" CLIENT LIST | tr -d '\r' | grep -v -E ' cmd=client(\|list)? ' | grep -v -E ' flags=[A-Za-z]*[SM]' | grep -c .)
[ "$n" = 0 ] || fail "$n other clients are connected to $live; close them and swap again"
# What a swap cut off before left of out, and a kept copy, are this
# restore's and not in use.
! ours container .Config.Labels "$out" || docker rm -f "$out" >/dev/null || fail "could not remove $out"
if docker volume inspect "$out" >/dev/null 2>&1; then
  ours volume .Labels "$out" || fail "$out is there and was not made by this restore"
  docker volume rm "$out" >/dev/null || fail "could not remove $out"
fi
docker volume create --label "$label=$key" "$out" >/dev/null || fail "could not make the volume $out"
t=$(mktemp -d) || fail "no temporary folder"
trap 'rm -rf "$t"' EXIT
gone() { docker volume rm "$out" >/dev/null 2>&1; fail "$1, so nothing was changed"; }
# The way back first: what the one in use holds now, whole, into out.
{ docker exec "$live" sh -c "$rs" sh rdbfile 2>"$t/e" || echo x >"$t/bad"; } |
  docker run --rm -i --network none -v "$out:/data" --entrypoint sh "$image" -c \
    'cat >/data/dump.rdb.part && { ! command -v redis-check-rdb >/dev/null 2>&1 || redis-check-rdb /data/dump.rdb.part >/dev/null; } && mv /data/dump.rdb.part /data/dump.rdb && chmod 644 /data/dump.rdb' ||
  echo x >"$t/bad"
[ ! -e "$t/bad" ] || gone "could not save the data in use first ($(tail -n 1 "$t/e"))"
want=$(keys "$in")
ip=$(docker inspect -f "{{(index .NetworkSettings.Networks \"$net\").IPAddress}}" "$in" 2>/dev/null)
[ -n "$ip" ] || gone "could not find the address of $in"
off() { i=0; while [ $i -lt 10 ]; do cli "$live" REPLICAOF NO ONE >/dev/null 2>&1 && return 0; i=$((i + 1)); sleep 1; done; return 1; }
trap 'off; rm -rf "$t"' EXIT
cli "$live" REPLICAOF "$ip" 6379 >/dev/null || gone "redis refused to copy"
ok=0 i=0
while [ $i -lt 2000 ]; do
  r=$(cli "$live" INFO replication | tr -d '\r')
  case $r in *master_link_status:up*) case $r in *master_sync_in_progress:0*) ok=1; break ;; esac ;; esac
  i=$((i + 1)); sleep 0.3
done
off || fail "redis still copies from $in; run REPLICAOF NO ONE in $live"
trap 'rm -rf "$t"' EXIT
if [ $ok = 0 ]; then
  echo "` + warnPrefix + `the copy did not finish in time, so redis may hold only part of it: go back to have the data from before"; exit 0
fi
got=$(keys "$live")
if [ "$got" -lt $((want - want / 50 - 5)) ] || [ "$got" -gt $((want + want / 50 + 5)) ]; then
  echo "` + warnPrefix + `redis holds $got keys after the copy, the backup $want; $in is kept to look at"; exit 0
fi
# in's data is the one in use now.
! ours container .Config.Labels "$in" || docker rm -f "$in" >/dev/null 2>&1
! ours volume .Labels "$in" || docker volume rm "$in" >/dev/null 2>&1
exit 0
`

func (d *redisDriver) swap(ctx context.Context, in, out, key string) error {
	if err := d.setup(ctx); err != nil {
		return err
	}
	if err := d.up(ctx, in); err != nil {
		return err
	}
	// The one in use holds in's data after the copy.
	want, err := d.used(ctx, in)
	if err != nil {
		return err
	}
	now, err := d.used(ctx, d.t.Container)
	if err != nil {
		return err
	}
	if want > now {
		if err := d.room(ctx, want-now); err != nil {
			return err
		}
	}
	return orRun(d.q, d.r).Run(ctx, []string{"sh", "-c", redisSwapScript, "sh", redisScript, d.t.Container, in, out, key, d.image, d.net, LabelRestore}, nil, nil)
}

// swapped: the one in use still copying is a swap cut off after the copy
// began, so the copy is finished first. Else out missing is a swap that did
// not begin, in gone one that ended; with both there, the one in use copied
// from in if its replication id before is in's.
func (d *redisDriver) swapped(ctx context.Context, in, out, key string) (bool, error) {
	live, err := d.info(ctx, d.t.Container, "replication")
	if err != nil {
		return false, err
	}
	if live["role"] == "slave" {
		_ = wait(ctx, 10*time.Minute, time.Second, func() (bool, error) {
			m, err := d.info(ctx, d.t.Container, "replication")
			return err == nil && m["master_link_status"] == "up" && m["master_sync_in_progress"] == "0", nil
		})
		if _, err := d.cli(ctx, d.t.Container, "REPLICAOF", "NO", "ONE"); err != nil {
			return false, fmt.Errorf("redis still copies from %s; run REPLICAOF NO ONE in it: %w", in, err)
		}
		return true, nil
	}
	// Only docker's own "no such" says a volume or container is gone; any
	// other failure (a lost answer) leaves it unknown.
	if _, err := d.docker(ctx, "volume", "inspect", out); noSuch(err) {
		return false, nil
	} else if err != nil {
		return false, err
	}
	if _, err := d.docker(ctx, "inspect", in); noSuch(err) {
		return true, nil
	} else if err != nil {
		return false, err
	}
	if _, err := d.docker(ctx, "start", in); err != nil {
		return false, err
	}
	m, err := d.info(ctx, in, "replication")
	if err != nil {
		return false, err
	}
	return live["master_replid2"] != "" && live["master_replid2"] == m["master_replid"], nil
}

// drop removes the container and the volume name, only if a restore with
// key made them.
func (d *redisDriver) drop(ctx context.Context, name, key string) error {
	if name == d.t.Container {
		return errors.New("that is the one in use")
	}
	if got, err := d.docker(ctx, "inspect", "-f", `{{index .Config.Labels "`+LabelRestore+`"}}`, name); err == nil {
		if got != key {
			return fmt.Errorf("%s was not made by this restore, so it was left", name)
		}
		if _, err := d.docker(ctx, "rm", "-f", name); err != nil {
			return err
		}
	}
	got, err := d.docker(ctx, "volume", "inspect", "-f", `{{index .Labels "`+LabelRestore+`"}}`, name)
	if err != nil {
		return nil // no volume
	}
	if got != key {
		return fmt.Errorf("the volume %s was not made by this restore, so it was left", name)
	}
	_, err = d.docker(ctx, "volume", "rm", name)
	return err
}

// noSuch: docker answered that the object is not there.
func noSuch(err error) bool {
	var re *RunError
	return errors.As(err, &re) && strings.Contains(strings.ToLower(re.Stderr), "no such")
}
