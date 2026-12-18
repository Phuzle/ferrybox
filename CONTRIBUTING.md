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
go build ./...
```

Run a daemon against a scratch workspace and a throwaway HOME, so you never touch your real `~/.ssh`:

```bash
export FERRYBOX_WORKSPACE=$(mktemp -d) HOME=$(mktemp -d)
go run ./cmd/ferrybox serve
```

### Project layout

| Path | What it is |
| --- | --- |
| `cmd/ferrybox` | the CLI; one file per command |
| `internal/keys` | keys, the secret store (Keychain or files), the ssh-agent, installing keys on servers |
| `internal/sshm` | `~/.ssh/config`, hosts, health, quick connect, forwards, password prompts |
| `internal/sync` | the Sync protocol, chunker, store, push API and restore |
| `internal/daemon`, `internal/api`, `internal/web` | the daemon, its socket and HTTP APIs, the dashboard login |
| `web/` | the dashboard (React, shadcn/ui, Tailwind), embedded into the binary |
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
bun run --cwd web build
```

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
