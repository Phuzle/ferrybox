#!/usr/bin/env node
// ferrybox-client: back up to a ferrybox daemon, and restore, list and verify
// snapshots. The token comes from FERRYBOX_TOKEN, --token-file or
// --config-stdin, never from a command-line argument.
import { readFileSync } from "node:fs";
import { parseArgs } from "node:util";
import { Ferry, type DrainResult, type FerryOptions } from "./ferry.js";
import { FerryboxError } from "./http.js";
import { defaultOutboxDir, Outbox } from "./outbox.js";
import { join } from "node:path";
import { parseKeyList } from "./receipt.js";
import type { Source } from "./sources.js";
import { CLIENT_VERSION } from "./version.js";

const USAGE = `ferrybox-client ${CLIENT_VERSION}: back up to a ferrybox daemon

Usage:
  ferrybox-client backup --job JOB [--tag TAG] [--label KEY=VALUE]... SOURCE...
  ferrybox-client send
  ferrybox-client restore JOB[@TAG] --to DIR [--source NAME]... [--keep-setid]
  ferrybox-client ls [JOB]
  ferrybox-client verify JOB[@TAG] [--deep]

Sources (each NAME is how the source appears in the snapshot):
  --folder NAME=PATH      a folder; unchanged files are not read again
  --file NAME=PATH        one file
  --sqlite NAME=PATH      a live SQLite database, copied with its backup API
  --stdin NAME[=FILE]     standard input, stored as NAME/FILE (default NAME/stdin)
  --postgres NAME=DB      a PostgreSQL database, through pg_dump
  --mysql NAME=DB         a MySQL or MariaDB database, through its dump tool
  --mongodb NAME[=DB]     a MongoDB database, or all of them, through mongodump
  --redis NAME            a Redis server, through redis-cli --rdb
  --command NAME[=FILE]   what a command prints, stored as NAME/FILE (default
                          NAME/stdout). The command follows --, last on the line:
                          --command etc=etc.tar -- tar -c /etc

For database sources and --command:
  --container NAME        run the dump tool or command inside this container
  --db-host, --db-port, --db-user
                          the server, as seen from where the dump tool runs
  --password-env VAR      the environment variable that holds the password, where
                          the dump tool runs (default: the database's usual ones)
  --uri-env VAR           MongoDB: the variable that holds a mongodb:// URI
  --oplog                 MongoDB: one point in time, for a replica set

Connection (flags override the environment):
  --url URL               FERRYBOX_URL: the daemon's push URL
  --tenant NAME           FERRYBOX_TENANT
  --token-file PATH       a file holding the token (or FERRYBOX_TOKEN)
  --receipt-keys K1,K2    FERRYBOX_RECEIPT_KEYS: receipt keys to trust; without
                          them the daemon's keys are pinned on first use
  --config-stdin          read {"url","token","receiptKeys","tenant"} as JSON on stdin
  --outbox DIR            FERRYBOX_OUTBOX
  --state DIR             FERRYBOX_STATE
  --insecure              allow plain HTTP to a host that is not loopback

Other:
  --no-index              read every file again
  --json                  print the result as JSON
  -q, --quiet             print only errors
  -h, --help, --version

ls without a job shows the outbox: snapshots not yet sent, and failed ones.
Exit status: 0 done, 1 error (or a failed snapshot), 2 usage, 3 saved in the
outbox but not sent yet.
`;

class UsageError extends Error {}

function pair(s: string, flag: string, optionalValue = false): [string, string | undefined] {
  const i = s.indexOf("=");
  if (i < 0) {
    if (optionalValue) return [s, undefined];
    throw new UsageError(`${flag} ${s}: want NAME=PATH`);
  }
  return [s.slice(0, i), s.slice(i + 1)];
}

function splitRef(ref: string | undefined): { job: string; tag: string } {
  if (!ref) throw new UsageError("name a job, as JOB or JOB@TAG");
  const at = ref.indexOf("@");
  return at < 0 ? { job: ref, tag: "latest" } : { job: ref.slice(0, at), tag: ref.slice(at + 1) || "latest" };
}

