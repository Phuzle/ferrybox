# A small stand-in for a new server: systemd and sshd, as a provider's image has them.
ARG BASE
FROM ${BASE}
RUN export DEBIAN_FRONTEND=noninteractive \
	&& rm -f /usr/sbin/policy-rc.d /etc/apt/apt.conf.d/docker-* /etc/dpkg/dpkg.cfg.d/excludes \
	&& apt-get update -q \
	&& apt-get install -y -q --no-install-recommends systemd systemd-sysv dbus openssh-server openssh-client \
		sudo iproute2 procps hostname ufw unattended-upgrades tzdata ca-certificates curl gpg cron \
	&& systemctl set-default multi-user.target \
	&& systemctl mask systemd-logind.service getty.target console-getty.service systemd-resolved.service \
	&& mkdir -p /root/.ssh && chmod 700 /root/.ssh
STOPSIGNAL SIGRTMIN+3
CMD ["/sbin/init"]
