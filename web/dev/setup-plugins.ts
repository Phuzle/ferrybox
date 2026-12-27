// The mock's plugins: the base steps and first addons of plugins/, with
// scripts short enough to read. The real ones are in the binary.

import type { Plugin } from "../src/lib/server-setup"

// hashOf is a short, stable name for a text (FNV-1a); no security here.
export function hashOf(s: string): string {
  let h = 0x811c9dc5
  for (const c of new TextEncoder().encode(s))
    h = Math.imul(h ^ c, 0x01000193) >>> 0
  return h.toString(16).padStart(8, "0")
}

const head = "#!/bin/sh\nset -eu\nexport DEBIAN_FRONTEND=noninteractive\n"
const apt = "apt-get -o DPkg::Lock::Timeout=300 -y"
const both = ["ubuntu", "debian"]

type Def = Omit<
  Plugin,
  "version" | "os" | "hash" | "files" | "base" | "optional" | "guarded"
> & {
  base?: boolean
  optional?: boolean
  guarded?: boolean
  check: string
  install: string
}

const make = ({
  check,
  install,
  base = false,
  optional = !base,
  guarded = false,
  ...p
}: Def): Plugin => {
  const plugin = { ...p, version: "1", os: both, base, optional, guarded }
  return {
    needs: [],
    conflicts: [],
    ports: [],
    inputs: [],
    notes: [],
    ...plugin,
    hash: hashOf(check + install),
    files: [
      { name: "plugin.json", text: `${JSON.stringify(plugin, null, 2)}\n` },
      {
        name: "check.sh",
        text: `#!/bin/sh\n# Exit 0: done already. Changes nothing.\n${check}`,
      },
      { name: "install.sh", text: head + install },
    ],
  }
}

