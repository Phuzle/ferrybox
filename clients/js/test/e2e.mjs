// End to end: build the ferrybox daemon from this repository, run it in a
// temporary workspace, and push, list, verify and restore with this client
// (the library and the ferrybox-client CLI). Needs Go; run after the build.
import { execFileSync, spawn, spawnSync } from "node:child_process";
import { createHash, randomBytes } from "node:crypto";
import { chmodSync, existsSync, lstatSync, mkdirSync, readFileSync, readdirSync, readlinkSync, symlinkSync, utimesSync, writeFileSync } from "node:fs";
import { createServer } from "node:net";
import { join } from "node:path";
import { fileURLToPath } from "node:url";
import * as fb from "../dist/index.mjs";
import { assert, deepEqual, equal, run, test } from "./harness.mjs";
import { freePorts, serve } from "./serve.mjs";
import { tempDir } from "./util.mjs";

const repo = fileURLToPath(new URL("../../../", import.meta.url));
const cli = fileURLToPath(new URL("../dist/cli.mjs", import.meta.url));
const runtime = process.execPath; // node or bun, whichever runs this test

// --- the daemon ---

const root = tempDir("fbe2e-");
const bin = join(root, process.platform === "win32" ? "ferrybox.exe" : "ferrybox");
console.log("# building ferrybox");
execFileSync("go", ["build", "-o", bin, "./cmd/ferrybox"], { cwd: repo, stdio: "inherit" });
const ws = join(root, "ws");
const home = join(root, "home");
mkdirSync(ws, { recursive: true });
mkdirSync(home, { recursive: true });
const configure = ([http, push]) =>
  writeFileSync(
    join(ws, "config.json"),
    JSON.stringify({ http_addr: `127.0.0.1:${http}`, allowed_hosts: [], log_level: "info", push_addr: `127.0.0.1:${push}`, terminal: "print", hold_for: "12h" }),
  );
configure(await freePorts(2)); // for the commands before the start, which picks new ones
const daemonEnv = { ...process.env, HOME: home, FERRYBOX_WORKSPACE: ws, FERRYBOX_SECRET_STORE: "file" };
const ferrybox = (...args) => execFileSync(bin, args, { env: daemonEnv, encoding: "utf8" });

function addTenant(name) {
  const out = ferrybox("apps", "add", name);
  const lines = out.split("\n");
  const i = lines.findIndex((l) => l.startsWith("Token"));
  const token = lines[i + 1]?.trim();
  assert(token, `no token in: ${out}`);
  return token;
}
const token = addTenant("acme");
console.log("# tenant added; starting ferrybox serve");

// E2E_PORT_TAKEN=1 is for trying it out: another program has the first port.
let lose = !!process.env.E2E_PORT_TAKEN;
async function pick() {
  const ports = await freePorts(2);
  if (lose) {
    lose = false;
    const other = createServer().listen(ports[1], "127.0.0.1").unref();
    await new Promise((r) => other.once("listening", r));
  }
  return ports;
}

let daemon, ports, url;
async function startDaemon() {
  const got = await serve({
    ports, // the same ones after a stop
    pick,
    configure,
    start: () => (daemon = spawn(bin, ["serve", "-quiet"], { env: daemonEnv, stdio: ["ignore", "inherit", "pipe"] })),
    ready: async ([, push]) => {
      const r = await fetch(`http://127.0.0.1:${push}/v1/`);
      return r.ok && (await r.json()).receiptKeys?.length > 0;
    },
  });
  ports = got.ports;
  url = `http://127.0.0.1:${ports[1]}`;
}
async function stopDaemon() {
  if (!daemon || daemon.exitCode !== null) return;
  const done = new Promise((r) => daemon.once("exit", r));
  daemon.kill("SIGTERM");
  await done;
}
process.on("exit", () => daemon?.exitCode === null && daemon.kill("SIGKILL"));
await startDaemon();
console.log(`# ferrybox serve answers at ${url}`);
const caps = await (await fetch(`${url}/v1/`)).json();
const daemonKeys = caps.receiptKeys.map((k) => k.key);

const state = join(root, "state");
const outbox = join(root, "outbox");
const logs = [];
const ferry = (extra = {}) =>
  new fb.Ferry({ url, tenant: "acme", token, state, outbox, retry: { baseDelayMs: 5, attempts: 2 }, log: (m) => (process.env.E2E_VERBOSE ? console.log(`     | ${m}`) : logs.push(m)), ...extra });

// --- the data ---

