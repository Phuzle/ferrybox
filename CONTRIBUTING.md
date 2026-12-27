# Contributing to ferrybox

Thanks for your interest! ferrybox handles SSH keys, passwords and backups, so correctness and security come first.
This page explains how to get set up and what a change needs before it can be merged.

## Ways to help

- **Report a bug**: open an [issue](https://github.com/Phuzle/ferrybox/issues/new/choose) with the steps, what you
  expected, and the output of `ferrybox version` and `ferrybox doctor`.
- **Suggest a feature**: open an issue first, so we can agree on the shape before you write code.
- **Send a pull request**: small and focused is best. For anything large, discuss it in an issue first.
- **Security problems**: please don't open an issue. Follow [SECURITY.md](SECURITY.md).

## Development setup

You need **Go 1.27+**, **bun 1.4+**, `ssh` and, on macOS, the Xcode command line tools.

```bash
git clone https://github.com/Phuzle/ferrybox
cd ferrybox
bun install --frozen-lockfile
bun run --cwd web build
scripts/build-probe.sh   # only for server monitoring: the probe, embedded like the dashboard
go build ./...
```

### Development builds are ferrybox-dev

Every build that is not a release (`go build`, `go run`, `go test`) runs in the **`ferrybox-dev` namespace**, so it
never touches a ferrybox you installed with Homebrew. Release builds set the namespace `ferrybox` with `-ldflags`
(`.goreleaser.yaml`); `ferrybox version` and `ferrybox doctor` print it.

| | Installed (`ferrybox`) | Development build (`ferrybox-dev`) |
| --- | --- | --- |
| Workspace | `~/ferrybox` | `~/ferrybox-dev` |
| ssh files (config, pubkeys, keys, backups, launch scripts) | `~/.ssh/ferrybox/` | `~/.ssh/ferrybox-dev/` |
| Include line in `~/.ssh/config` | `Include ~/.ssh/ferrybox/config` | `Include ~/.ssh/ferrybox-dev/config` |
| AWS lock, backups, settings | `~/.aws/ferrybox/` | `~/.aws/ferrybox-dev/` |
| Marker on AWS profiles it writes | `# managed by ferrybox` | `# managed by ferrybox-dev` |
| Keychain service | `dev.phuzle.ferrybox` | `dev.phuzle.ferrybox-dev` |
| launchd label / systemd unit | `dev.phuzle.ferrybox` / `ferrybox.service` | `dev.phuzle.ferrybox-dev` / `ferrybox-dev.service` |
| Dashboard and push ports | 7319, 7320 | 7419, 7420 |
| Dashboard through alm proxy (`setup --https`) | `https://ferrybox.localhost` | `https://ferrybox-dev.localhost` |
| Dashboard session cookie | `ferrybox_session` | `ferrybox-dev_session` |
| Desktop alerts, dashboard | "ferrybox" | "ferrybox (dev)", a `dev` badge |

`FERRYBOX_NAMESPACE=ferrybox-<name>` picks another namespace (lowercase letters, digits and hyphens, at most 32
characters); its ports are a fixed pair in 7500-7999 from a hash of the name, unless `config.json` sets
`http_addr` and `push_addr`. **Never point a development build at the installed ferrybox**: no
`FERRYBOX_NAMESPACE=ferrybox` (it works, with a loud warning, for debugging a release problem only), no
`-workspace ~/ferrybox`, and don't run the Homebrew `ferrybox` or `fbx` for development. `bun run dev` in `web/`
proxies to a development daemon on 7419 (`FERRYBOX_API` changes it).

Run a daemon against a scratch workspace, with secrets in files instead of your Keychain:

```bash
FERRYBOX_WORKSPACE=$(mktemp -d) FERRYBOX_SECRET_STORE=file go run ./cmd/ferrybox serve
```

It reads your real `~/.ssh/config` and `~/.aws/config`, and writes to them only when you add a host, the Include line
or an AWS profile, after asking. Keep your own `HOME`: on macOS a different `HOME` makes the system offer to reset
your login keychain, so ferrybox refuses the Keychain then (`ferrybox doctor` says so). Tests are the only place for
a temporary `HOME`.

### Checking screens in a browser

Use the mock API, not a daemon: it serves the dashboard's routes from fixtures in memory and runs no ferrybox, ssh
or aws at all.

```bash
cd web
bun run mock        # the mock, on 127.0.0.1:7499 (MOCK_PORT changes it)
bun run dev:mock    # in another terminal: vite, with /v1 proxied to the mock
```

Open the address vite prints. Add `?fixture=<name>` to pick a scenario (`default`, `empty`, `expiring`, `expired`,
`error`, `confirm409`, `slow`, `dev` for a development build's namespace; see `web/dev/fixtures`); it sticks in a cookie until you pick another. Changes you
make (hosts added, keys removed, notifications read) stay in memory until
`curl -X POST 127.0.0.1:7499/__mock/reset` or a restart. To see a toast:

```bash
curl -X POST 127.0.0.1:7499/__mock/event -d '{"title":"web-prod is down","kind":"host.down","severity":"error"}'
```

The fixtures are typed with the dashboard's own types in `web/src/lib/api.ts`, so `bun run typecheck` fails when
they drift: update them with the screen. A route the real daemon keeps off HTTP (socket-only) is served anyway;
`MOCK_STRICT=1 bun run mock` answers those 404 as the daemon does. Never point the dashboard at a daemon started
with a temporary `HOME`.

### Project layout

| Path | What it is |
| --- | --- |
| `cmd/ferrybox` | the CLI; one file per command |
| `internal/keys` | keys, the secret store (Keychain or files), the ssh-agent, installing keys on servers |
| `internal/sshm` | `~/.ssh/config`, hosts, health, quick connect, forwards, password prompts |
| `internal/sync` | the Sync protocol, chunker, store, push API and restore |
| `internal/daemon`, `internal/api`, `internal/web` | the daemon, its socket and HTTP APIs, the dashboard login |
| `web/` | the dashboard (React, shadcn/ui, Tailwind), embedded into the binary |
| `cmd/ferrybox-probe`, `internal/probe` | the program that measures a monitored server, how it gets there and what it says |
| `clients/js` | the `@phuzle/ferrybox` client |
| `docs/protocol.md`, `testdata/vectors` | the Sync spec and its test vectors |

## Checks

Every pull request must pass the same checks as CI:

```bash
test -z "$(gofmt -l .)"
go build ./...
go vet ./...
GOOS=windows go vet ./...
go test -race ./...
bun install --frozen-lockfile
bun run --cwd web typecheck
bun run --cwd web lint
bun run --cwd web test
bun run --cwd web build
```

On a pull request CI tests Linux only: the macOS tests run after the merge, on `main`. So run `go test -race ./...` on
a Mac before a merge, and say in the pull request that you did, or that you have none.

Some tests need extra setup and are skipped by default:

- `FERRYBOX_KEYCHAIN_TESTS=1` runs the macOS Keychain tests against your **real login Keychain** (they clean up
  after themselves).
- Tests that need a throwaway `sshd` run in Docker when it is available; `FERRYBOX_NO_DOCKER=1` skips them.

## Guidelines

- **Tests use fake data.** Generate keys at runtime, use a temporary HOME, and never commit secrets or key material.
- **No new dependencies** without discussing them in an issue first. The Go side uses the standard library wherever
  it can.
- **Security-sensitive changes** (keys, passwords, the agent, the APIs, anything that writes to `~/.ssh` or a server)
  get an extra review. Say in the pull request what could go wrong and how you tested it.
- **Protocol changes** update `docs/protocol.md` and the vectors in the same pull request.
- **Plain language** in messages and docs: say what happened and what to do next.
- **Commits**: one logical change each, with a message that says what and why.

## License

By contributing, you agree that your contributions are licensed under the
[GNU Affero General Public License v3.0](LICENSE), the same license as the project.
