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
// says "ferrybox:busy" and ends: put it before the work. It is the one text
// of the lock: envOpScript, part 8's restart and part 9's swap have it.
const HostLockShell = "exec 9>" + HostLock + "\nflock -w 30 9 || { echo ferrybox:busy; exit 0; }\n"

const envOpScript = `set -u
ans() { printf 'ferrybox:%s\n' "$*"; exit 0; }
[ "$(id -u)" = 0 ] || ans noroot
top=` + ServerRoot + `
grep -q '"id" *: *"@OWNER@"' $top/owner 2>/dev/null || ans owner
e=$top/apps/@APP@/@ENV@
@LOCK@cur=0; [ ! -L "$e/current" ] || cur=$(readlink "$e/current" | sed 's|.*/||')
case $cur in '' | *[!0-9]*) cur=0 ;; esac
@BODY@
`

// stopBody stops every container of the environment, found by label: after
// a broken deployment more than the current version may run.
const stopBody = `ids=$(docker ps -q --filter label=` + LabelApp + `=@APP@ --filter label=` + LabelEnvironment + `=@ENV@)
[ -z "$ids" ] || docker stop $ids >/dev/null || ans failed
ans ok
`

// runningShell sets $v to the versions of the environment that run now
// ("2", "1 2" or ""), from the containers' labels. Docker that does not
// answer is a failure, never "nothing runs".
const runningShell = `ids=$(docker ps -q --filter label=` + LabelApp + `=@APP@ --filter label=` + LabelEnvironment + `=@ENV@) || ans failed
v=$(for c in $ids; do docker inspect --format '{{index .Config.Labels "` + LabelVersion + `"}}' "$c"; done 2>/dev/null | grep -E '^[0-9]+$' | sort -un | tr '\n' ' ' | sed 's/ *$//')
`

// lookBody says which versions run (Take's question, before the yes).
const lookBody = runningShell + `ans ok "$v"
`