const sha = (b) => createHash("sha256").update(b).digest("hex");
const src = join(root, "src");
mkdirSync(join(src, "nested", "deeper"), { recursive: true });
mkdirSync(join(src, "empty-dir"));
writeFileSync(join(src, "empty"), "");
writeFileSync(join(src, "small.txt"), "hello ferrybox\n");
writeFileSync(join(src, "big.bin"), randomBytes(5 * 1024 * 1024 + 123));
writeFileSync(join(src, "nested", "deeper", "naïve 文件.txt"), "unicode name\n");
writeFileSync(join(src, "run.sh"), "#!/bin/sh\necho hi\n");
chmodSync(join(src, "run.sh"), 0o755);
writeFileSync(join(src, "setuid"), "s");
chmodSync(join(src, "setuid"), 0o4755);
symlinkSync("nested/deeper", join(src, "link"));
utimesSync(join(src, "small.txt"), new Date("2024-05-06T07:08:09.123Z"), new Date("2024-05-06T07:08:09.123Z"));

function tree(dir) {
  const out = {};
  const walk = (d, rel) => {
    for (const name of readdirSync(d).sort()) {
      const p = join(d, name);
      const r = rel ? `${rel}/${name}` : name;
      const st = lstatSync(p);
      if (st.isSymbolicLink()) out[r] = { link: readlinkSync(p) };
      else if (st.isDirectory()) {
        out[r] = { dir: true, mode: st.mode & 0o7777 };
        walk(p, r);
      } else out[r] = { mode: st.mode & 0o7777, sha: sha(readFileSync(p)), mtime: Math.round(st.mtimeMs) };
    }
  };
  walk(dir, "");
  return out;
}

// SQLite: make a database with whichever tool exists, so the client's
// backup chain (node:sqlite, better-sqlite3, sqlite3 CLI) has one to copy.
const dbPath = join(root, "app.db");
let haveSqlite = false;
try {
  const { DatabaseSync } = await import("node:sqlite");
  const db = new DatabaseSync(dbPath);
  db.exec("CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT); INSERT INTO t (v) VALUES ('one'), ('two');");
  db.close();
  haveSqlite = true;
} catch {
  haveSqlite = spawnSync("sqlite3", [dbPath, "CREATE TABLE t (id INTEGER PRIMARY KEY, v TEXT); INSERT INTO t (v) VALUES ('one'), ('two');"]).status === 0;
}

async function* stream(...parts) {
  for (const p of parts) yield Buffer.from(p);
}

// --- the tests ---

let first;
test("backup: a folder, a file, stdin and SQLite in one snapshot", async () => {
  const sources = [
    { kind: "folder", name: "app", path: src },
    { kind: "file", name: "conf", path: join(src, "small.txt") },
    { kind: "stdin", name: "dump", stream: stream("line 1\n", "line 2\n"), filename: "dump.sql" },
  ];
  if (haveSqlite) sources.push({ kind: "sqlite", name: "db", path: dbPath });
  else console.log("     (no SQLite backend here: sqlite source not tested)");
  first = await ferry().backup({ job: "web", sources, labels: { host: "test" } });
  equal(first.status, "committed", `${first.code}: ${first.error}`);
  equal(first.receipt.tenant, "acme");
  equal(first.receipt.job, "web");
  equal(first.receipt.tag, first.tag);
  assert(first.filesRead >= 7, `read ${first.filesRead} files`);
  equal(first.filesReused, 0);
  // The outbox keeps nothing pending, and the done record was swept (keep_remote_days 0).
  equal((await ferry().status()).pending.length, 0);
});

test("restore: the same tree, modes and times; setuid dropped", async () => {
  const to = join(root, "restore1");
  const r = await ferry().restore({ job: "web", to });
  equal(r.skipped.length, 0, JSON.stringify(r.skipped));
  const want = tree(src);
  want.setuid.mode = 0o755;
  const got = tree(join(to, "app"));
  for (const v of [...Object.values(want), ...Object.values(got)]) if (v.dir) delete v.mode; // folder modes follow umask at creation
  deepEqual(got, want);
  equal(readFileSync(join(to, "conf", "small.txt"), "utf8"), "hello ferrybox\n");
  equal(readFileSync(join(to, "dump", "dump.sql"), "utf8"), "line 1\nline 2\n");
  if (haveSqlite) {
    const head = readFileSync(join(to, "db", "app.db")).subarray(0, 16).toString("latin1");
    equal(head, "SQLite format 3\0");
  }
});

