#!/bin/sh
# Checks a container image as a server would run it: the version, a user that
# is not root, serving, health, a clean stop, and a volume that carries over.
#
#   scripts/test-image.sh ferrybox:test 0.4.0
#
# No port is published and the host's network is not used. It removes the
# containers and the volume it made.
set -eu

image=${1:?usage: scripts/test-image.sh IMAGE VERSION}
version=${2:?usage: scripts/test-image.sh IMAGE VERSION}
name=ferrybox-image-test-$$
trap 'docker rm -f "$name" >/dev/null 2>&1 || true; docker volume rm "$name" >/dev/null 2>&1 || true' EXIT

fail() {
  echo "FAIL: $1" >&2
  docker logs "$name" 2>&1 | tail -n 40 >&2 || true
  exit 1
}
same() { # what, got, want
  [ "$2" = "$3" ] || fail "$1 is \"$2\", not \"$3\""
  echo "ok    $1: $2"
}
label() { docker inspect -f "{{index .Config.Labels \"org.opencontainers.image.$1\"}}" "$image"; }
healthy() {
  for _ in $(seq 60); do
    [ "$(docker inspect -f '{{.State.Health.Status}}' "$name")" = healthy ] && return
    sleep 1
  done
  docker inspect -f '{{json .State.Health}}' "$name" >&2
  fail "not healthy after a minute"
}
get() { docker exec "$name" wget -q -T 5 -O /dev/null "$1"; }

same version "$(docker run --rm "$image" version --short)" "$version"
same namespace "$(docker run --rm "$image" version -namespace)" ferrybox
same user "$(docker run --rm --entrypoint id "$image" -u)" 10001
same "label version" "$(label version)" "$version"
same "label source" "$(label source)" https://github.com/Phuzle/ferrybox
same "label licenses" "$(label licenses)" AGPL-3.0-only
[ -n "$(label revision)" ] || fail "no revision label"
docker run --rm --entrypoint ssh "$image" -V

# With the README's options, and a read-only system on top.
docker run -d --name "$name" --stop-timeout 25 --cap-drop ALL --security-opt no-new-privileges \
  --read-only --tmpfs /tmp -v "$name:/data" "$image" >/dev/null
healthy
docker exec "$name" ferrybox status
get http://127.0.0.1:7319/ || fail "the dashboard does not answer"
echo "ok    the dashboard answers inside the container"

# The dashboard is loopback only, in a container too.
ip=$(docker inspect -f '{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}' "$name")
if get "http://$ip:7319/" 2>/dev/null; then
  fail "the dashboard answers on $ip, not on loopback only"
fi
echo "ok    the dashboard does not answer on $ip"
same "workspace mode" "$(docker exec "$name" stat -c '%a %u' /data/ferrybox)" "700 10001"

docker stop "$name" >/dev/null
same "exit code after docker stop" "$(docker inspect -f '{{.State.ExitCode}}' "$name")" 0
docker logs "$name" 2>&1 | grep -q 'msg=stopped' || fail "it did not shut down by itself"

# A new container on the same volume, after a stop and after a crash.
docker rm "$name" >/dev/null
docker run -d --name "$name" -v "$name:/data" "$image" >/dev/null
healthy
docker kill "$name" >/dev/null
docker start "$name" >/dev/null
healthy
echo "ok    starts again on the same volume, also after a kill"
