# ghcr.io/phuzle/ferrybox: ferrybox serve, for a Linux server that receives and
# pulls backups. Nothing is compiled here: scripts/build-image.sh lays out the
# release's own Linux binaries as the build context (linux/<arch>/ferrybox).
#
# How to run it, and why the dashboard's port cannot be published: README.md.
FROM alpine:3.25@sha256:deacde40308b959536d03736c06b3d40e090189155a25fe244ec5c606cf9dc2e

# openssh-client: ferrybox runs ssh for backups it pulls, tunnels and checks.
# tini: process 1 has to reap what a killed ssh leaves behind.
# tzdata: schedules follow $TZ. ca-certificates: the check for new releases.
#
# The home folder is the volume, because ssh and ferrybox keep state next to
# each other there: ~/ferrybox (backups, keys, settings) and ~/.ssh. ssh finds
# it in /etc/passwd, not in $HOME, so the user has to exist: a different
# `docker run --user` does not work.
RUN apk add --no-cache ca-certificates openssh-client-default tini tzdata \
 && addgroup -g 10001 ferrybox \
 && adduser -D -u 10001 -G ferrybox -h /data ferrybox \
 && chmod 700 /data

ARG TARGETPLATFORM
COPY LICENSE /usr/share/licenses/ferrybox/LICENSE
COPY --chmod=755 ${TARGETPLATFORM}/ferrybox /usr/local/bin/ferrybox

USER ferrybox
WORKDIR /data
VOLUME /data

# Asks the daemon over its socket, as the CLI does.
HEALTHCHECK --interval=30s --timeout=10s --start-period=60s --start-interval=2s \
  CMD ["ferrybox", "status"]

ENTRYPOINT ["/sbin/tini", "--", "ferrybox"]
CMD ["serve"]

ARG VERSION
ARG REVISION
LABEL org.opencontainers.image.title="ferrybox" \
      org.opencontainers.image.description="Keys, SSH hosts and backups on your own machine" \
      org.opencontainers.image.source="https://github.com/Phuzle/ferrybox" \
      org.opencontainers.image.licenses="AGPL-3.0-only" \
      org.opencontainers.image.version="$VERSION" \
      org.opencontainers.image.revision="$REVISION"