export const plugins: Plugin[] = [
  make({
    id: "updates",
    name: "Updates",
    summary: "Installs all updates the system has waiting.",
    base: true,
    check: `[ "$(apt-get -s upgrade | grep -c '^Inst')" -eq 0 ]\n`,
    install: `${apt} update\n${apt} upgrade\n`,
  }),
  make({
    id: "user",
    name: "Login user",
    summary: "Makes a user of your own to log in as, instead of root.",
    base: true,
    inputs: [
      {
        id: "name",
        label: "User name",
        kind: "text",
        required: true,
        default: "deploy",
        options: [],
        help: "",
      },
      {
        id: "public_key",
        label: "Public key",
        kind: "text",
        required: true,
        default: "",
        options: [],
        help: "",
      },
    ],
    notes: [
      "This user can run everything as root without a password, because the account has none: only your key gets in.",
    ],
    check: `id "$FB_NAME" >/dev/null 2>&1 || exit 1\ngrep -qxF "$FB_PUBLIC_KEY" "/home/$FB_NAME/.ssh/authorized_keys"\n`,
    install: `id "$FB_NAME" >/dev/null 2>&1 || useradd --create-home --shell /bin/bash "$FB_NAME"\ninstall -d -m 700 -o "$FB_NAME" -g "$FB_NAME" "/home/$FB_NAME/.ssh"\nkeys="/home/$FB_NAME/.ssh/authorized_keys"\ngrep -qxF "$FB_PUBLIC_KEY" "$keys" 2>/dev/null || printf '%s\\n' "$FB_PUBLIC_KEY" >> "$keys"\nchown "$FB_NAME:$FB_NAME" "$keys"\nchmod 600 "$keys"\n\ntmp=$(mktemp)\nprintf '%s ALL=(ALL) NOPASSWD:ALL\\n' "$FB_NAME" > "$tmp"\nvisudo -c -f "$tmp"\ninstall -m 440 "$tmp" /etc/sudoers.d/90-ferrybox\nrm -f "$tmp"\n`,
  }),
  make({
    id: "firewall",
    name: "Firewall",
    summary: "Closes every port except SSH, with ufw. Rules you have stay.",
    base: true,
    guarded: true,
    check: `ufw status | grep -q '^Status: active'\n`,
    install: `command -v ufw >/dev/null || ${apt} install ufw\nfor port in $(sshd -T | awk '$1 == "port" { print $2 }'); do\n  ufw allow "$port/tcp"\ndone\nufw --force enable\n`,
  }),
  make({
    id: "sshd",
    name: "SSH login",
    summary: "Turns off root login and passwords, so that only keys get in.",
    base: true,
    guarded: true,
    check: `sshd -T | grep -qx 'permitrootlogin no' || exit 1\nsshd -T | grep -qx 'passwordauthentication no'\n`,
    install: `cat > /etc/ssh/sshd_config.d/00-ferrybox.conf <<'CONF'\nPermitRootLogin no\nPasswordAuthentication no\nKbdInteractiveAuthentication no\nCONF\nsshd -t\nsystemctl reload ssh\nsshd -T | grep -qx 'permitrootlogin no'\n`,
  }),
  make({
    id: "auto-updates",
    name: "Automatic updates",
    summary: "Installs security updates by itself, each night.",
    base: true,
    check: `systemctl is-enabled --quiet unattended-upgrades\n`,
    install: `${apt} install unattended-upgrades\nsystemctl enable --now unattended-upgrades\n`,
  }),
  make({
    id: "swap",
    name: "Swap",
    summary:
      "Adds disk space to use when the memory is full. Good for small servers.",
    base: true,
    optional: true,
    inputs: [
      {
        id: "size",
        label: "Size",
        kind: "select",
        required: true,
        default: "2G",
        options: ["1G", "2G", "4G", "8G"],
        help: "",
      },
    ],
    check: `[ "$(swapon --show --noheadings | wc -l)" -gt 0 ]\n`,
    install: `fallocate -l "$FB_SIZE" /swapfile\nchmod 600 /swapfile\nmkswap /swapfile\nswapon /swapfile\ngrep -q '^/swapfile ' /etc/fstab || echo '/swapfile none swap sw 0 0' >> /etc/fstab\n`,
  }),
  make({
    id: "hostname",
    name: "Host name",
    summary: "Gives the server a name of its own.",
    base: true,
    optional: true,
    inputs: [
      {
        id: "hostname",
        label: "Host name",
        kind: "host",
        required: true,
        default: "",
        options: [],
        help: "",
      },
    ],
    check: `[ "$(hostname)" = "$FB_HOSTNAME" ]\n`,
    install: `hostnamectl set-hostname "$FB_HOSTNAME"\n`,
  }),
  make({
    id: "timezone",
    name: "Time zone",
    summary: "Sets the clock that logs and timers use.",
    base: true,
    optional: true,
    inputs: [
      {
        id: "timezone",
        label: "Time zone",
        kind: "text",
        required: true,
        default: "",
        options: [],
        help: "",
      },
    ],
    check: `[ "$(timedatectl show -p Timezone --value)" = "$FB_TIMEZONE" ]\n`,
    install: `timedatectl set-timezone "$FB_TIMEZONE"\n`,
  }),
  make({
    id: "docker",
    name: "Docker",
    summary: "Runs apps in containers, with Compose.",
    trusts: "Docker's apt repository (download.docker.com)",
    notes: [
      "A port that a container publishes is open to the internet, past the firewall.",
    ],
    check: `command -v docker >/dev/null || exit 1\nsystemctl is-active --quiet docker\n`,
    install: `install -d -m 755 /etc/apt/keyrings\nkey=/etc/apt/keyrings/docker.asc\ncurl -fsSL "https://download.docker.com/linux/$FB_OS/gpg" -o "$key"\ngpg --show-keys --with-colons "$key" | grep -q '^fpr:.*9DC858229FC7DD38854AE2D88D81803C0EBFCD88:'\necho "deb [signed-by=$key] https://download.docker.com/linux/$FB_OS $FB_CODENAME stable" > /etc/apt/sources.list.d/docker.list\n${apt} update\n${apt} install docker-ce docker-ce-cli containerd.io docker-buildx-plugin docker-compose-plugin\nsystemctl enable --now docker\n`,
  }),
  make({
    id: "caddy",
    name: "Caddy",
    summary: "A web server that gets and renews its HTTPS certificates itself.",
    ports: [
      { port: 80, proto: "tcp", why: "web" },
      { port: 443, proto: "tcp", why: "secure web" },
    ],
    inputs: [
      {
        id: "domain",
        label: "Domain",
        kind: "host",
        required: false,
        default: "",
        options: [],
        help: "It must point to this server already.",
      },
      {
        id: "email",
        label: "Email",
        kind: "email",
        required: false,
        default: "",
        options: [],
        help: "For certificate trouble.",
      },
    ],
    conflicts: ["traefik", "dokploy", "coolify"],
    trusts: "Caddy's apt repository (dl.cloudsmith.io)",
    check: `systemctl is-active --quiet caddy\n`,
    install: `${apt} install caddy\nufw allow 80/tcp\nufw allow 443/tcp\nsystemctl enable --now caddy\n`,
  }),
  make({
    id: "tailscale",
    name: "Tailscale",
    summary: "Puts the server in your private network.",
    ports: [{ port: 41641, proto: "udp", why: "direct connections" }],
    trusts: "Tailscale's apt repository (pkgs.tailscale.com)",
    notes: ["You sign in yourself at the end: ferrybox shows the link."],
    check: `tailscale status >/dev/null 2>&1\n`,
    install: `${apt} install tailscale\nsystemctl enable --now tailscaled\nurl=$(tailscale up --json --timeout=5s | sed -n 's/.*"AuthURL": "\\(.*\\)".*/\\1/p')\necho "FERRYBOX_FACT login_url=$url"\n`,
  }),
  make({
    id: "node-pm2",
    name: "Node and pm2",
    summary: "Runs JavaScript apps, and starts them again after a restart.",
    needs: ["user"],
    inputs: [
      {
        id: "version",
        label: "Node version",
        kind: "select",
        required: true,
        default: "24",
        options: ["22", "24"],
        help: "",
      },
    ],
    trusts: "NodeSource's apt repository (deb.nodesource.com)",
    check: `node --version | grep -q "^v$FB_VERSION\\."\n`,
    install: `${apt} install nodejs\nnpm install --global pm2\nsu - "$FB_USER" -c 'pm2 startup systemd'\n`,
  }),
  make({
    id: "traefik",
    name: "Traefik",
    summary: "Sends web traffic to your containers.",
    needs: ["docker"],
    conflicts: ["caddy", "dokploy", "coolify"],
    ports: [
      { port: 80, proto: "tcp", why: "web" },
      { port: 443, proto: "tcp", why: "secure web" },
    ],
    trusts: "Traefik's image on Docker Hub",
    check: `docker inspect traefik >/dev/null 2>&1\n`,
    install: `docker run -d --name traefik --restart unless-stopped -p 80:80 -p 443:443 traefik:v3\n`,
  }),
  make({
    id: "dokploy",
    name: "Dokploy",
    summary: "Runs your apps and databases from a web page of its own.",
    needs: ["docker"],
    conflicts: ["caddy", "traefik", "coolify"],
    ports: [
      { port: 80, proto: "tcp", why: "your apps and certificates" },
      { port: 443, proto: "tcp", why: "your apps over HTTPS" },
      { port: 443, proto: "udp", why: "your apps over HTTP/3" },
    ],
    inputs: [
      {
        id: "public",
        label: "Open the admin page to the internet",
        kind: "bool",
        required: false,
        default: "false",
        options: [],
        help: "Port 3000. Off: only a ferrybox tunnel reaches it. The first visitor becomes the admin",
      },
    ],
    trusts:
      "Dokploy 0.32.0 and Traefik 3.8.3, exactly the versions that ferrybox knows (checksums). Not checked: PostgreSQL 16, the newest one on Docker Hub (postgres:16)",
    notes: [
      "Whoever opens the admin page first becomes its admin: make the first account as soon as the setup ends",
      "The admin page (port 3000) is closed from outside unless you choose otherwise. A ferrybox tunnel gets you there",
      "Needs 2 GB of memory, 15 GB of free disk, free ports 80, 443 and 3000, and a Docker that nothing else uses",
    ],
    check: `docker ps -q --filter label=com.docker.swarm.service.name=dokploy | grep -q .\n`,
    install: `curl -fsSLo install.sh "$URL"\necho "$SHA256  install.sh" | sha256sum -c\nsh install.sh\n`,
  }),
  make({
    id: "coolify",
    name: "Coolify",
    summary:
      "Runs your apps, databases and ready-made services from a web page of its own.",
    needs: ["docker"],
    conflicts: ["caddy", "traefik", "dokploy"],
    ports: [
      { port: 80, proto: "tcp", why: "your apps and certificates" },
      { port: 443, proto: "tcp", why: "your apps over HTTPS" },
      { port: 443, proto: "udp", why: "your apps over HTTP/3" },
    ],
    inputs: [
      {
        id: "auto_update",
        label: "Let Coolify update itself",
        kind: "bool",
        required: false,
        default: "true",
        options: [],
        help: "New versions come from Coolify's own server, and ferrybox does not check them",
      },
      {
        id: "public",
        label: "Open the admin page to the internet",
        kind: "bool",
        required: false,
        default: "false",
        options: [],
        help: "Ports 8000, 6001 and 6002. Off: only a ferrybox tunnel reaches it. The first visitor becomes the admin",
      },
    ],
    trusts:
      "Coolify 4.7.13 with PostgreSQL 15 and Redis 7, exactly the versions that ferrybox knows (checksums). Not checked: its web server from Docker Hub, and later versions, which Coolify gets from its own server and installs as root by itself",
    notes: [
      "Whoever opens the admin page first becomes its admin: make the first account as soon as the setup ends",
      "The admin page (port 8000) is closed from outside unless you choose otherwise. A ferrybox tunnel gets you there",
      "Needs 2 GB of memory, 10 GB of free disk, free ports 80, 443, 8000, 6001 and 6002, and a Docker that nothing else uses",
      "Coolify gets an SSH key to this server, with all rights: whoever controls Coolify controls the server",
      "Changes Docker's settings (/etc/docker/daemon.json, what is there stays) and restarts Docker",
    ],
    check: `docker inspect -f '{{.State.Running}}' coolify | grep -q true\n`,
    install: `docker compose -f /data/coolify/source/docker-compose.yml up -d\n`,
  }),
]
