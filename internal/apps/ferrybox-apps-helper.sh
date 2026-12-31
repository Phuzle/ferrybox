#!/bin/sh
# ferrybox-apps-helper: puts one version of an app on this host, by itself.
#
# ferrybox (github.com/Phuzle/ferrybox) starts it as a transient systemd unit
# and may lose the connection at any time: this script finishes alone and
# writes how it goes to state.json after every step (a temporary file, synced,
# then renamed over the old one). Everything it uses is plain Docker and
# files; nothing here needs ferrybox.
#
#   ferrybox-apps-helper deploy|back APP ENV DEPLOYMENT RUN
#
# deploy: checking, fetching, switching (stop the old version, start the new
# one, wait for health; if that fails, bring the old one back), then live,
# stopped, went_back or broken.
# back: bring the deployment's old version back (after the host restarted in
# the middle, or after going back failed): went_back, stopped or broken.
#
# deployments/ID/plan.env holds the rest, written by ferrybox in sh quotes.
# Asking it to stop: create deployments/ID/stop. Before the switch it ends as
# stopped; during the switch it goes back.

set -u
PATH=/usr/local/sbin:/usr/local/bin:/usr/sbin:/usr/bin:/sbin:/bin
LC_ALL=C
export PATH LC_ALL
umask 077

mode=${1-} app=${2-} env=${3-} id=${4-} run=${5-}
case $mode in deploy|back) ;; *) echo "usage: $0 deploy|back APP ENV DEPLOYMENT RUN" >&2; exit 2 ;; esac
name_ok() { printf '%s' "$1" | grep -Eq '^[a-z][a-z0-9-]{0,29}$'; }
name_ok "$app" && name_ok "$env" || { echo "bad app or environment" >&2; exit 2; }
printf '%s' "$id" | grep -Eq '^[1-9][0-9]{0,17}$' || { echo "bad deployment" >&2; exit 2; }
printf '%s' "$run" | grep -Eq '^[a-z0-9]{6,20}$' || { echo "bad run" >&2; exit 2; }

top=/opt/ferrybox
e=$top/apps/$app/$env
d=$e/deployments/$id
[ -f "$d/plan.env" ] || { echo "no plan for deployment $id" >&2; exit 2; }
exec </dev/null >>"$d/log" 2>&1
. "$d/plan.env"
unit=ferrybox-app-$id-$run
[ "$mode" = deploy ] || unit=$unit-back
helper="sha256:$(sha256sum "$0" | cut -d ' ' -f 1)"
started=$(date -u +%Y-%m-%dT%H:%M:%SZ)
net=fbx_${app}_$env
old=${app}_${env}_v$FROM
new=${app}_${env}_v$TO
data=${app}_${env}_data
L_APP=com.phuzle.ferrybox.app
L_ENV=com.phuzle.ferrybox.environment

# The image logins of this deployment, when it needs any (LOGIN=1): docker's
# config file in this unit's own folder in /run (memory), where the launch
# puts it once this runs. Only the pulls get it, and it goes after them and at
# every end; systemd removes it too, when this is killed.
login=/run/ferrybox-login-$id-$run
drop_login() { unset DOCKER_CONFIG; rm -rf "$login"; }
trap drop_login EXIT

say() { printf '%s %s\n' "$(date -u +%H:%M:%S)" "$*"; }

# JSON text of $1: quotes and backslashes escaped, control characters out.
js() { printf '%s' "$1" | tr -d '\000-\037' | sed 's/\\/\\\\/g; s/"/\\"/g'; }

# Steps: one line each in $d/steps, "state|service|started|ended|note".
step_now=""
step() { # STATE [SERVICE]
	end_step
	step_now=$1
	printf '%s|%s|%s||\n' "$1" "${2-}" "$(date -u +%Y-%m-%dT%H:%M:%SZ)" >>"$d/steps"
	say "== $1 ${2-}"
	state=$1
	write_state
}
end_step() { # [NOTE]
	[ -n "$step_now" ] || return 0
	t=$(date -u +%Y-%m-%dT%H:%M:%SZ)
	n=$(printf '%s' "${1-}" | tr -d '|\000-\037')
	sed -i "\$s/^\\([^|]*|[^|]*|[^|]*\\)||\$/\\1|$t|$(printf '%s' "$n" | sed 's/[\/&]/\\&/g')/" "$d/steps"
	step_now=""
}

