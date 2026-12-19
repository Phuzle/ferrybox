<div align="center">

<img src="docs/assets/logo.svg" width="96" height="96" alt="ferrybox logo: a box on the water">

# ferrybox

**Your SSH keys, your hosts and your backups, in one app that runs on your own machine.**

[![CI](https://github.com/Phuzle/ferrybox/actions/workflows/ci.yml/badge.svg?branch=main)](https://github.com/Phuzle/ferrybox/actions/workflows/ci.yml)
[![License: AGPL-3.0](https://img.shields.io/badge/license-AGPL--3.0-0d9488)](LICENSE)
[![Go](https://img.shields.io/github/go-mod/go-version/Phuzle/ferrybox?color=0d9488)](go.mod)
![Platforms](https://img.shields.io/badge/platforms-macOS%20%7C%20Linux-71717a)
![Status](https://img.shields.io/badge/status-pre--release-f59e0b)

[Install](#install) · [Quick start](#quick-start) · [Features](#features) · [How it works](#how-it-works) · [Contributing](CONTRIBUTING.md) · [Security](SECURITY.md)

</div>

---

> [!IMPORTANT]
> **ferrybox is in active development and has no release yet.** Keys, SSH and the Sync store already work from
> source, and every change is security-reviewed before it lands. Expect breaking changes until v1.0. See
> [Status](#status) for what works today.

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

</td>
<td width="50%" valign="top">

<img src="docs/assets/icon-ssh.svg" width="40" height="40" alt="">

### SSH

- Reads `~/.ssh/config`; keeps its own hosts in `~/.ssh/ferrybox/config`, linked by one `Include` line
- Groups, health checks, keep-alive, jump hosts
- `ferrybox ssh <host>`: open in Terminal, iTerm2, Ghostty or Warp, straight into a container
- **Saved port forwards** you switch on and off; they reconnect on their own
- Password prompts that **hold the job until you answer**, `known_hosts` checks, quick file drops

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
- SQLite first; Postgres, MySQL/MariaDB, MongoDB and Redis presets planned

</td>
<td width="50%" valign="top">

<img src="docs/assets/icon-dashboard.svg" width="40" height="40" alt="">

### Dashboard and CLI

- One CLI, `ferrybox`, or `fbx` for short, for everything
- A local dashboard at `ferrybox.localhost`, behind a password
- Runs as a background service (launchd or systemd)
- Coming: a macOS menu bar app with **Touch ID** and **Secure Enclave** keys
- The [`@phuzle/ferrybox`](clients/js) client for apps that push backups (not on npm yet)

</td>
</tr>
</table>

## Install

### Homebrew (macOS and Linux)

> [!NOTE]
> The formula is published with the first release. Until then, [build from source](#from-source).

```bash
brew install phuzle/tap/ferrybox   # or: brew tap phuzle/tap && brew install ferrybox
ferrybox setup
```

The formula installs `ferrybox` and the short name `fbx` next to it.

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

A container image (`ghcr.io/phuzle/ferrybox`) comes later.

### From source

You need **Go 1.27+**, **bun 1.4+**, and on macOS the Xcode command line tools (the Keychain support uses cgo).

```bash
git clone https://github.com/Phuzle/ferrybox
cd ferrybox
bun install --frozen-lockfile
bun run --cwd web build          # the dashboard, embedded into the binary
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

## Quick start

```bash
ferrybox serve                     # run the daemon (or: ferrybox setup -service-only)
ferrybox password                  # set the dashboard password

# Keys
ferrybox keys new deploy           # a new Ed25519 key, kept in the Keychain
ferrybox keys install deploy prod  # add it to prod's authorized_keys
eval "$(ferrybox agent)"           # point this shell at the ferrybox agent

# SSH
ferrybox hosts link                # add the one Include line to ~/.ssh/config (asks first, keeps a backup)
ferrybox hosts ls                  # every host, with its health
ferrybox ssh prod                  # or plain: ssh prod
ferrybox forwards add prod -L 5432:localhost:5432   # runs in the background from now on

# Sync
ferrybox tenants add myapp         # prints the push URL and a token, once
ferrybox snapshots ls myapp
ferrybox restore myapp/db -to ./restored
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
  d -- "ssh: forwards, health, installs" --> srv["Your servers"]
  app["Your apps<br/>(@phuzle/ferrybox)"] -- "push blobs + manifest" --> d
```

- **One daemon** holds the keys, runs the agent, supervises forwards, checks health and stores backups.
- **The CLI** talks to it over a unix socket; **the dashboard** over loopback HTTP with a password.
- **Sync** follows an open, documented protocol: [`docs/protocol.md`](docs/protocol.md), with test vectors in
  [`testdata/vectors`](testdata/vectors) so any client can be checked against the reference.

## Status

| Area | Today | Next |
| --- | --- | --- |
| Keys | Generate, import, Keychain store, agent, install and uninstall | Rotation, Secure Enclave and Touch ID (menu bar app) |
| SSH | Config sync, hosts, groups, health, quick connect, forwards, prompts, `known_hosts`, drop | Dashboard screens |
| Sync | Store, push API, signed receipts, retention, scrub, restore, TypeScript client | Pull over SSH, database presets, npm release |
| Dashboard | Sign-in and Home | Keys, Hosts, Forwards and Sync screens |
| Releases | Not yet | Homebrew tap, binaries, container image, npm |

## Documentation

- [`docs/protocol.md`](docs/protocol.md): the Sync wire format, manifests, receipts and the client outbox
- [`clients/js`](clients/js): the TypeScript client and its `ferrybox-client` CLI
- `ferrybox <command> -h`: every command and flag
- [`SECURITY.md`](SECURITY.md): how to report a vulnerability, and what ferrybox protects

## Contributing

Bug reports, ideas and pull requests are welcome. Read [CONTRIBUTING.md](CONTRIBUTING.md) for the development setup and
the checks every change must pass, and please follow the [Code of Conduct](CODE_OF_CONDUCT.md).

Found a security problem? Please **don't** open an issue: see [SECURITY.md](SECURITY.md).

## License

ferrybox is free software under the [GNU Affero General Public License v3.0](LICENSE).

<div align="center"><sub>Made by <a href="https://github.com/Phuzle">Phuzle</a></sub></div>