async function readStdin(): Promise<string> {
  const parts: Buffer[] = [];
  for await (const c of process.stdin) parts.push(c as Buffer);
  return Buffer.concat(parts).toString("utf8");
}

export async function main(argv = process.argv.slice(2)): Promise<number> {
  let parsed;
  try {
    parsed = parseArgs({
      args: argv,
      allowPositionals: true,
      options: {
        job: { type: "string" },
        tag: { type: "string" },
        label: { type: "string", multiple: true },
        folder: { type: "string", multiple: true },
        file: { type: "string", multiple: true },
        sqlite: { type: "string", multiple: true },
        stdin: { type: "string" },
        postgres: { type: "string", multiple: true },
        mysql: { type: "string", multiple: true },
        mongodb: { type: "string", multiple: true },
        redis: { type: "string", multiple: true },
        command: { type: "string" },
        container: { type: "string" },
        "db-host": { type: "string" },
        "db-port": { type: "string" },
        "db-user": { type: "string" },
        "password-env": { type: "string" },
        "uri-env": { type: "string" },
        oplog: { type: "boolean" },
        to: { type: "string" },
        source: { type: "string", multiple: true },
        "keep-setid": { type: "boolean" },
        deep: { type: "boolean" },
        url: { type: "string" },
        tenant: { type: "string" },
        "token-file": { type: "string" },
        "receipt-keys": { type: "string" },
        "config-stdin": { type: "boolean" },
        outbox: { type: "string" },
        state: { type: "string" },
        insecure: { type: "boolean" },
        "no-index": { type: "boolean" },
        json: { type: "boolean" },
        quiet: { type: "boolean", short: "q" },
        help: { type: "boolean", short: "h" },
        version: { type: "boolean" },
      },
    });
  } catch (e) {
    process.stderr.write(`ferrybox-client: ${(e as Error).message}\n\n${USAGE}`);
    return 2;
  }
  const { values: v, positionals } = parsed;
  if (v.version) {
    process.stdout.write(`${CLIENT_VERSION}\n`);
    return 0;
  }
  const [cmd, ...args] = positionals;
  if (v.help || !cmd) {
    (v.help ? process.stdout : process.stderr).write(USAGE);
    return v.help ? 0 : 2;
  }
  const quiet = v.quiet ?? false;
  const log = (msg: string) => {
    if (!quiet) process.stderr.write(`${msg}\n`);
  };
  const out = (human: string, json: unknown) => {
    if (v.json) process.stdout.write(JSON.stringify(json, null, 2) + "\n");
    else if (human) process.stdout.write(human + "\n");
  };

  try {
    if (!["backup", "send", "restore", "ls", "verify"].includes(cmd)) throw new UsageError(`unknown command ${JSON.stringify(cmd)}`);
    const env = process.env;
    let conf: { url?: string; token?: string; receiptKeys?: string[]; tenant?: string } = {};
    if (v["config-stdin"]) {
      if (v.stdin !== undefined) throw new UsageError("--config-stdin and --stdin both want standard input");
      try {
        conf = JSON.parse(await readStdin()) as typeof conf;
      } catch (e) {
        throw new UsageError(`--config-stdin: ${(e as Error).message}`);
      }
    }
    if (cmd === "ls" && !args[0]) {
      const o = await Outbox.open(v.outbox ?? (env.FERRYBOX_OUTBOX || !(v.state ?? env.FERRYBOX_STATE) ? defaultOutboxDir() : join((v.state ?? env.FERRYBOX_STATE)!, "outbox")));
      const st = { pending: await o.pending(), failed: await o.failed() };
      const lines = [
        ...st.pending.map((p) => `pending\t${p.tenant}/${p.job}@${p.tag}\t${p.created}\tattempts ${p.attempts}${p.lastError ? `, last error ${p.lastError}` : ""}`),
        ...st.failed.map((f) => `failed\t${f.tenant}/${f.job}@${f.tag}\t${f.failed}\t${f.reason}`),
      ];
      out(lines.join("\n") || "the outbox is empty", st);
      return st.failed.length ? 1 : st.pending.length ? 3 : 0;
    }
    const url = v.url ?? conf.url ?? env.FERRYBOX_URL;
    const tenant = v.tenant ?? conf.tenant ?? env.FERRYBOX_TENANT;
    let token = conf.token ?? env.FERRYBOX_TOKEN;
    if (v["token-file"]) token = readFileSync(v["token-file"], "utf8").trim();
    const keys = v["receipt-keys"] !== undefined ? parseKeyList(v["receipt-keys"]) : (conf.receiptKeys ?? (env.FERRYBOX_RECEIPT_KEYS ? parseKeyList(env.FERRYBOX_RECEIPT_KEYS) : undefined));
    if (!url) throw new UsageError("no daemon URL: set --url or FERRYBOX_URL");
    if (!tenant) throw new UsageError("no tenant: set --tenant or FERRYBOX_TENANT");
    if (!token) throw new UsageError("no token: set FERRYBOX_TOKEN, --token-file or --config-stdin (never on the command line)");
    const opts: FerryOptions = { url, tenant, token, log, insecure: v.insecure ?? false };
    if (keys) opts.receiptKeys = keys;
    if (v.outbox) opts.outbox = v.outbox;
    if (v.state) opts.state = v.state;
    if (env.FERRYBOX_CLIENT_RETRY_MS) opts.retry = { baseDelayMs: Number(env.FERRYBOX_CLIENT_RETRY_MS), attempts: Number(env.FERRYBOX_CLIENT_RETRIES ?? 8) };
    const ferry = new Ferry(opts);

    switch (cmd) {
      case "backup": {
        if (!v.job) throw new UsageError("backup needs --job");
        const sources: Source[] = [];
        for (const s of v.folder ?? []) {
          const [name, path] = pair(s, "--folder");
          sources.push({ kind: "folder", name, path: path! });
        }
        for (const s of v.file ?? []) {
          const [name, path] = pair(s, "--file");
          sources.push({ kind: "file", name, path: path! });
        }
        for (const s of v.sqlite ?? []) {
          const [name, path] = pair(s, "--sqlite");
          sources.push({ kind: "sqlite", name, path: path! });
        }
        if (v.stdin !== undefined) {
          const [name, filename] = pair(v.stdin, "--stdin", true);
          sources.push({ kind: "stdin", name, ...(filename ? { filename } : {}) });
        }
        const db = {
          ...(v.container !== undefined ? { container: v.container } : {}),
          ...(v["db-host"] !== undefined ? { host: v["db-host"] } : {}),
          ...(v["db-port"] !== undefined ? { port: Number(v["db-port"]) } : {}),
          ...(v["db-user"] !== undefined ? { user: v["db-user"] } : {}),
          ...(v["password-env"] !== undefined ? { passwordEnv: v["password-env"] } : {}),
        };
        for (const kind of ["postgres", "mysql"] as const) {
          for (const s of v[kind] ?? []) {
            const [name, database] = pair(s, `--${kind}`, true);
            if (!database) throw new UsageError(`--${kind} ${name}: want NAME=DATABASE`);
            sources.push({ kind, name, database, ...db });
          }
        }
        for (const s of v.mongodb ?? []) {
          const [name, database] = pair(s, "--mongodb", true);
          sources.push({ kind: "mongodb", name, ...db, ...(database ? { database } : {}), ...(v["uri-env"] !== undefined ? { uriEnv: v["uri-env"] } : {}), ...(v.oplog ? { oplog: true } : {}) });
        }
        for (const name of v.redis ?? []) sources.push({ kind: "redis", name, ...db });
        if (v.command !== undefined) {
          const [name, filename] = pair(v.command, "--command", true);
          if (args.length === 0) throw new UsageError("--command needs a command after --");
          sources.push({ kind: "command", name, argv: args, ...(filename ? { filename } : {}), ...(v.container !== undefined ? { container: v.container } : {}) });
        } else if (args.length > 0) {
          throw new UsageError("backup takes its sources as flags; only --command is followed by a command, after --");
        }
        if (sources.length === 0) throw new UsageError("backup needs at least one source, such as --folder, --sqlite or --postgres (see --help)");
        const labels: Record<string, string> = {};
        for (const l of v.label ?? []) {
          const [k, val] = pair(l, "--label");
          labels[k] = val!;
        }
        const r = await ferry.backup({ job: v.job, sources, labels, noIndex: v["no-index"] ?? false, ...(v.tag ? { tag: v.tag } : {}) });
        for (const d of r.drained) log(describe(d));
        out(
          r.status === "committed"
            ? `${r.job}@${r.tag}: committed ${r.files} files, ${r.bytes} bytes (${r.filesReused} unchanged, ${r.bytesRead} bytes read)`
            : describe(r),
          r,
        );
        return r.status === "committed" ? 0 : r.status === "pending" ? 3 : 1;
      }
      case "send": {
        const rs = await ferry.send();
        out(rs.length ? rs.map(describe).join("\n") : "nothing to send", rs);
        if (rs.some((r) => r.status === "failed")) return 1;
        return rs.some((r) => r.status === "pending") ? 3 : 0;
      }
      case "restore": {
        if (!v.to) throw new UsageError("restore needs --to DIR (a new or empty folder)");
        const { job, tag } = splitRef(args[0]);
        const r = await ferry.restore({ job, tag, to: v.to, keepSetID: v["keep-setid"] ?? false, ...(v.source ? { sources: v.source } : {}) });
        out(
          `${job}@${r.receipt.tag}: restored ${r.files} files, ${r.dirs} folders, ${r.symlinks} symlinks, ${r.bytes} bytes into ${v.to}` +
            (r.skipped.length ? `\n${r.skipped.length} skipped:\n${r.skipped.map((s) => `  ${s.path}: ${s.reason}`).join("\n")}` : "") +
            r.dumps.map((d) => `\n${d.path} is a ${d.kind} dump. To load it: ${d.load}`).join(""),
          r,
        );
        return r.skipped.length ? 1 : 0;
      }
      case "ls": {
        const list = await ferry.list(args[0]!);
        out(list.map((s) => `${s.tag}\t${s.committed}\t${s.manifest}`).join("\n") || "no snapshots", list);
        return 0;
      }
      case "verify": {
        const { job, tag } = splitRef(args[0]);
        const r = await ferry.verify(job, tag, v.deep ?? false);
        const ok = r.missing.length === 0;
        out(
          ok
            ? `${job}@${r.receipt.tag}: receipt verified; ${r.files} files, all ${r.blobs} blobs ${v.deep ? "downloaded and checked" : "present"}`
            : `${job}@${r.receipt.tag}: ${r.missing.length} of ${r.blobs} blobs are missing on the daemon`,
          r,
        );
        return ok ? 0 : 1;
      }
    }
    return 2;
  } catch (e) {
    if (e instanceof UsageError) {
      process.stderr.write(`ferrybox-client: ${e.message}\nRun ferrybox-client --help for usage.\n`);
      return 2;
    }
    const code = e instanceof FerryboxError ? ` [${e.code}]` : "";
    process.stderr.write(`ferrybox-client: ${(e as Error).message}${code}\n`);
    return 1;
  }
}

function describe(r: DrainResult): string {
  switch (r.status) {
    case "committed":
      return `${r.job}@${r.tag}: committed`;
    case "pending":
      return `${r.job}@${r.tag}: saved in the outbox, not sent yet (${r.code}: ${r.error})`;
    case "failed":
      return `${r.job}@${r.tag}: failed and kept in the outbox's failed/ folder (${r.code}: ${r.error})`;
  }
}

process.exitCode = await main();
