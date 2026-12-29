package apps

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/Phuzle/ferrybox/internal/remotesh"
)

// Stop, start and delete of an environment on its host. Each takes the
// host's lock, as a deployment does, and touches only what carries the
// environment's labels and is in its folder (rule 3).

// HostLock (types.go) is the host's one lock (flock) for everything that
// changes what runs: deployments, going back, environment stop, start,
// delete and take, part 8's restart and part 9's swap. The kernel lets it go
// when its holder exits, however it ends; nothing is written in it. Only
// the helper waits for it; the rest wait a little and answer busy.
// HostLockShell takes HostLock on fd 9 for the rest of a root script, or
// says "ferrybox:busy" and ends: put it before the work.
const HostLockShell = "exec 9>" + HostLock + "\nflock -w 30 9 || { echo ferrybox:busy; exit 0; }\n"

const envOpScript = `set -u
ans() { printf 'ferrybox:%s\n' "$*"; exit 0; }
[ "$(id -u)" = 0 ] || ans noroot
top=` + ServerRoot + `
grep -q '"id" *: *"@OWNER@"' $top/owner 2>/dev/null || ans owner
e=$top/apps/@APP@/@ENV@
exec 9>$top/apps/.lock
flock -w 30 9 || ans busy
cur=0; [ ! -L "$e/current" ] || cur=$(readlink "$e/current" | sed 's|.*/||')
case $cur in '' | *[!0-9]*) cur=0 ;; esac
@BODY@
`

// stopBody stops every container of the environment, found by label: after
// a broken deployment more than the current version may run.
const stopBody = `ids=$(docker ps -q --filter label=` + LabelApp + `=@APP@ --filter label=` + LabelEnvironment + `=@ENV@)
[ -z "$ids" ] || docker stop $ids >/dev/null || ans failed
ans ok
`

// takeBody is "take it as it is": with no helper of the deployment running,
// it says which version the current link names.
const takeBody = `for u in @UNITS@; do
	case $(systemctl is-active "$u" 2>/dev/null) in active | activating | deactivating | reloading) ans running ;; esac
done
ans ok "$cur"
`

const startBody = `[ ! -f "$e/data/compose.yaml" ] || docker compose -p @APP@_@ENV@_data -f "$e/data/compose.yaml" up -d --no-build --pull never || ans failed
if [ "$cur" != 0 ] && [ -f "$e/versions/$cur/compose.yaml" ]; then
	docker compose -p @APP@_@ENV@_v$cur -f "$e/versions/$cur/compose.yaml" up -d --no-build --pull never || ans failed
fi
ans ok
`

// deleteBody removes the environment's containers (every version's and the
// data project's, found by label), its network, the volumes named, its
// Caddy site and its folder. A volume not named stays.
const deleteBody = `ids=$(docker ps -aq --filter label=` + LabelApp + `=@APP@ --filter label=` + LabelEnvironment + `=@ENV@)
[ -z "$ids" ] || docker rm -f $ids >/dev/null || ans failed
n=fbx_@APP@_@ENV@
if docker network inspect "$n" >/dev/null 2>&1; then
	[ "$(docker network inspect --format '{{index .Labels "` + LabelApp + `"}}/{{index .Labels "` + LabelEnvironment + `"}}' "$n")" = @APP@/@ENV@ ] && docker network rm "$n" >/dev/null
fi
for vol in @VOLUMES@; do
	full=@APP@_@ENV@_$vol
	docker volume inspect "$full" >/dev/null 2>&1 || continue
	[ "$(docker volume inspect --format '{{index .Labels "` + LabelApp + `"}}/{{index .Labels "` + LabelEnvironment + `"}}' "$full")" = @APP@/@ENV@ ] || ans notours "$full"
	docker volume rm "$full" >/dev/null || ans failed
done
if [ -f $top/caddy/sites/@APP@.@ENV@.caddy ]; then
	( flock -w 60 8 && rm -f $top/caddy/sites/@APP@.@ENV@.caddy && docker exec ` + CaddyName + ` caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile --address unix//run/caddy/admin.sock ) 8>$top/caddy/.lock >/dev/null 2>&1
fi
rm -rf "$e"
rmdir $top/apps/@APP@ 2>/dev/null
ans ok
`

// EnvOp is stop, start or delete of an environment.
type EnvOp struct {
	App, Environment string
	Owner            Owner
	// Volumes are those a delete removes, by their short name.
	Volumes []string
	// Units are the helper units Take checks are not running.
	Units []string
}

func (o EnvOp) run(ctx context.Context, r Runner, host, body string) (string, error) {
	qa, qe, err := scriptNames(o.App, o.Environment)
	if err != nil || !ownerPattern.MatchString(o.Owner.ID) {
		return "", errors.New("bad app, environment or owner")
	}
	var units []string
	for _, u := range o.Units {
		if !unitNamePattern.MatchString(u) {
			return "", fmt.Errorf("bad unit %q", u)
		}
		units = append(units, u)
	}
	var vols []string
	for _, v := range o.Volumes {
		if !serviceNamePattern.MatchString(v) {
			return "", fmt.Errorf("bad volume %q", v)
		}
		vols = append(vols, remotesh.Quote(v))
	}
	slices.Sort(vols)
	script := strings.Replace(envOpScript, "@BODY@\n", body, 1)
	script = strings.NewReplacer("@APP@", qa, "@ENV@", qe, "@OWNER@", o.Owner.ID, "@VOLUMES@", strings.Join(vols, " "), "@UNITS@", strings.Join(units, " ")).Replace(script)
	out, err := r.Run(ctx, host, script, nil)
	if err != nil {
		return "", err
	}
	for line := range strings.Lines(out) {
		said, ok := strings.CutPrefix(strings.TrimSpace(line), "ferrybox:")
		if !ok {
			continue
		}
		word, rest, _ := strings.Cut(said, " ")
		switch word {
		case "ok":
			return rest, nil
		case "owner":
			return "", ErrOtherOwner
		case "busy":
			return "", fmt.Errorf("%w: wait until it ends", ErrDeploying)
		case "notours":
			return "", fmt.Errorf("the volume %s is not ferrybox's: nothing more was removed", rest)
		case "running":
			return "", fmt.Errorf("%w: the deployment's helper still runs on the host", ErrDeploying)
		case "noroot":
			return "", errors.New("ferrybox logs in to this host as a user that is not root")
		case "failed":
			return "", errors.New("docker did not do it; the host's log says why")
		}
	}
	return "", fmt.Errorf("%w: no answer", ErrLost)
}

// Stop stops the environment's containers; data is kept.
func (o EnvOp) Stop(ctx context.Context, r Runner, host string) error {
	_, err := o.run(ctx, r, host, stopBody)
	return err
}

// Start starts the current version again, data first.
func (o EnvOp) Start(ctx context.Context, r Runner, host string) error {
	_, err := o.run(ctx, r, host, startBody)
	return err
}

// Delete removes the environment from host: containers, network, folder,
// site, and only the volumes named.
func (o EnvOp) Delete(ctx context.Context, r Runner, host string) error {
	_, err := o.run(ctx, r, host, deleteBody)
	return err
}

// Take says which version the environment's current link names on host,
// under the host's lock, once no helper of Units runs (0 for none).
func (o EnvOp) Take(ctx context.Context, r Runner, host string) (int, error) {
	out, err := o.run(ctx, r, host, takeBody)
	if err != nil {
		return 0, err
	}
	n, err := strconv.Atoi(strings.TrimSpace(out))
	if err != nil || n < 0 {
		return 0, fmt.Errorf("%w: the host's current link makes no sense", ErrLost)
	}
	return n, nil
}
