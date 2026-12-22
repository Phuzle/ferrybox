// The client of a pull (docs/protocol.md, section 7.13): the daemon runs it on
// the server over ssh, and the push API's HTTP/2 goes over its stdin and
// stdout. It is built into one CommonJS file (bun run build:pull) that the
// daemon carries and sends to `node -e <loader>` (internal/sync/pull), so
// nothing is installed on the server. It writes nothing there but the file
// index and, while it copies a SQLite database, a temporary file.
import { randomBytes } from "node:crypto";
import { existsSync, mkdtempSync, promises as fs, readdirSync, readFileSync, rmSync, statSync } from "node:fs";
import * as http2 from "node:http2";
import { homedir, tmpdir } from "node:os";
import { join } from "node:path";
import { Duplex, type Readable, type Writable } from "node:stream";
import { CHUNKER_ID } from "./chunker.js";
import { Ferry } from "./ferry.js";
import { FileIndex } from "./fileindex.js";
import { FerryboxError } from "./http.js";
import { encodeManifest, manifestStats, MANIFEST_MEDIA_TYPE, sortManifest, type Manifest } from "./manifest.js";
import { defaultOutboxDir, defaultStateDir, OutboxBusyError, type BlobSink } from "./outbox.js";
import { digest as digestOf, formatTime, timeTag, validTag } from "./protocol.js";
import { verifyReceipt } from "./receipt.js";
import { buildSnapshot, type Source, type Warning } from "./sources.js";
import { CLIENT_NAME, CLIENT_VERSION } from "./version.js";
import { hasZstd, zstdCompress } from "./zstd.js";

/** What the daemon sends before this client's code. */
export interface PullConfig {
  tenant: string;
  job: string;
  sources: Source[];
  receiptKeys: string[];
  /** Exit when the daemon says nothing for this long (it pings an idle connection). */
  idleSeconds: number;
  /** Only look at the sources; send and store nothing. */
  check?: boolean;
}

/** What the daemon is told at the end, on POST /v1/pull/report. */
export interface PullReport {
  error?: string;
  code?: string;
  files?: number;
  bytes?: number;
  filesRead?: number;
  filesReused?: number;
  bytesRead?: number;
  drained?: number;
  notDrained?: number;
  warningCount?: number;
  warnings?: Warning[];
  runtime: string;
  sources?: { name: string; ok: boolean; detail: string }[];
}

/** The line that ends whatever the login printed; HTTP/2 follows it. */
export const PULL_MARKER = "FBXPULL1\n";
/** Exit status when the daemon's side is gone. */
const EXIT_GONE = 75;
const MAX_WARNINGS = 100;

const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));

/** stdin and stdout as one stream. onEnd: the daemon's side is gone. */
function pipeDuplex(input: Readable, output: Writable, onData: () => void, onEnd: () => void): Duplex {
  const d: Duplex = new Duplex({
    read() {
      input.resume();
    },
    write(c, _enc, cb) {
      output.write(c, cb);
    },
    final(cb) {
      output.end(cb);
    },
  });
  input.on("data", (c) => {
    onData();
    if (!d.push(c)) input.pause();
  });
  input.on("end", onEnd);
  input.on("close", onEnd);
  input.on("error", onEnd);
  output.on("error", onEnd);
  return d;
}

/** fetch over one HTTP/2 session: only what HttpClient needs of it. */
function sessionFetch(session: http2.ClientHttp2Session, extra: () => Record<string, string>): typeof fetch {
  return ((url: string, init: RequestInit = {}) =>
    new Promise<Response>((resolve, reject) => {
      const u = new URL(url);
      const body = init.body === undefined || init.body === null ? undefined : Buffer.from(init.body as Uint8Array | string);
      const headers: http2.OutgoingHttpHeaders = { ":method": init.method ?? "GET", ":path": u.pathname + u.search };
      for (const [k, v] of Object.entries({ ...(init.headers as Record<string, string>), ...extra() })) headers[k.toLowerCase()] = v;
      if (body) headers["content-length"] = String(body.length);
      const s = session.request(headers, { endStream: !body });
      const abort = () => s.close(http2.constants.NGHTTP2_CANCEL);
      init.signal?.addEventListener("abort", abort, { once: true });
      let status = 0;
      const got: Record<string, string> = {};
      const parts: Buffer[] = [];
      s.on("response", (h) => {
        status = Number(h[":status"]);
        for (const [k, v] of Object.entries(h)) if (!k.startsWith(":") && v !== undefined) got[k] = String(v);
      });
      s.on("data", (c: Buffer) => parts.push(c));
      s.on("error", reject);
      s.on("close", () => {
        init.signal?.removeEventListener("abort", abort);
        if (!status) reject(new Error("the request was cut off"));
        else resolve(new Response(parts.length ? Buffer.concat(parts) : null, { status, headers: got }));
      });
      s.end(body);
    })) as typeof fetch;
}

