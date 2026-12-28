package backup

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/Phuzle/ferrybox/internal/sync/pull"
)

// Redis keeps one server's data in one file, so a restore of it is a new
// container next to the one in use, with a volume of its own that has the
// same name. The swap first saves what the one in use holds into a new
// volume (the way back), then lets it copy the restored one by replication
// (REPLICAOF), which Redis does whole or not at all, and makes it stand on
// its own again. The app keeps its container, its address and its settings;
// while it copies, writes are refused for a moment.

// redisScript runs redis-cli in a container, with the password of the
// variables the official images use.
const redisScript = prelude + `first REDISCLI_AUTH REDIS_PASSWORD
if [ -n "$v" ]; then export REDISCLI_AUTH="$v"; fi
command -v redis-cli >/dev/null 2>&1 || fail "redis-cli is not in the container"
op=$1; shift
case $op in
cli) exec redis-cli --no-auth-warning "$@" ;;
rdb) exec redis-cli --no-auth-warning --rdb - ;;
free) d=$(redis-cli --no-auth-warning CONFIG GET dir 2>/dev/null | tail -n 1); free "${d:-/data}" ;;
esac
`

type redisDriver struct {
	r     Runner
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
	state, err := d.docker(ctx, "inspect", "-f", "{{.State.Running}}", name)
	switch {
	case err != nil:
		_, err = d.docker(ctx, "run", "-d", "--name", name, "--label", LabelRestore+"="+key, "--network", d.net, "-v", name+":/data",
			d.image, "redis-server", "--appendonly", "no", "--save", "")
	case state != "true":
		_, err = d.docker(ctx, "start", name)
	}
	if err != nil {
		return err
	}
	return wait(ctx, 2*time.Minute, 300*time.Millisecond, func() (bool, error) {
		if run, _ := d.docker(ctx, "inspect", "-f", "{{.State.Running}}", name); run != "true" {
			logs, _ := output(ctx, d.r, []string{"docker", "logs", "--tail", "5", name}, nil)
			return false, fmt.Errorf("redis did not start with the dump: %s", clip(strings.TrimSpace(logs)))
		}
		m, err := d.info(ctx, name, "persistence")
		return err == nil && m["loading"] == "0", nil
	})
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

func (d *redisDriver) swap(ctx context.Context, in, out, key string) error {
	if err := d.setup(ctx); err != nil {
		return err
	}
	if err := d.up(ctx, in); err != nil {
		return err
	}
	// The way back first: what the one in use holds now, whole, into out.
	if err := d.create(ctx, out, key); err != nil {
		return err
	}
	pr, pw := io.Pipe()
	saved := make(chan error, 1)
	go func() {
		err := shell(ctx, d.r, d.t.Container, redisScript, []string{"rdb"}, nil, pw)
		pw.CloseWithError(err)
		saved <- err
	}()
	err := d.write(ctx, out, pull.CheckedDump(Redis, pr))
	pr.CloseWithError(errors.New("stopped"))
	if err = errors.Join(err, <-saved); err != nil {
		_ = d.drop(ctx, out, key)
		return fmt.Errorf("could not save the data in use first, so nothing was changed: %w", err)
	}
	want, err := d.dbsize(ctx, in)
	if err != nil {
		return err
	}
	ip, err := d.docker(ctx, "inspect", "-f", `{{(index .NetworkSettings.Networks "`+d.net+`").IPAddress}}`, in)
	if err != nil || ip == "" {
		return errors.Join(errors.New("could not find the address of the restored redis"), err)
	}
	if _, err := d.cli(ctx, d.t.Container, "REPLICAOF", ip, "6379"); err != nil {
		return err
	}
	err = wait(ctx, 10*time.Minute, 300*time.Millisecond, func() (bool, error) {
		m, err := d.info(ctx, d.t.Container, "replication")
		return err == nil && m["master_link_status"] == "up" && m["master_sync_in_progress"] == "0", nil
	})
	if _, err2 := d.cli(ctx, d.t.Container, "REPLICAOF", "NO", "ONE"); err2 != nil {
		return fmt.Errorf("redis still copies from the restored one; run REPLICAOF NO ONE in it: %w", err2)
	}
	if err != nil {
		return fmt.Errorf("redis did not copy the restored data, and stays as it was: %w", err)
	}
	if got, err := d.dbsize(ctx, d.t.Container); err != nil || got != want {
		return errors.Join(fmt.Errorf("redis holds %d keys after the copy, not %d; the data in use before is in %s", got, want, out), err)
	}
	// in's data is the one in use now.
	return d.drop(ctx, in, key)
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