state=checking code="" error="" ended="" current=$FROM going_back=""
read_current() { # the version the "current" link names, 0 for none
	current=0
	[ ! -L "$e/current" ] || current=$(readlink "$e/current" | sed 's|.*/||')
	case $current in '' | *[!0-9]*) current=0 ;; esac
}

write_state() {
	s=$e/state.json
	{
		printf '{"format":1,"app":"%s","environment":"%s","deployment":%s,"run":"%s","from":%s,"to":%s,' "$app" "$env" "$id" "$run" "$FROM" "$TO"
		printf '"state":"%s","current":%s,"steps":[' "$state" "$current"
		awk -F'|' 'BEGIN { c = "" } {
			gsub(/["\\]/, "", $5)
			printf "%s{\"state\":\"%s\"", c, $1
			if ($2 != "") printf ",\"service\":\"%s\"", $2
			printf ",\"started\":\"%s\"", $3
			if ($4 != "") printf ",\"ended\":\"%s\"", $4
			if ($5 != "") printf ",\"note\":\"%s\"", $5
			printf "}"; c = ","
		}' "$d/steps" 2>/dev/null
		printf '],'
		[ -z "$code" ] || printf '"code":"%s",' "$code"
		[ -z "$error" ] || printf '"error":"%s",' "$(js "$error")"
		printf '"started":"%s","updated":"%s",' "$started" "$(date -u +%Y-%m-%dT%H:%M:%SZ)"
		[ -z "$ended" ] || printf '"ended":"%s",' "$ended"
		printf '"unit":"%s","helper":"%s"}\n' "$unit" "$helper"
	} >"$s.tmp" 2>/dev/null
	# Only a whole file takes the place of the last one (a full disk cuts it).
	if [ "$(tail -c 2 "$s.tmp" 2>/dev/null)" = "}" ] && sync "$s.tmp" 2>/dev/null; then
		mv -f "$s.tmp" "$s"
		sync "$e" 2>/dev/null
	else
		rm -f "$s.tmp"
		say "state.json could not be written"
	fi
}

finish() { # STATE CODE ERROR
	end_step "${3-}"
	state=$1 code=$2 error=$3
	ended=$(date -u +%Y-%m-%dT%H:%M:%SZ)
	write_state
	# The end stays with the deployment too: the next one on this host
	# writes state.json before ferrybox may have read this one's end.
	cp "$e/state.json" "$d/end.json.tmp" 2>/dev/null && mv -f "$d/end.json.tmp" "$d/end.json"
	say "== end: $state${code:+ ($code)}${error:+: $error}"
	tidy
	exit 0
}

# Going back, a stop asked for is not seen: there is nothing left to stop.
asked_to_stop() { [ -z "$going_back" ] && [ -e "$d/stop" ]; }

# Compose of one version or of the data. Nothing is fetched from git or an
# OCI registry by compose itself.
export COMPOSE_EXPERIMENTAL_GIT_REMOTE=0 COMPOSE_EXPERIMENTAL_OCI_REMOTE=0
dc_version() { n=$1; shift; docker compose -p "${app}_${env}_v$n" -f "$e/versions/$n/compose.yaml" "$@"; }
dc_data() { docker compose -p "$data" -f "$e/data/compose.yaml" "$@"; }

# watch SECONDS COMMAND...: runs a command (not a function) with a time
# limit, and looks at the stop file meanwhile. 0 when it ended well; 1 with
# $why when it failed or took too long; 2 when asked to stop.
watch() {
	w=$1 n=0
	shift
	"$@" &
	pid=$!
	while kill -0 "$pid" 2>/dev/null; do
		if asked_to_stop; then end_cmd "$pid"; why="stopped by the user"; return 2; fi
		if [ "$n" -ge "$w" ]; then end_cmd "$pid"; why="it took more than $w s"; return 1; fi
		n=$((n + 1))
		sleep 1
	done
	wait "$pid" && return 0
	why="it failed"
	return 1
}
end_cmd() { # PID: TERM, then KILL after 10 seconds
	kill "$1" 2>/dev/null
	k=0
	while kill -0 "$1" 2>/dev/null && [ $k -lt 10 ]; do sleep 1; k=$((k + 1)); done
	kill -9 "$1" 2>/dev/null
	wait "$1" 2>/dev/null
}
UP_SECONDS=$((HEALTH_SECONDS + STOP_SECONDS + 300))
# only_data V: version V has no services (an app of only data services, whose
# version file Go writes with "services": {}); nothing of it starts.
only_data() { grep -q '"services": {}' "$e/versions/$1/compose.yaml"; }
up_version() { only_data "$1" && return 0; watch "$UP_SECONDS" docker compose -p "${app}_${env}_v$1" -f "$e/versions/$1/compose.yaml" up -d --no-build --pull never; }

# wait_healthy PROJECT SECONDS: 0 when all its containers are healthy, or
# running with no health check (both for 3 seconds in a row), or jobs that
# ended with 0. 1 with $why when one stopped, keeps restarting or the time
# is up; 2 when asked to stop.
wait_healthy() {
	p=$1 t=$2 i=0 good=0 why="" base=""
	while :; do
		ids=$(docker ps -aq --filter "label=com.docker.compose.project=$p")
		if [ -z "$ids" ]; then why="no container of $p runs"; return 1; fi
		all=1
		for c in $ids; do
			set -- $(docker inspect --format '{{.State.Status}} {{if .State.Health}}{{.State.Health.Status}}{{else}}none{{end}} {{.State.ExitCode}} {{.RestartCount}} {{index .Config.Labels "com.phuzle.ferrybox.service"}}' "$c" 2>/dev/null) x x x x x
			st=$1 h=$2 ex=$3 rc=$4 svc=$5
			case " ${JOBS-} " in *" $svc "*) job=1 ;; *) job=0 ;; esac
			# Restarts count from the start of this wait, not over the
			# container's life.
			case $rc in '' | *[!0-9]*) rc=0 ;; esac
			b=$(printf '%s\n' $base | sed -n "s/^$c://p")
			[ -n "$b" ] || { b=$rc; base="$base $c:$rc"; }
			if [ $((rc - b)) -ge 2 ]; then why="$svc keeps restarting (exit $ex)"; return 1; fi
			case $st/$h in
			running/healthy) ;;
			running/none) [ "$rc" = "$b" ] || all=0 ;;
			exited/*)
				if [ $job = 1 ] && [ "$ex" = 0 ]; then :; else why="$svc stopped (exit $ex)"; return 1; fi ;;
			dead/*) why="$svc is dead"; return 1 ;;
			*) all=0 ;;
			esac
		done
		if [ $all = 1 ]; then good=$((good + 1)); else good=0; fi
		[ $good -lt 3 ] || return 0
		if asked_to_stop; then why="stopped by the user"; return 2; fi
		if [ $i -ge "$t" ]; then
			why="not healthy after $t s"
			for c in $ids; do
				set -- $(docker inspect --format '{{index .Config.Labels "com.phuzle.ferrybox.service"}} {{.State.Status}} {{if .State.Health}}{{.State.Health.Status}}{{end}}' "$c" 2>/dev/null) x x
				case $2/${3-} in running/healthy | running/ | running/x) ;; *) why="$1 not healthy after $t s"; break ;; esac
			done
			return 1
		fi
		i=$((i + 1))
		sleep 1
	done
}

# Caddy: the site of this environment, when ferrybox sent one. The old one
# is kept for the way back. Nothing to do without Caddy or a site.
caddy_reload() {
	docker exec fbx-caddy caddy reload --config /etc/caddy/Caddyfile --adapter caddyfile --address unix//run/caddy/admin.sock
}
caddy_uncut() { # under Caddy's lock: a load cut off (a ".old" folder left) is undone first, as ferrybox's own loads do
	[ -d $top/caddy/.old ] || return 0
	rm -rf $top/caddy/.cut
	if [ -d $top/caddy/sites ]; then mv $top/caddy/sites $top/caddy/.cut || return 1; fi
	mv $top/caddy/.old $top/caddy/sites && rm -rf $top/caddy/.cut
}
caddy_site() { # FILE: put FILE in place and load it; "" takes the site away
	[ -d $top/caddy/sites ] || [ -d $top/caddy/.old ] || return 0
	site=$top/caddy/sites/$app.$env.caddy
	(
		flock -w 60 8 || exit 1
		caddy_uncut || exit 1
		# A file that did not arrive whole (a full disk) is a failure: the
		# old site must not pass for the new one.
		if [ -n "$1" ]; then
			cp "$1" "$site.new" && chmod 600 "$site.new" && mv -f "$site.new" "$site" || { rm -f "$site.new"; exit 1; }
		else
			rm -f "$site" || exit 1
		fi
		caddy_reload
	) 8>$top/caddy/.lock
}
caddy_join() { # Caddy reaches the environment's containers by name
	[ -f "$d/site.caddy" ] || return 0
	docker inspect fbx-caddy >/dev/null 2>&1 || return 0
	docker inspect --format '{{range $k, $v := .NetworkSettings.Networks}}{{$k}} {{end}}' fbx-caddy 2>/dev/null | tr ' ' '\n' | grep -qx "$net" && return 0
	docker network connect "$net" fbx-caddy >/dev/null
}
caddy_keep() { # before anything stops: the site that serves now, for the way back
	[ -f "$d/site.caddy" ] || return 0
	[ -d $top/caddy/sites ] || return 0
	[ -e "$d/site.old.caddy" ] || [ -e "$d/site.none" ] && return 0
	if [ -f "$top/caddy/sites/$app.$env.caddy" ]; then
		cp "$top/caddy/sites/$app.$env.caddy" "$d/site.old.caddy"
	else
		: >"$d/site.none"
	fi
}
caddy_new() {
	[ -f "$d/site.caddy" ] || return 0
	[ -d $top/caddy/sites ] || return 0
	caddy_keep || return 1
	caddy_site "$d/site.caddy"
}
caddy_old() { # the kept site again; nothing when none was kept (Caddy was never changed)
	if [ "${mode-}" = back ]; then
		# A later run: the kept file is stale (domains and passwords may have
		# changed since). Only the site ferrybox built from its record for
		# FROM goes in; without one, the site stays as it is. Back from a
		# first deployment nothing serves: its site goes.
		if [ -f "$d/site.back.caddy" ]; then caddy_site "$d/site.back.caddy"; return; fi
		if [ "$FROM" = 0 ] && { [ -f "$top/caddy/sites/$app.$env.caddy" ] || [ -f "$top/caddy/.old/$app.$env.caddy" ]; }; then caddy_site ""; fi
		return
	fi
	[ -f "$d/site.caddy" ] || return 0
	if [ -f "$d/site.old.caddy" ]; then caddy_site "$d/site.old.caddy"; elif [ -e "$d/site.none" ]; then caddy_site ""; fi
}

set_current() { # N
	if [ "$1" = 0 ]; then rm -f "$e/current"; else
		ln -sfn "$VERSIONS/$1" "$e/current.new" && mv -fT "$e/current.new" "$e/current"
	fi
	current=$1
}
VERSIONS=versions

# The last few versions and deployments stay; images are left alone.
tidy() {
	keep=$KEEP_VERSIONS
	for v in $(ls "$e/versions" 2>/dev/null | grep -E '^[0-9]+$' | sort -n | head -n "-$keep"); do
		[ "$v" = "$current" ] || [ "$v" = "$FROM" ] || [ "$v" = "$TO" ] || rm -rf "${e:?}/versions/$v"
	done
	for o in $(ls "$e/deployments" 2>/dev/null | grep -E '^[0-9]+$' | sort -n | head -n "-$KEEP_DEPLOYMENTS"); do
		[ "$o" = "$id" ] || rm -rf "${e:?}/deployments/$o"
	done
}

ours() { # KIND NAME: what Docker has of that name carries this environment's labels
	[ "$(docker "$1" inspect --format "{{index .Labels \"$L_APP\"}}/{{index .Labels \"$L_ENV\"}}" "$2" 2>/dev/null)" = "$app/$env" ]
}

# bring_back: the old version runs again, or broken.
# went_back only when the new version is down, Caddy has the old site and the
# old version is healthy; otherwise broken.
bring_back() { # CODE WHY
	going_back=1
	say "going back to version $FROM: $2"
	problem=""
	if [ -f "$e/versions/$TO/compose.yaml" ]; then
		dc_version "$TO" down --timeout "$STOP_SECONDS" || problem="version $TO could not be taken down"
	fi
	# The old site (or none, for a first deployment) goes back first: a site
	# Caddy refused must not stay to break every later reload on the host.
	caddy_old || problem="${problem:+$problem; }Caddy did not take the old site"
	if [ "$FROM" = 0 ]; then
		set_current 0
		[ -z "$problem" ] || finish broken back_failed "$2; $problem"
		finish stopped "$1" "$2"
	fi
	if up_version "$FROM" && { only_data "$FROM" || wait_healthy "$old" "$HEALTH_SECONDS"; }; then
		set_current "$FROM"
		[ -z "$problem" ] || finish broken back_failed "$2; version $FROM runs again, but $problem"
		finish went_back "$1" "$2"
	fi
	finish broken back_failed "$2; going back failed too: $why${problem:+; $problem}"
}

# --- start ---

say "ferrybox apps helper, $mode of deployment $id ($run): version $FROM to $TO, $helper"
if ! grep -q "\"id\" *: *\"$OWNER\"" $top/owner 2>/dev/null; then
	say "this host is managed by another ferrybox (or by none): nothing done"
	exit 1
fi
: >>"$d/steps"

exec 9>$top/apps/.lock
while ! flock -w 5 9; do
	if asked_to_stop; then step checking; finish stopped by_user "stopped by the user while waiting for the host"; fi
	say "waiting for another deployment on this host"
done

read_current
if [ "$mode" = back ]; then
	# Only the environment's newest deployment that began (has steps) may go
	# back: an older one would undo what came after it. One that never got
	# the lock changed nothing and does not count. Nothing is written then.
	newest=""
	for o in $(ls "$e/deployments" 2>/dev/null | grep -E '^[0-9]+$' | sort -n); do
		[ "$o" = "$id" ] || [ -s "$e/deployments/$o/steps" ] && newest=$o
	done
	if [ "$newest" != "$id" ]; then
		say "deployment $newest came after this one: nothing done"
		exit 1
	fi
	step switching
	bring_back by_user "brought back by the user"
fi
# A launch that comes late (its answer lost, then stopped by the user) after
# a newer deployment of the environment began does nothing: whatever that
# one did, live or gone back, came after this plan.
for o in $(ls "$e/deployments" 2>/dev/null | grep -E '^[0-9]+$'); do
	if [ "$o" -gt "$id" ] && [ -s "$e/deployments/$o/steps" ]; then
		step checking
		finish stopped replaced "deployment $o began after this one on this host: plan again"
	fi
done
# A deployment planned from another version than the one live now is not
# what was planned.
if [ "$current" != "$FROM" ]; then
	step checking
	finish stopped replaced "version $current is live on this host, not $FROM: plan again"
fi

step checking
asked_to_stop && finish stopped by_user "stopped by the user"
docker info >/dev/null 2>&1 || finish stopped no_host "Docker does not answer on this host"
dir=$(docker info --format '{{.DockerRootDir}}' 2>/dev/null)
free=$(df -Pk "${dir:-/var/lib/docker}" 2>/dev/null | awk 'NR == 2 { print $4 }')
case $free in '' | *[!0-9]*) free=0 ;; esac
[ $((free / 1024)) -ge $((DISK_NEEDED / 1048576)) ] || finish stopped no_room "$((free / 1024)) MB free on the disk; $((DISK_NEEDED / 1048576)) MB needed"
mem=$(awk '/^MemAvailable:/ { print $2 }' /proc/meminfo)
case $mem in '' | *[!0-9]*) mem=0 ;; esac
[ $((mem / 1024)) -ge $((MEM_NEEDED / 1048576)) ] || finish stopped no_room "$((mem / 1024)) MB of memory free; $((MEM_NEEDED / 1048576)) MB needed"
if docker network inspect "$net" >/dev/null 2>&1; then
	ours network "$net" || finish stopped other_owner "the network $net is not ferrybox's"
fi
for v in $VOLUMES; do
	if docker volume inspect "${app}_${env}_$v" >/dev/null 2>&1; then
		ours volume "${app}_${env}_$v" || finish stopped other_owner "the volume ${app}_${env}_$v is not ferrybox's"
	fi
done
# docker compose must take ferrybox's copy, before anything stops.
if ! out=$(dc_version "$TO" config -q 2>&1); then
	finish stopped "" "docker compose does not take version $TO: $(printf '%s' "$out" | tail -n 1)"
fi
if [ -f "$e/data/compose.yaml" ] && ! out=$(dc_data config -q 2>&1); then
	finish stopped "" "docker compose does not take the data services: $(printf '%s' "$out" | tail -n 1)"
fi
end_step

step fetching
if [ "${LOGIN:-}" = 1 ]; then
	n=0
	until [ -f "$login/config.json" ]; do
		asked_to_stop && finish stopped by_user "stopped by the user"
		n=$((n + 1))
		[ "$n" -le 30 ] || finish stopped pull "the image login did not reach this host: deploy again"
		sleep 1
	done
	export DOCKER_CONFIG="$login"
fi
for img in $IMAGES; do
	asked_to_stop && finish stopped by_user "stopped by the user"
	say "pull $img"
	watch 1800 docker pull -q "$img"
	case $? in 0) ;; 2) finish stopped by_user "stopped by the user" ;; *) finish stopped pull "could not fetch $img: $why" ;; esac
done
drop_login
docker network inspect "$net" >/dev/null 2>&1 || docker network create --label "$L_APP=$app" --label "$L_ENV=$env" "$net" >/dev/null ||
	finish stopped "" "could not make the network $net"
caddy_join || finish stopped "" "Caddy could not join the network $net"
for v in $VOLUMES; do
	docker volume inspect "${app}_${env}_$v" >/dev/null 2>&1 || docker volume create --label "$L_APP=$app" --label "$L_ENV=$env" "${app}_${env}_$v" >/dev/null ||
		finish stopped "" "could not make the volume ${app}_${env}_$v"
done
if [ -f "$e/data/compose.yaml" ]; then
	say "data services"
	watch "$UP_SECONDS" docker compose -p "$data" -f "$e/data/compose.yaml" up -d --no-build --pull never
	case $? in 0) ;; 2) finish stopped by_user "stopped by the user" ;; *) finish stopped health "the data services did not start: $why" ;; esac
	wait_healthy "$data" "$HEALTH_SECONDS"
	case $? in 0) ;; 2) finish stopped by_user "stopped by the user" ;; *) finish stopped health "data: $why" ;; esac
fi
end_step
asked_to_stop && finish stopped by_user "stopped by the user"

# In this round every update has a short gap: stop the old version, start
# the new one, wait for its health, and bring the old one back if that fails.
step switching
caddy_keep || finish stopped "" "the site Caddy serves now could not be kept"
if [ "$FROM" != 0 ] && [ -f "$e/versions/$FROM/compose.yaml" ]; then
	say "stop version $FROM"
	dc_version "$FROM" stop --timeout "$STOP_SECONDS" || bring_back health "the old version did not stop"
fi
# Any other version of this environment still running (one left half-started
# by a helper that was stopped) stops too; data services carry no version.
for c in $(docker ps -q --filter "label=$L_APP=$app" --filter "label=$L_ENV=$env"); do
	v=$(docker inspect --format '{{index .Config.Labels "com.phuzle.ferrybox.version"}}' "$c" 2>/dev/null)
	[ -z "$v" ] || [ "$v" = "$TO" ] || [ "$v" = "<no value>" ] || {
		say "stop container $c of version $v"
		docker stop -t "$STOP_SECONDS" "$c" >/dev/null || bring_back health "a container of version $v did not stop"
	}
done
say "start version $TO"
up_version "$TO"
case $? in 0) ;; 2) bring_back by_user "stopped by the user" ;; *) bring_back health "version $TO did not start: $why" ;; esac
r=0
only_data "$TO" || {
	wait_healthy "$new" "$HEALTH_SECONDS"
	r=$?
}
if [ $r != 0 ]; then
	dc_version "$TO" logs --no-color --tail 40 2>&1 | sed 's/^/  | /'
	if [ $r = 2 ]; then bring_back by_user "stopped by the user"; fi
	bring_back health "version $TO: $why"
fi
caddy_new || bring_back health "Caddy did not take the new site"
set_current "$TO"
if [ "$FROM" != 0 ] && [ -f "$e/versions/$FROM/compose.yaml" ]; then
	dc_version "$FROM" down --timeout "$STOP_SECONDS" || say "the old containers could not all be removed"
fi
finish live "" ""