test("ls, verify and verify --deep", async () => {
  const list = await ferry().list("web");
  equal(list.length, 1);
  equal(list[0].tag, first.tag);
  const v = await ferry().verify("web", first.tag, true);
  equal(v.missing.length, 0);
  equal(v.receipt.manifest, first.manifest);
});

test("a second backup reuses unchanged files from the index; a changed one is read", async () => {
  writeFileSync(join(src, "small.txt"), "changed\n");
  const r = await ferry().backup({ job: "web", sources: [{ kind: "folder", name: "app", path: src }] });
  equal(r.status, "committed", `${r.code}: ${r.error}`);
  equal(r.filesRead, 1, "only the changed file is read");
  equal(r.filesReused, 5, "the other five files are reused");
  assert(r.tag === first.tag || r.tag.startsWith(first.tag) || r.tag > first.tag, "a new tag");
  const to = join(root, "restore2");
  await ferry().restore({ job: "web", tag: r.tag, to });
  equal(readFileSync(join(to, "app", "small.txt"), "utf8"), "changed\n");
  equal(sha(readFileSync(join(to, "app", "big.bin"))), sha(readFileSync(join(src, "big.bin"))));
});

test("a taken tag gets .1, .2…; committing the same tag and content again is fine", async () => {
  const tag = "fixed-tag";
  const a = await ferry().backup({ job: "tags", tag, sources: [{ kind: "stdin", name: "s", stream: stream("a") }] });
  equal(a.tag, tag);
  const b = await ferry().backup({ job: "tags", tag, sources: [{ kind: "stdin", name: "s", stream: stream("b") }] });
  equal(b.status, "committed");
  equal(b.tag, `${tag}.1`);
  const c = await ferry().backup({ job: "tags", tag: "FIXED-TAG", sources: [{ kind: "stdin", name: "s", stream: stream("c") }] });
  // FIXED-TAG collides with fixed-tag, and FIXED-TAG.1 with fixed-tag.1.
  equal(c.tag, "FIXED-TAG.2", "a tag differing only in case is taken too");
});

test("offline: the snapshot waits in the outbox; send() finishes it", async () => {
  const dead = `http://127.0.0.1:${(await freePorts(1))[0]}`;
  const r = await ferry({ url: dead, retry: { baseDelayMs: 1, attempts: 1 } }).backup({
    job: "offline",
    sources: [{ kind: "stdin", name: "s", stream: stream("point in time data") }],
  });
  equal(r.status, "pending");
  const st = await ferry().status();
  equal(st.pending.length, 1);
  equal(st.pending[0].lastError, "UNAVAILABLE");
  const sent = await ferry().send();
  equal(sent.length, 1);
  equal(sent[0].status, "committed", `${sent[0].code}: ${sent[0].error}`);
  equal((await ferry().status()).pending.length, 0);
  const to = join(root, "restore3");
  await ferry().restore({ job: "offline", to });
  equal(readFileSync(join(to, "s", "stdin"), "utf8"), "point in time data");
});

test("the daemon down mid-way: drained by the next backup after it comes back", async () => {
  await stopDaemon();
  const r = await ferry({ retry: { baseDelayMs: 1, attempts: 1 } }).backup({ job: "restart", sources: [{ kind: "stdin", name: "s", stream: stream("x") }] });
  equal(r.status, "pending");
  await startDaemon();
  const r2 = await ferry().backup({ job: "restart", sources: [{ kind: "stdin", name: "s", stream: stream("y") }] });
  equal(r2.status, "committed");
  equal(r2.drained.length, 1);
  equal(r2.drained[0].status, "committed");
});

test("only trusted receipt keys clear the outbox", async () => {
  const wrong = "ed25519:" + Buffer.alloc(32, 7).toString("base64url");
  const r = await ferry({ receiptKeys: [wrong] }).backup({ job: "keys", sources: [{ kind: "stdin", name: "s", stream: stream("k") }] });
  equal(r.status, "pending");
  equal(r.code, "RECEIPT_KEY_UNTRUSTED");
  const st = await ferry().status();
  equal(st.pending[0].lastError, "RECEIPT_KEY_UNTRUSTED");
  deepEqual(st.pending[0].offeredKeys.sort(), [...daemonKeys].sort());
  // The tag is committed on the daemon; with the right key the repeat commit answers 200 and finishes.
  const sent = await ferry({ receiptKeys: daemonKeys }).send();
  equal(sent[0].status, "committed");
  equal(sent[0].tag, r.tag);
});

