#!/bin/sh
# Installs Docker Engine from Docker's own repository, as
# https://docs.docker.com/engine/install/ describes.
here=$(dirname -- "$0")
. "$here/lib/common.sh"
. "$here/lib/apt.sh"

if sh "$here/check.sh"; then exit 0; fi
for package in docker.io docker-compose docker-compose-v2 docker-buildx podman-docker containerd runc; do
	! installed "$package" || fail "The system's own package $package is installed, and Docker's packages can't be next to it. Remove it first (sudo apt remove $package; that stops its containers)."
done

# The fingerprint: checked on 2026-12-25 against Docker's install guide, which
# printed it until 2021 (github.com/docker/docs, engine/install/ubuntu.md at
# be718ce24184), and against the key that both addresses serve today.
apt_repo docker "https://download.docker.com/linux/$os_id/gpg" 9DC858229FC7DD38854AE2D88D81803C0EBFCD88 \
	"https://download.docker.com/linux/$os_id $(. /etc/os-release && echo "$VERSION_CODENAME") stable"
say "Installing Docker"
apt_install docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin
systemctl enable --now docker.service
systemctl is-active --quiet docker.service || fail "Docker is installed but does not run (journalctl -u docker)."
say "Docker runs: $(docker --version)"
