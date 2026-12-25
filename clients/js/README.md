# @phuzle/ferrybox

The client and CLI for ferrybox Sync. It backs up files, folders, streams and live databases to a ferrybox
daemon, and restores, lists and verifies snapshots. It follows [the protocol](https://github.com/Phuzle/ferrybox/blob/main/docs/protocol.md) and passes every
file in [`testdata/vectors`](https://github.com/Phuzle/ferrybox/blob/main/testdata/vectors).

- Zero runtime dependencies. Node 20+ or bun. ESM and CommonJS, with types.
- Every blob goes to a local **outbox** before it is sent, so a backup made while the daemon is away is never lost:
  the next run sends it.
- A snapshot leaves the outbox only after the daemon's signed **receipt** verifies against a key you trust.
- Unchanged files are not read again (a local file index), unless the daemon no longer has their blobs.

```
npm install @phuzle/ferrybox
```

It needs a running [ferrybox](https://github.com/Phuzle/ferrybox) to send backups to. Expect breaking changes until v1.0.

## Library

```js
import { Ferry } from "@phuzle/ferrybox";

const ferry = new Ferry({
  url: "https://backup.example.com", // HTTPS, or http:// to loopback (e.g. an SSH tunnel)
  tenant: "acme-web",
  token: process.env.FERRYBOX_TOKEN,
  receiptKeys: ["ed25519:…"], // from `ferrybox tenants add`; without it the daemon's keys are pinned on first use
});

const r = await ferry.backup({
  job: "app",
  sources: [
    { kind: "folder", name: "uploads", path: "/srv/app/uploads" },
    { kind: "sqlite", name: "db", path: "/srv/app/data.db" },
    { kind: "file", name: "env", path: "/srv/app/.env.production" },
    { kind: "stdin", name: "dump", stream: someReadable, filename: "dump.sql" },
    { kind: "postgres", name: "main", database: "shop", container: "shop-db-1" }, // also mysql, mongodb, redis
    { kind: "command", name: "crontab", argv: ["crontab", "-l"] },
  ],
});
// r.status: "committed" (r.receipt verified), "pending" (in the outbox; sent next time), or "failed"

await ferry.send(); // send what the outbox holds
await ferry.list("app"); // newest first
await ferry.verify("app", "latest", true); // receipt, manifest, and every blob (true: download and check each)
await ferry.restore({ job: "app", tag: "latest", to: "/tmp/restore" }); // a new or empty folder
```

SQLite databases are copied with a backup API, so the copy is consistent while the app writes: the runtime's
`node:sqlite` when it has `backup()` (recent Node, bun), else the app's own `better-sqlite3`, else the `sqlite3`
command-line tool.

PostgreSQL, MySQL, MariaDB, MongoDB and Redis are dumped with their own tools, here or inside a container, and any
command's output can be a source. A command that fails, is killed or ends too early fails the backup: a short dump is
never committed. [Backing up databases](https://github.com/Phuzle/ferrybox/blob/main/docs/site/sync/databases.md) has the settings, how passwords are found, and how to
load each dump back. `backup({ signal })` takes an `AbortSignal` that stops a run and the commands it started.

The low-level pieces are exported too: `chunkStream`, `canonical`, `parseManifest`, `verifyReceipt`, `HttpClient`,
`Outbox`, `restoreTree` and the rest.

## CLI

```
ferrybox-client backup --job app --folder uploads=/srv/app/uploads --sqlite db=/srv/app/data.db
ferrybox-client backup --job db --postgres main=shop --container shop-db-1
ferrybox-client backup --job etc --command etc=etc.tar -- tar -c /etc
generate-report | ferrybox-client backup --job reports --stdin report=report.csv
ferrybox-client send
ferrybox-client ls          # the outbox: not sent yet, and failed
ferrybox-client ls app      # the job's snapshots
ferrybox-client verify app@latest --deep
ferrybox-client restore app@20261218T100000Z --to /tmp/restore
```

Connection settings come from flags or the environment: `FERRYBOX_URL`, `FERRYBOX_TENANT`, `FERRYBOX_TOKEN` (or
`--token-file`), `FERRYBOX_RECEIPT_KEYS`, `FERRYBOX_OUTBOX`, `FERRYBOX_STATE`. `--config-stdin` reads
`{"url", "token", "receiptKeys", "tenant"}` as JSON on stdin, as a pull run does. The token is never taken from a
command-line argument. Exit status: 0 done, 1 error, 2 usage, 3 saved in the outbox but not sent.

## Where it keeps things

- The outbox: `$FERRYBOX_OUTBOX`, else `$XDG_STATE_HOME/ferrybox/outbox`, else `~/.local/state/ferrybox/outbox`. Its
  layout is part of the protocol (section 11). In a container, put it on a volume.
- The state folder (pinned receipt keys, file index): `$FERRYBOX_STATE`, else `$XDG_STATE_HOME/ferrybox`, else
  `~/.local/state/ferrybox`.
- `FERRYBOX_NAMESPACE` (default `ferrybox`) replaces `ferrybox` in those two default folders, as it does for the
  daemon: `FERRYBOX_NAMESPACE=ferrybox-dev` keeps a development copy's outbox and pins apart from an installed one's.

Restoring is not supported on Windows yet.

## Development

```
bun install            # at the repository root
bun run build          # dist/: index.mjs, index.cjs, cli.mjs, types/
bun run typecheck
node test/run.mjs      # unit tests and every vector (also: bun test/run.mjs)
node test/e2e.mjs      # builds ferrybox with Go and pushes to it
node test/databases.mjs            # the database presets against real servers; needs Docker, not run by CI
node test/databases.mjs postgres   # one of postgres, mysql, mariadb, mongodb, redis, command
```