// adoptBody is "take it as it is": with no helper of the deployment
// running and the versions that run still @WANT@ (what the user was shown),
// the current link names it.
const adoptBody = `for u in @UNITS@; do
	case $(systemctl is-active "$u" 2>/dev/null) in active | activating | deactivating | reloading) ans running ;; esac
done
` + runningShell + `[ "$v" = "@WANT@" ] || ans differs "$v"
if [ "$v" = "" ]; then rm -f "$e/current" || ans failed
else
	[ -f "$e/versions/$v/compose.yaml" ] || ans noversion
	ln -sfn "versions/$v" "$e/current" || ans failed
fi
# Caddy's site of what runs now (@SITE@ is file: on stdin; none: no site;
# keep: not touched), under Caddy's lock, a cut load undone first. A site
# Caddy refuses does not stay (it would break every later load): the one
# from before goes back. Taken but not loaded: "ok nosite".
if [ "@SITE@" != keep ] && { [ -d $top/caddy/sites ] || [ -d $top/caddy/.old ]; }; then
	site=$top/caddy/sites/@APP@.@ENV@.caddy
	(
		flock -w 60 8 || exit 1
		if [ -d $top/caddy/.old ]; then
			rm -rf $top/caddy/.cut
			if [ -d $top/caddy/sites ]; then mv $top/caddy/sites $top/caddy/.cut || exit 1; fi
			mv $top/caddy/.old $top/caddy/sites && rm -rf $top/caddy/.cut || exit 1
		fi
		rm -f "$site.was"
		had=""
		if [ -f "$site" ]; then cp -p "$site" "$site.was" || exit 1; had=1; fi
		if [ "@SITE@" = none ]; then
			[ -n "$had" ] || exit 0
			rm -f "$site" || exit 1
		else
			cat >"$site.new" && chmod 600 "$site.new" && mv -f "$site.new" "$site" || { rm -f "$site.new" "$site.was"; exit 1; }
		fi
		if docker exec ` + CaddyName + ` caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile --address unix//run/caddy/admin.sock; then
			rm -f "$site.was"
			exit 0
		fi
		if [ -n "$had" ]; then mv -f "$site.was" "$site"; else rm -f "$site"; fi
		docker exec ` + CaddyName + ` caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile --address unix//run/caddy/admin.sock
		exit 1
	) 8>$top/caddy/.lock >/dev/null 2>&1 || ans ok nosite
fi
ans ok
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
	[ "$(docker network inspect --format '{{index .Labels "` + LabelApp + `"}}/{{index .Labels "` + LabelEnvironment + `"}}' "$n")" = @APP@/@ENV@ ] && { docker network disconnect -f "$n" ` + CaddyName + ` >/dev/null 2>&1; docker network rm "$n" >/dev/null; }
fi
for vol in @VOLUMES@; do
	full=@APP@_@ENV@_$vol
	docker volume inspect "$full" >/dev/null 2>&1 || continue
	[ "$(docker volume inspect --format '{{index .Labels "` + LabelApp + `"}}/{{index .Labels "` + LabelEnvironment + `"}}' "$full")" = @APP@/@ENV@ ] || ans notours "$full"
	docker volume rm "$full" >/dev/null || ans failed
done
if [ -f $top/caddy/sites/@APP@.@ENV@.caddy ] || [ -f $top/caddy/.old/@APP@.@ENV@.caddy ]; then
	# Also from what a cut load left (.old): its undo would bring it back.
	( flock -w 60 8 && rm -f $top/caddy/sites/@APP@.@ENV@.caddy $top/caddy/.old/@APP@.@ENV@.caddy && docker exec ` + CaddyName + ` caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile --address unix//run/caddy/admin.sock ) 8>$top/caddy/.lock >/dev/null 2>&1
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
	want  string // Adopt's versions, as lookBody says them
	site  string // Adopt's site: "file" (stdin), "none" or "keep"
	in    []byte // the script's stdin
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
	lock := HostLockShell
	if body == lookBody {
		lock = "" // a question only: never behind the host's lock
	}
	script := strings.Replace(envOpScript, "@LOCK@", lock, 1)
	script = strings.Replace(script, "@BODY@\n", body, 1)
	script = strings.ReplaceAll(script, "@WANT@", o.want)
	script = strings.ReplaceAll(script, "@SITE@", cmpStr(o.site, "keep"))
	script = strings.NewReplacer("@APP@", qa, "@ENV@", qe, "@OWNER@", o.Owner.ID, "@VOLUMES@", strings.Join(vols, " "), "@UNITS@", strings.Join(units, " ")).Replace(script)
	out, err := r.Run(ctx, host, script, o.in)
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
		case "differs":
			return "", fmt.Errorf("%w: what runs on the host changed (now %q): look again", ErrChanged, rest)
		case "noversion":
			return "", fmt.Errorf("%w: the host has no files of that version", ErrChanged)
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

// Running gives the versions of the environment that run on host now,
// without the host's lock (a question only).
func (o EnvOp) Running(ctx context.Context, r Runner, host string) ([]int, error) {
	out, err := o.run(ctx, r, host, lookBody)
	if err != nil {
		return nil, err
	}
	var vs []int
	for _, f := range strings.Fields(out) {
		n, err := strconv.Atoi(f)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("%w: the host's answer makes no sense", ErrLost)
		}
		vs = append(vs, n)
	}
	return vs, nil
}

// Adopt is "take it as it is" on host: under the host's lock, with no unit
// of Units active and exactly version want running (0: none), the current
// link names want, and with setSite Caddy's site of the environment is site
// (nil: none). loaded false: taken, but Caddy did not take the site.
func (o EnvOp) Adopt(ctx context.Context, r Runner, host string, want int, site []byte, setSite bool) (loaded bool, err error) {
	if want > 0 {
		o.want = strconv.Itoa(want)
	}
	switch {
	case !setSite:
		o.site = "keep"
	case len(site) == 0:
		o.site = "none"
	default:
		// By stdin, never in the script's text: a password's hash would
		// show in the host's process list.
		o.site, o.in = "file", site
	}
	out, err := o.run(ctx, r, host, adoptBody)
	return err == nil && out != "nosite", err
}