/**
 * Takes blobs as they are cut and uploads the ones the daemon lacks, a batch
 * at a time: at most one batch is uploading while the next one fills.
 */
class DirectSink implements BlobSink {
  readonly #ferry: Ferry;
  readonly #conc: number;
  readonly #tmp: () => string;
  readonly #seen = new Set<string>();
  #batch: { digest: string; content: Uint8Array }[] = [];
  #size = 0;
  #sending: Promise<void> = Promise.resolve();
  #err: unknown;

  constructor(ferry: Ferry, conc: number, tmp: () => string) {
    this.#ferry = ferry;
    this.#conc = conc;
    this.#tmp = tmp;
  }

  checkLock(): void {
    if (this.#err) throw this.#err;
  }

  tmpPath(suffix = ""): string {
    return join(this.#tmp(), `${randomBytes(8).toString("hex")}${suffix}`);
  }

  async writeBlob(content: Uint8Array, digest = digestOf(content)): Promise<string> {
    if (this.#seen.has(digest)) return digest;
    this.#seen.add(digest);
    this.#batch.push({ digest, content });
    this.#size += content.length;
    if (this.#size >= 16 << 20 || this.#batch.length >= 1000) await this.#next();
    return digest;
  }

  async #next(): Promise<void> {
    await this.#sending;
    this.checkLock();
    const batch = this.#batch;
    this.#batch = [];
    this.#size = 0;
    this.#sending = this.#send(batch).catch((e: unknown) => {
      this.#err = e;
    });
  }

  /** Waits until every blob so far is on the daemon. */
  async flush(): Promise<void> {
    await this.#next();
    await this.#sending;
    this.checkLock();
  }

  async #send(batch: { digest: string; content: Uint8Array }[]): Promise<void> {
    if (batch.length === 0) return;
    const missing = new Set(await this.#ferry.http.missing(batch.map((b) => b.digest)));
    const todo = batch.filter((b) => missing.has(b.digest));
    let i = 0;
    const worker = async () => {
      while (i < todo.length) {
        const { digest, content } = todo[i++]!;
        await this.#ferry.http.putBlob(digest, content.length, hasZstd ? zstdCompress(content) : content, hasZstd);
      }
    };
    await Promise.all(Array.from({ length: Math.min(this.#conc, todo.length) }, worker));
  }
}

const TMP_PREFIX = "ferrybox-pull-";

/** Deletes temporary folders of pulls that were killed outright, a day later. */
function sweepTmp(): void {
  const uid = process.getuid?.();
  try {
    for (const name of readdirSync(tmpdir())) {
      if (!name.startsWith(TMP_PREFIX)) continue;
      const p = join(tmpdir(), name);
      const st = statSync(p, { throwIfNoEntry: false });
      if (st?.isDirectory() && st.uid === uid && Date.now() - st.mtimeMs > 24 * 60 * 60_000) rmSync(p, { recursive: true, force: true });
    }
  } catch {
    // someone else's, or gone
  }
}

/** Whether process pid runs as this user in every way. */
function sameUser(pid: string): boolean {
  // Not the owner of /proc/<pid>: a process can make root own that.
  const ids = /^Uid:\s+(\d+)\s+(\d+)\s+(\d+)\s+(\d+)$/m.exec(readFileSync(`/proc/${pid}/status`, "utf8"));
  const me = String(process.getuid?.());
  return ids !== null && ids.slice(1).every((id) => id === me);
}

/**
 * The app's process says where its outbox and its node_modules
 * (better-sqlite3) are: takes its settings and folder over. Returns false
 * when the app runs as another user than this client, which may have more
 * rights: then nothing the app could have written may be loaded or obeyed.
 */
function appProcess(): boolean {
  // A container's HOME may be the app user's, while this is root.
  if (process.getuid?.() === 0 && statSync(homedir(), { throwIfNoEntry: false })?.uid !== 0) process.env.HOME = "/root";
  const pid = process.env.FERRYBOX_PULL_PID;
  delete process.env.FERRYBOX_PULL_PID;
  if (!pid || !/^[0-9]+$/.test(pid)) return true; // files on the host
  const own = () => {
    if (!sameUser(pid)) return false;
    // In a container the app may be any process: root's PID 1 may have
    // started it as another user.
    if (pid !== "1") return true;
    return readdirSync("/proc").every((p) => {
      if (!/^[0-9]+$/.test(p)) return true;
      try {
        return sameUser(p);
      } catch {
        return !existsSync(`/proc/${p}`); // it has just ended
      }
    });
  };
  try {
    if (!own()) return false;
  } catch {
    return false;
  }
  const dir = process.cwd();
  try {
    const env = readFileSync(`/proc/${pid}/environ`, "utf8").split("\0");
    process.chdir(`/proc/${pid}/cwd`);
    if (!own()) throw new Error("it changed");
    for (const kv of env) {
      const eq = kv.indexOf("=");
      if (APP_ENV.includes(kv.slice(0, eq))) process.env[kv.slice(0, eq)] = kv.slice(eq + 1);
    }
    return true;
  } catch {
    process.chdir(dir);
    return false;
  }
}

/**
 * A container's TMPDIR may be the app user's folder while this is root: that
 * user could swap what is made in it, and have root write elsewhere.
 */
function ownTmp(): void {
  if (process.getuid?.() !== 0) return;
  try {
    if (statSync(tmpdir()).uid === 0) return;
  } catch {
    // not there: not used either
  }
  for (const k of ["TMPDIR", "TMP", "TEMP"]) delete process.env[k];
}

const APP_ENV = ["FERRYBOX_OUTBOX", "FERRYBOX_STATE", "FERRYBOX_NAMESPACE", "XDG_STATE_HOME"];

function expandHome(p: string): string {
  return p === "~" ? homedir() : p.startsWith("~/") ? join(homedir(), p.slice(2)) : p;
}

/** Runs one pull over input and output, then ends the process. */
export async function run(cfg: PullConfig, input: Readable, output: Writable): Promise<void> {
  // node:sqlite prints a warning about being experimental.
  process.removeAllListeners("warning");
  // Files made here are for this user only (the copy of a SQLite database).
  process.umask(0o077);
  const own = appProcess();
  const log = (msg: string) => process.stderr.write(`${msg}\n`);
  if (!own) {
    // In a container these are the app's too.
    for (const k of APP_ENV) delete process.env[k];
    ownTmp();
    log("the app does not run as the user of this login, or its process cannot be read, so its own Node, modules, settings and outbox are not used");
  }

  let tmp: string | undefined;
  const stop = new AbortController();
  process.on("exit", () => {
    stop.abort(); // kills a command that still runs
    if (tmp) rmSync(tmp, { recursive: true, force: true });
  });
  let ending = false;
  const gone = (why: string) => {
    if (ending) return;
    ending = true;
    try {
      process.stderr.write(`${why}; stopping\n`);
    } catch {
      // stderr is gone too
    }
    process.exit(EXIT_GONE);
  };
  process.stderr.on("error", () => {});
  for (const sig of ["SIGTERM", "SIGINT", "SIGHUP"] as const) process.on(sig, () => gone(`got ${sig}`));

  // A dead network ends nothing by itself: the daemon pings a quiet
  // connection, so silence means it is gone. Counted in ticks, so that a
  // busy or suspended process does not take its own pause for silence.
  let quiet = 0;
  const ticks = 10;
  setInterval(() => {
    if (++quiet > ticks) gone(`nothing from the daemon for ${cfg.idleSeconds} s`);
  }, (cfg.idleSeconds * 1000) / ticks).unref();

  const pipe = pipeDuplex(input, output, () => (quiet = 0), () => gone("the connection to the daemon ended"));
  output.write(PULL_MARKER);
  const session = http2.connect("http://localhost", { createConnection: () => pipe });
  session.on("error", (e) => gone(`the connection to the daemon failed: ${e.message}`));
  session.on("close", () => gone("the connection to the daemon closed"));

  let phase = "drain";
  const ferry = new Ferry({
    url: "http://localhost",
    tenant: cfg.tenant,
    token: "",
    receiptKeys: cfg.receiptKeys,
    fetch: sessionFetch(session, () => ({ "ferrybox-pull": phase })),
    retry: { attempts: 4 },
    log,
  });
  const runtime = process.versions.bun ? `bun ${process.versions.bun}` : `node ${process.versions.node}`;
  let report: PullReport = { runtime };
  try {
    const sources = cfg.sources.map((s) => {
      if (!("path" in s)) return s;
      return { ...s, path: expandHome(s.path), ...(s.kind === "sqlite" && !own ? { appDir: null } : {}) };
    });
    if (cfg.check) {
      report.sources = await Promise.all(sources.map(look));
    } else {
      sweepTmp();
      if (own) await drain(ferry, report, log);
      phase = "backup";
      await backup(ferry, cfg, sources, report, () => (tmp ??= mkdtempSync(join(tmpdir(), TMP_PREFIX))), stop.signal, log);
    }
  } catch (e) {
    report = { ...report, error: errMsg(e), code: e instanceof FerryboxError ? e.code : "CLIENT_ERROR" };
  }
  const res = await ferry.http.request("POST", "/v1/pull/report", { body: JSON.stringify(report), headers: { "Content-Type": "application/json" } });
  await res.body?.cancel();
  ending = true;
  session.close(() => process.exit(report.error ? 1 : 0));
}

async function look(s: Source): Promise<{ name: string; ok: boolean; detail: string }> {
  if (!("path" in s)) return { name: s.name, ok: true, detail: `${s.kind} (tried at the first backup)` };
  try {
    const st = await fs.stat(s.path);
    if (s.kind === "folder") {
      if (!st.isDirectory()) return { name: s.name, ok: false, detail: `${s.path} is not a folder` };
      await fs.readdir(s.path);
    } else {
      if (!st.isFile()) return { name: s.name, ok: false, detail: `${s.path} is not a file` };
      await fs.access(s.path, fs.constants.R_OK);
    }
    return { name: s.name, ok: true, detail: s.path };
  } catch (e) {
    return { name: s.name, ok: false, detail: errMsg(e) };
  }
}

/** Sends what failed pushes of this app left in its outbox, if it has one. */
async function drain(ferry: Ferry, report: PullReport, log: (msg: string) => void): Promise<void> {
  if (!existsSync(join(defaultOutboxDir(), "v1"))) return;
  try {
    const rs = await ferry.send();
    report.drained = rs.filter((r) => r.status === "committed").length;
    report.notDrained = rs.length - report.drained;
  } catch (e) {
    if (e instanceof OutboxBusyError) log("the app is sending a backup of its own; its outbox is left to it");
    else log(`the outbox could not be sent: ${errMsg(e)}`);
  }
}

async function backup(ferry: Ferry, cfg: PullConfig, sources: Source[], report: PullReport, tmp: () => string, signal: AbortSignal, log: (msg: string) => void): Promise<void> {
  // A source that is not there is a failed backup, not an empty one.
  for (const s of await Promise.all(sources.map(look))) if (!s.ok) throw new Error(`source ${s.name}: ${s.detail}`);
  const created = new Date();
  const sink = new DirectSink(ferry, (await ferry.http.capabilities()).limits?.uploadConcurrency ?? 6, tmp);
  const index = await FileIndex.load(FileIndex.pathFor(defaultStateDir(), cfg.tenant, cfg.job));
  const built = await buildSnapshot(sources, { outbox: sink, index, missing: (d) => ferry.http.missing(d), log, signal });

  // Nor may one have become unreadable since.
  for (const w of built.warnings) {
    const s = sources.find((s) => w.path === s.name || (s.kind === "file" && w.path.startsWith(`${s.name}/`)));
    if (s) throw new Error(`source ${s.name}: ${w.message}`);
  }
  for (const w of built.warnings.slice(0, MAX_WARNINGS)) log(`${w.path}: ${w.message}`);

  const m: Manifest = sortManifest({
    schemaVersion: 1,
    mediaType: MANIFEST_MEDIA_TYPE,
    chunker: CHUNKER_ID,
    created: formatTime(created),
    client: { name: CLIENT_NAME, version: CLIENT_VERSION },
    sources: built.sources,
    entries: built.entries,
  });
  const { bytes, digest: manifest } = encodeManifest(m);
  await sink.writeBlob(bytes, manifest);
  await sink.flush();

  const base = timeTag(created);
  for (let n = 0, tag = base; ; tag = `${base}.${++n}`) {
    if (!validTag(tag) || n > 1000) throw new Error(`no free tag after ${base}`);
    try {
      const { body } = await ferry.http.commit(cfg.job, tag, manifest, bytes.length);
      verifyReceipt(body, { tenant: cfg.tenant, job: cfg.job, tag, manifest }, cfg.receiptKeys);
      break;
    } catch (e) {
      if (!(e instanceof FerryboxError && e.code === "TAG_EXISTS")) throw e;
    }
  }
  index.files.clear();
  for (const [k, v] of built.index) index.files.set(k, v);
  await index.save().catch((e) => log(`cannot save the file index, so the next backup reads every file: ${errMsg(e)}`));

  const st = manifestStats(m);
  Object.assign(report, {
    files: st.files,
    bytes: st.bytes,
    filesRead: built.stats.filesRead,
    filesReused: built.stats.filesReused,
    bytesRead: built.stats.bytesRead,
    warningCount: built.warnings.length,
    warnings: built.warnings.slice(0, MAX_WARNINGS),
  });
}
