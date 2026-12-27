<div align="center">

<img src="docs/assets/logo.svg" width="96" height="96" alt="ferrybox logo: a box on the water">

# ferrybox

**Your SSH keys, your hosts and your backups, in one app that runs on your own machine.**

[![CI](https://github.com/Phuzle/ferrybox/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/Phuzle/ferrybox/actions/workflows/ci.yml)
[![License: AGPL-3.0](https://img.shields.io/badge/license-AGPL--3.0-0d9488)](LICENSE)
[![Go](https://img.shields.io/github/go-mod/go-version/Phuzle/ferrybox?color=0d9488)](go.mod)
![Platforms](https://img.shields.io/badge/platforms-macOS%20%7C%20Linux-71717a)
[![Release](https://img.shields.io/github/v/release/Phuzle/ferrybox?color=0d9488)](https://github.com/Phuzle/ferrybox/releases)

[Install](#install) · [Quick start](#quick-start) · [Features](#features) · [How it works](#how-it-works) · [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md)

</div>

---

> [!IMPORTANT]
> **ferrybox is at v0.4.** It covers Keys, Hosts, server setup, terminals, Tunnels, Docker, AWS (SSO sign-in, databases,
> EKS clusters and kubectl, AWS keys in the Keychain), Sync in the dashboard and the CLI, a timeline, self-upgrade and
> notifications. The menu bar app comes later. Every change is security-reviewed before it lands. Expect breaking
> changes until v1.0. See [Status](#status) for what works today.

## Why

Your SSH setup is scattered: private keys sit as plain files in `~/.ssh`, hosts live in a config file you edit by
hand, tunnels are commands you retype, and backups of the apps on your servers need a bucket somewhere in the cloud.

ferrybox brings those together in one small daemon on your Mac (or Linux box), with a CLI, a local dashboard and,
soon, a menu bar app. Nothing it writes locks you in: plain `ssh <host>` keeps working without it.

## Features

<table>
<tr>
<td width="50%" valign="top">

<img src="docs/assets/icon-keys.svg" width="40" height="40" alt="">

### Keys

- Generate Ed25519, RSA and ECDSA keys, or `-sk` keys on a security key
- Keep private keys in the **macOS Keychain**, not as files in `~/.ssh`
- Its own **ssh-agent**, so `ssh`, `git` and `scp` use those keys
- Install a key on a server, or remove it again, in one command
- Import existing keys; see which hosts use each key
- Hide keys you don't want to see (an org-managed key): they still work

</td>
<td width="50%" valign="top">

<img src="docs/assets/icon-ssh.svg" width="40" height="40" alt="">

### SSH and AWS

- Reads `~/.ssh/config`; keeps its own hosts in `~/.ssh/ferrybox/config`, linked by one `Include` line
- Groups, health checks, keep-alive, jump hosts
- **Server setup**: a new Ubuntu or Debian server gets a user, a firewall, safer SSH and addons; a change that would lock you
  out undoes itself
- **Monitoring** (`ferrybox hosts monitor <host> on`): a small program on the server measures it and its containers all the
  time, and ferrybox shows the charts. Several people can share a server, each with their own alert rules
- **Alerts** (`ferrybox alerts`) from the servers themselves, also while your computer sleeps: to your phone through Relay,
  to Slack, Discord, ntfy, email or a webhook
- `ferrybox ssh <host>`: open in Terminal, iTerm2, Ghostty or Warp, straight into a container
- The same in the dashboard: **Open in terminal**, or **Open here** for a terminal right on the page
- **Saved port forwards** you switch on and off; they reconnect on their own
- A **Tunnels** page for every tunnel ferrybox keeps up: ssh forwards, tunnels to AWS databases through SSM, and
  `kubectl port-forward`s, each with its history and live log
- Password prompts that **hold the job until you answer**, `known_hosts` checks, quick file drops
- **AWS SSO** sessions with sign-in alerts; deleting one is undoable, and **AWS → History** can revert any change
  ferrybox made to `~/.aws/config`
- **RDS databases** through SSM, with a **Connect** section: copyable URLs (one for Docker containers) and a ready
  `psql`, `mysql` or `mongosh` command
- **EKS clusters** and kubeconfig contexts, with supervised `kubectl port-forward`s
- Move plaintext AWS keys from `~/.aws/credentials` into the **Keychain**; `credential_process` hands them back to the
  AWS CLI

</td>
</tr>
<tr>
<td width="50%" valign="top">

<img src="docs/assets/icon-sync.svg" width="40" height="40" alt="">

### Sync

- Backups come to **your** machine: no S3, no third party
- Streamed like container images: content-defined chunks, sha256 blobs, zstd; only missing blobs are sent
- Every blob is checked on arrival; every snapshot comes with a **signed receipt**
- Retention, a weekly scrub, and `ferrybox restore` to a folder or a tar stream
- SQLite, Postgres, MySQL/MariaDB, MongoDB and Redis presets, in the client your app runs and in the backups
  ferrybox fetches over ssh, with nothing installed on the server ([docs](https://docs.phuzle.com/ferrybox/sync/databases))
- Schedules, with an alert when a backup fails or is late
- Describe a new backup in the dashboard, then `ferrybox approve` it in the terminal
- **Test restores**: restore to a private folder, check the files, open the SQLite databases (dumps are not loaded)

</td>
<td width="50%" valign="top">

<img src="docs/assets/icon-dashboard.svg" width="40" height="40" alt="">

### Dashboard and CLI

- One CLI, `ferrybox`, or `fbx` for short, for everything
- A local dashboard at `http://127.0.0.1:7319`, behind a password, and at `https://ferrybox.localhost` if you like
- Runs as a background service (launchd or systemd), and **upgrades itself** after `brew upgrade`
- A **Docker** section (`ferrybox docker`): if Docker answers, what each container uses and used, logs, limits, start, stop
  and run; and a repair of a broken connection to Colima that restarts no container. On a Mac it also starts, stops and
  restarts Colima, and changes its processors, memory and disk (`ferrybox docker colima`)
- Whole **projects from a compose file** (`ferrybox docker compose`): paste or upload it, see what it makes, start, edit,
  update and remove it
- Docker **alerts** (`ferrybox docker alerts`), **rules** that stop, start and repair (`docker rules`, off until you turn them
  on), and a **cleanup** that lists what nothing uses before it frees anything (`docker cleanup`)
- The same for Docker **on your servers**, over ssh with nothing installed there (`docker servers add <host>`, then
  `--on <host>` with any docker command)
- A **timeline** (`ferrybox timeline`) of what ended in the last 90 days: backups, restores, tunnels, hosts down and up, sign-ins, keys and changes
- The last 30 days of each host and tunnel, and how fast your backups grow
- An **Activity** view (and `ferrybox activity`) of sign-ins, tunnels, login checks and upgrades, with cancel, stop and retry
- Coming: a macOS menu bar app with **Touch ID** and **Secure Enclave** keys
- The [`@phuzle/ferrybox`](clients/js) client for apps that push backups

</td>
</tr>
</table>

## Install

### Homebrew (macOS and Linux)

```bash
brew install phuzle/tap/ferrybox   # or: brew tap phuzle/tap && brew install ferrybox
ferrybox setup                     # the workspace and the background service
ferrybox password                  # the dashboard password; then open http://127.0.0.1:7319
```

If Homebrew refuses the tap because it is not trusted (newer Homebrew versions ask before using a third-party tap),
run `brew trust phuzle/tap` and install again.

The formula installs `ferrybox`, the short name `fbx` next to it, and bash, zsh and fish completions for both names.

> [!NOTE]
> Start the service with `ferrybox setup`, not `brew services`. The formula has no `brew services` entry on purpose:
> `ferrybox setup` installs ferrybox's own launchd agent (systemd user unit on Linux), and a second one from
> `brew services` would run another copy of the daemon. `ferrybox setup --uninstall-service` removes it again.

### HTTPS at ferrybox.localhost

With [alm](https://github.com/shivamdevs/alm) installed, `ferrybox setup` asks whether to serve the dashboard at
`https://ferrybox.localhost` too, through `alm proxy`. To do it later, and to undo it:

```bash
ferrybox setup --https             # asks, links the name, and restarts the background service
ferrybox setup --remove-https      # removes the link and goes back to http://127.0.0.1:7319 alone
```

`http://127.0.0.1:7319` keeps working either way (each address has its own sign-in), and notifications open the HTTPS
address while it is set up. ferrybox never runs alm without your yes, and never replaces a link that is already there.
The first time you use `alm proxy`, alm itself makes a local certificate authority and macOS asks for your password to
trust it. Run `--remove-https` before you change `http_addr` or uninstall ferrybox, so no link is left behind.

Without alm, any local HTTPS proxy works if it keeps the `Host` header and sets `X-Forwarded-Proto: https` itself: put
`"dashboard_url": "https://ferrybox.localhost"` in `~/ferrybox/config.json` and run `ferrybox setup` to restart. The
name must end in `.localhost`. ferrybox does not make certificates of its own.

### Upgrading

`brew upgrade ferrybox` is enough: `ferrybox setup` is only for the first install, or when `ferrybox doctor` or
`ferrybox status` asks for it. The running daemon notices the new version behind Homebrew's opt link and restarts into
it once nothing it would cut off is running (an AWS sign-in waiting on the browser, a key install or rotation, a login
check, a file drop, a backup, a restore or a test of one; a held password prompt or a backup scrub for at most 30
minutes). Saved forwards and tunnels go down for a moment and reconnect by themselves. A notification says when the new
version is installed and when it runs.

ferrybox also checks GitHub for a new release every 6 hours (an anonymous request that sends nothing about you) and
shows **Upgrade available** in the dashboard's header. Its dialog, or `ferrybox upgrade`, updates ferrybox's own
Homebrew tap and runs `brew upgrade phuzle/tap/ferrybox` for you, and shows how far the download is. **Cancel** (or
`ferrybox upgrade --cancel`) stops it as long as nothing is installed yet; `ferrybox upgrade --check` only checks. An open dashboard tab reloads
itself once the new version answers.

Release binaries are signed ad hoc until there is an Apple Developer ID, so after an upgrade macOS may ask again to
allow ferrybox's Keychain items: choose **Always Allow**.

### Downloads

Each [GitHub release](https://github.com/Phuzle/ferrybox/releases) has a `.tar.gz` for macOS (Apple silicon `arm64`,
Intel `amd64`) and Linux (`amd64`, `arm64`), and a `checksums.txt` (SHA-256).

```bash
tar -xzf ferrybox_<version>_darwin_arm64.tar.gz
shasum -a 256 -c checksums.txt --ignore-missing
./ferrybox setup --link-fbx      # optional: adds fbx next to the binary
```

macOS binaries are signed ad hoc until there is an Apple Developer ID. A file downloaded with a browser carries the
quarantine flag, and Gatekeeper refuses to run it; clear the flag once with
`xattr -d com.apple.quarantine ./ferrybox` (Homebrew installs and `curl` downloads don't get the flag). Because an ad
hoc signature changes with every build, macOS may ask again to allow ferrybox's Keychain items after an upgrade:
choose **Always Allow**.

A downloaded binary does not upgrade itself: the dashboard and `ferrybox upgrade` link the new release. Replace the
binary, then run `ferrybox setup` to restart the service on it.

### Container image

`ghcr.io/phuzle/ferrybox` (amd64 and arm64) runs `ferrybox serve` on a Linux server that receives or pulls backups. On a
Mac, use Homebrew: a container has no Keychain.

```bash
docker run -d --name ferrybox --network host --restart unless-stopped --stop-timeout 25 \
  --cap-drop ALL --security-opt no-new-privileges -e TZ=Europe/Berlin \
  -v ferrybox:/data ghcr.io/phuzle/ferrybox:latest
docker exec -it ferrybox ferrybox password       # every command works like this
ssh -L 17319:127.0.0.1:7319 you@server           # on your computer; then open http://127.0.0.1:17319
```

- **The dashboard** listens on loopback only, in a container too, so publishing its port (`-p 7319:7319`) does not
  work. With `--network host` that loopback is the server's, and the `ssh -L` above reaches it.
- **Apps that push backups** use `http://127.0.0.1:7320` on the server itself. From elsewhere they need HTTPS: point the
  server's reverse proxy (Caddy, nginx) at that address. Without `--network host`, set `"push_addr": "0.0.0.0:7320"` in
  `/data/ferrybox/config.json`, restart, and let only the proxy reach that port.
- **Everything is in `/data`**: the backups, `~/.ssh`, and the keys and saved passwords as unencrypted files (0600).
  Whoever can read the volume can read those. The container runs as user 10001, so a folder mounted there instead of a
  volume must belong to it (`chown 10001:10001`). Do not use `--user`.
- **To upgrade**, pull the new image and make the container again with the same volume. ferrybox does not upgrade itself
  there, and `ferrybox setup` is not needed.
- `ssh` is in the image; `aws` and `kubectl` are not.

### From source

You need **Go 1.27+**, **bun 1.4+**, and on macOS the Xcode command line tools (the Keychain support uses cgo).

```bash
git clone https://github.com/Phuzle/ferrybox
cd ferrybox
bun install --frozen-lockfile
bun run --cwd web build          # the dashboard, embedded into the binary
scripts/build-probe.sh           # the small program for monitored servers, embedded too
go build -ldflags "-X github.com/Phuzle/ferrybox/internal/ns.buildDefault=ferrybox" -o ferrybox ./cmd/ferrybox
./ferrybox version                # says "namespace ferrybox"
./ferrybox setup --link-fbx       # optional: the short name, fbx, next to the binary
```

Without that `-ldflags`, a build from source runs as `ferrybox-dev`: its own workspace, `~/.ssh/ferrybox-dev`,
Keychain items and ports, apart from an installed ferrybox. That is what contributors want (see
[CONTRIBUTING.md](CONTRIBUTING.md)).

### Short name

The CLI also answers to **`fbx`**: `fbx ssh prod`, `fbx keys ls`, `fbx hosts`. Packages install the `fbx` link; with a
plain binary, `ferrybox setup --link-fbx` adds it (an existing file is never replaced).

### Shell completions

`ferrybox completion bash|zsh|fish` prints a completion script for both `ferrybox` and `fbx`: every command and flag,
plus your host, key, forward, tenant, AWS profile and SSO session names. Homebrew installs them for you; the release
archives have them in `completions/`. To load one yourself:

```bash
source <(ferrybox completion bash)                                   # bash: in ~/.bashrc
ferrybox completion zsh > "${fpath[1]}/_ferrybox"                     # zsh: then start a new shell
ferrybox completion fish > ~/.config/fish/completions/ferrybox.fish   # fish
```

## Quick start

```bash
ferrybox setup                     # the workspace and the background service (launchd or systemd)
ferrybox password                  # set the dashboard password, then open http://127.0.0.1:7319

# Keys
ferrybox keys new deploy           # a new Ed25519 key, kept in the Keychain
ferrybox keys install deploy prod  # add it to prod's authorized_keys
ferrybox keys rotate deploy        # replace it on every server that uses it (previews, asks): docs.phuzle.com/ferrybox/keys/rotation
eval "$(ferrybox agent)"           # point this shell at the ferrybox agent

# Hosts
ferrybox hosts link                # add the one Include line to ~/.ssh/config (asks first, keeps a backup)
ferrybox hosts add vps -hostname 203.0.113.10 -user deploy -key deploy   # then plain `ssh vps` works
ferrybox setup-server -dry-run vps # a new server: user, firewall, safer SSH, addons (shows the plan): docs.phuzle.com/ferrybox/ssh/server-setup
ferrybox hosts ls                  # every host, with its health
ferrybox ssh prod                  # or plain: ssh prod
ferrybox forwards add prod -L 5432:localhost:5432   # runs in the background from now on
ferrybox forwards log 1 -f          # what a forward or tunnel is doing: its log, live

# AWS (drives the aws CLI; asks before changing ~/.aws/config)
ferrybox aws sso add -name work -start-url https://work.awsapps.com/start -region eu-west-1
ferrybox aws login work            # sign in in the browser
ferrybox aws profiles add -session work -all   # a profile for each account and role
ferrybox aws status                # who each profile is, and when its sign-in expires
ferrybox aws db ls <profile>       # RDS databases; `aws db tunnel` reaches one through SSM
ferrybox aws db tunnel -aws-profile <admin> <profile> <db>   # tunnel as a role allowed ssm:StartSession
ferrybox aws eks ls <profile>      # EKS clusters; `aws eks add` puts one in the kubeconfig (backup first)
ferrybox aws db url <profile> <db> # the connection URL for an open tunnel (-docker: for a container)
ferrybox aws keys move <profile>   # plaintext keys from ~/.aws/credentials into the Keychain (previews, backs up)
ferrybox aws history               # every change ferrybox made to ~/.aws/config; `aws revert <id>` undoes one
ferrybox kube contexts             # kubeconfig contexts, their health and the AWS profile each needs
ferrybox forwards add -kube <context> -n <ns> svc/web 8080:80   # a supervised kubectl port-forward

ferrybox docker containers         # what runs, and what it uses; also logs, start, stop, limits, run
ferrybox docker compose up <file>  # a whole project from a compose file; also ls, update and down
ferrybox docker diagnose           # why Docker does not answer; `ferrybox docker repair` mends the connection to Colima
ferrybox docker servers add web1   # Docker on a server, over ssh; then `ferrybox docker containers --on web1`
ferrybox docker alerts             # what needs you in Docker; also `docker rules` and `docker cleanup`
ferrybox timeline                  # what happened: backups, tunnels, hosts, sign-ins, keys; `-problems`, `-kind host`
ferrybox activity                  # what runs in the background; `activity cancel|stop|retry|dismiss <id>`
ferrybox upgrade --check           # is there a newer release?

# Sync (also in the dashboard)
ferrybox apps add myapp            # prints the push URL and a token, once
ferrybox snapshots ls myapp
ferrybox restore myapp/db -to ./restored
ferrybox sync connections add vps my-ssh-host        # or let ferrybox fetch them over ssh
ferrybox sync apps add shop -on vps -docker shop-web # installs nothing there; without Node 20+ or bun
                                                     # there, everything is sent in full on each run
                                                     # -node <path> runs as the login's user: never a file others can write
ferrybox sync jobs add shop/data -folder uploads=/app/uploads -sqlite db=/app/app.db
ferrybox sync apps add shop-db -on vps -docker shop-db-1
ferrybox sync jobs add shop-db/data -postgres main=shop
ferrybox sync run shop/data
ferrybox sync schedule set shop/data -daily 03:00    # or -every 6h, -weekly sun@03:00; missed while asleep: runs once after
ferrybox approve K7QF-2M9X         # shows a backup that a browser asked for, and sets it up if you say yes
ferrybox sync schedule ls                            # next runs, and jobs without a good backup for too long
ferrybox sync test shop/data                         # restore it to a private folder, open its SQLite databases, delete it
ferrybox sync tests schedule shop each               # test every new backup; or week, month, off
```

Every command explains itself with `-h`. `ferrybox doctor` checks your machine and says what's wrong.

## How it works

```mermaid
flowchart LR
  subgraph mac["Your Mac"]
    cli["ferrybox CLI"] -- unix socket --> d
    ui["Dashboard"] -- "HTTPS, password" --> d
    d["ferrybox daemon"]
    d --- kc[("Keychain")]
    d --- st[("Snapshot store")]
    ssh["ssh / git / scp"] -- agent socket --> d
  end
  d -- "ssh: forwards, health, installs, backups" --> srv["Your servers"]
  app["Your apps<br/>(@phuzle/ferrybox)"] -- "push blobs + manifest" --> d
```

- **One daemon** holds the keys, runs the agent, supervises forwards, checks health and stores backups.
- **The CLI** talks to it over a unix socket; **the dashboard** over loopback HTTP with a password, or HTTPS
  through a local proxy.
- **Sync** follows an open, documented protocol: [`docs/protocol.md`](docs/protocol.md), with test vectors in
  [`testdata/vectors`](testdata/vectors) so any client can be checked against the reference.

## Status

What v0.6.0 has. `main` may be ahead of it: see the [releases](https://github.com/Phuzle/ferrybox/releases).

| Area | Today | Next |
| --- | --- | --- |
| Keys | Generate, import, hide, Keychain store, agent, install and uninstall, rotation; Keys screen and a page per key | Secure Enclave and Touch ID (menu bar app) |
| Hosts | `~/.ssh/config` read and watched; add, edit and remove ferrybox's hosts behind one `Include` line; Hosts screen and a page per host, with its history and file drops. In the CLI: groups, health, quick connect, prompts, `known_hosts`, drop. Server setup for a new Ubuntu or Debian server, with Docker, Caddy, Dokploy or Coolify if you like; monitoring with charts; terminals on this computer or in the dashboard | |
| Tunnels | One Tunnels page for ssh forwards (`-L`, `-R`, `-D`), SSM tunnels to AWS databases and kubectl port-forwards: on/off, history, live log. The dashboard creates `-L` and `-D` forwards bound to loopback; `-R` and public listeners are CLI only | |
| AWS | SSO sessions (sign-in, delete with undo), accounts and roles to profiles, whoami, expiry alerts, default profile; RDS list, SSM tunnels, IAM tokens, a Connect section; EKS clusters, kubeconfig contexts and kubectl port-forwards; plaintext keys into the Keychain; History with revert; Profiles, Databases and Clusters screens | |
| Docker | Colima, any other local Docker, and Docker on servers over ssh: health, usage with a year of history, containers (start, stop, restart, remove, limits, logs, run, projects from a compose file), a repair of Colima's connection, starting, stopping and restarting Colima and changing its size, alerts, rules and cleanup | |
| Activity and upgrades | Background jobs with cancel, stop and retry; `brew upgrade` is enough: ferrybox restarts itself on the new version; Upgrade available in the header | |
| Notifications | In the dashboard and as system alerts, set per event in Settings. Alerts of servers, hosts, Docker and backups in one list, with rules, and channels: Relay, Slack, Discord, ntfy, email, a webhook | Menu bar app |
| Sync | Store, push API, signed receipts, retention, scrub, restore, TypeScript client, pull over SSH on demand and on schedules, alerts for failed and late backups, test restores; Sync screens. The dashboard only fills in a new backup: `ferrybox approve` sets it up | |
| Dashboard | Sign-in, Home, Alerts, Timeline, Keys, Hosts, Tunnels, Sync (Apps, Connections, Runs, Snapshots, Restores and checks, Integrity, Test restores, Storage), Docker (Overview, Containers, Automation, Cleanup, Colima), AWS (SSO, Profiles, Databases, Clusters, History), Activity, Settings, a terminal, guides, keyboard shortcuts; `https://ferrybox.localhost` through alm proxy | HTTPS without alm |
| Releases | v0.6.0: Homebrew tap, macOS and Linux binaries (signed ad hoc), shell completions, npm client, container image | Developer ID signing and notarization |

## Documentation

- [**The guides**](https://docs.phuzle.com/ferrybox): what each part of ferrybox is for and how to use it, in plain words. Good places to start:
  [Quick start](https://docs.phuzle.com/ferrybox/quick-start), [what the words of Sync mean](https://docs.phuzle.com/ferrybox/sync/overview#words) and
  [how to take each change back](https://docs.phuzle.com/ferrybox/undo). The dashboard shows the same pages under **Guide**
- [Backing up databases](https://docs.phuzle.com/ferrybox/sync/databases): Postgres, MySQL, MariaDB, MongoDB and Redis, and loading the dumps back
- [Server setup](https://docs.phuzle.com/ferrybox/ssh/server-setup): turning a new server into a ready one, and why it cannot lock you out
- [Rotating a key](https://docs.phuzle.com/ferrybox/keys/rotation): what `keys rotate` does on a server, and what it leaves to you
- [`docs/protocol.md`](docs/protocol.md): the Sync wire format, manifests, receipts and the client outbox
- [`clients/js`](clients/js): the TypeScript client and its `ferrybox-client` CLI
- `ferrybox <command> -h`: every command and flag
- [`docs/release.md`](docs/release.md): how releases are built, signed and published
- [`SECURITY.md`](SECURITY.md): how to report a vulnerability, and what ferrybox protects

## Contributing

Bug reports, ideas and pull requests are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) for the development setup and
the checks every change must pass, and please follow the [Code of Conduct](CODE_OF_CONDUCT.md).

Found a security problem? Please **don't** open an issue: see [SECURITY.md](SECURITY.md).

## License

ferrybox is free software under the [GNU Affero General Public License v3.0](LICENSE).

<div align="center"><sub>Made by <a href="https://github.com/Phuzle">Phuzle</a></sub></div>