test("loopback daemons are never pinned", async () => {
  assert(!existsSync(join(state, "receipt-keys.json")), "no pin file for a loopback origin");
});

test("another tenant's token cannot read this tenant's snapshots", async () => {
  const other = addTenant("other");
  let err;
  try {
    await new fb.Ferry({ url, tenant: "acme", token: other, state, outbox: join(root, "outbox2"), retry: { attempts: 1 } }).list("web");
  } catch (e) {
    err = e;
  }
  assert(err instanceof fb.FerryboxError, "refused");
  assert(err.status === 401 || err.status === 403 || err.status === 404, `status ${err.status}`);
});

function runCLI(args, { input, env = {} } = {}) {
  const r = spawnSync(runtime, [cli, ...args], {
    input,
    encoding: "utf8",
    env: { ...process.env, FERRYBOX_URL: url, FERRYBOX_TENANT: "acme", FERRYBOX_TOKEN: token, FERRYBOX_STATE: state, FERRYBOX_OUTBOX: outbox, ...env },
  });
  return { code: r.status, out: r.stdout, err: r.stderr };
}

test("the CLI: backup from stdin, ls, verify, restore", async () => {
  let r = runCLI(["backup", "--job", "cli", "--stdin", "logs=today.log", "--folder", `cfg=${join(src, "nested")}`, "--label", "via=cli"], { input: "from the CLI\n" });
  equal(r.code, 0, r.err);
  assert(/committed/.test(r.out), r.out);
  r = runCLI(["ls", "cli", "--json"]);
  equal(r.code, 0, r.err);
  const list = JSON.parse(r.out);
  equal(list.length, 1);
  r = runCLI(["verify", `cli@${list[0].tag}`, "--deep"]);
  equal(r.code, 0, r.err);
  const to = join(root, "restore-cli");
  r = runCLI(["restore", "cli", "--to", to]);
  equal(r.code, 0, r.err);
  equal(readFileSync(join(to, "logs", "today.log"), "utf8"), "from the CLI\n");
  equal(readFileSync(join(to, "cfg", "deeper", "naïve 文件.txt"), "utf8"), "unicode name\n");
  r = runCLI(["ls"]);
  equal(r.code, 0, r.err);
  equal(r.out.trim(), "the outbox is empty");
});

test("the CLI: a command's output; a failing command commits nothing", async () => {
  let r = runCLI(["backup", "--job", "cmd", "--command", "out=n.txt", "--", "sh", "-c", 'echo "$1"', "sh", "a b"]);
  equal(r.code, 0, r.err);
  const to = join(root, "restore-cmd");
  r = runCLI(["restore", "cmd", "--to", to]);
  equal(r.code, 0, r.err);
  equal(readFileSync(join(to, "out", "n.txt"), "utf8"), "a b\n");
  r = runCLI(["backup", "--job", "cmd", "--command", "out", "--", "sh", "-c", "echo short; exit 4"]);
  equal(r.code, 1);
  assert(/exit status 4/.test(r.err), r.err);
  equal((await ferry().list("cmd")).length, 1);
});

test("the CLI: config on stdin, usage errors, and exit 3 when the daemon is away", async () => {
  const conf = JSON.stringify({ url, token, tenant: "acme", receiptKeys: daemonKeys });
  let r = runCLI(["ls", "web", "--config-stdin"], { input: conf, env: { FERRYBOX_TOKEN: "" } });
  equal(r.code, 0, r.err);
  r = runCLI(["backup", "--job", "x"]);
  equal(r.code, 2);
  r = runCLI(["ls", "web"], { env: { FERRYBOX_TOKEN: "" } });
  equal(r.code, 2);
  assert(/never on the command line/.test(r.err), r.err);
  const dead = `http://127.0.0.1:${(await freePorts(1))[0]}`;
  r = runCLI(["backup", "--job", "away", "--stdin", "s"], { input: "z", env: { FERRYBOX_URL: dead, FERRYBOX_CLIENT_RETRY_MS: "1", FERRYBOX_CLIENT_RETRIES: "1" } });
  equal(r.code, 3, r.err);
  r = runCLI(["ls"]);
  equal(r.code, 3);
  assert(/pending\tacme\/away@/.test(r.out), r.out);
  r = runCLI(["send"]);
  equal(r.code, 0, r.err);
});

const failed = await run();
await stopDaemon();
if (failed) console.log(logs.slice(-30).join("\n"));
process.exit(failed ? 1 : 0);
