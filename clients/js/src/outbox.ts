// The client outbox (docs/protocol.md, section 11): every blob of every
// unfinished snapshot, the pending/failed/done records, the lock with its
// heartbeat, and the sweep. Its layout is part of the protocol: any client
// version must drain what another wrote.
import { randomBytes } from "node:crypto";
import { constants as fsc, promises as fs } from "node:fs";
import { hostname, homedir } from "node:os";
import { join } from "node:path";
import { parseManifest, type Manifest } from "./manifest.js";
import { digest as digestOf, formatTime, validDigest, validName, validTag } from "./protocol.js";
import { hasZstd, zstdCompress, zstdDecompress } from "./zstd.js";

/** A snapshot waiting to be committed (section 11). */
export interface PendingRecord {
  version: 1;
  tenant: string;
  job: string;
  tag: string;
  manifest: string;
  size: number;
  created: string;
  attempts: number;
  lastAttempt?: string;
  lastError?: string;
  /** Receipt keys the daemon offered when none was trusted (RECEIPT_KEY_UNTRUSTED). */
  offeredKeys?: string[];
  /**
   * Client-private (ignored by other readers): where the sources of files
   * reused from the file index live, so a blob the daemon lost can be read
   * again. Source name to the folder's or file's absolute path.
   */
  reread?: Record<string, { kind: string; path: string }>;
}

/** A snapshot that cannot be committed; it stays until the user discards it. */
export interface FailedRecord extends PendingRecord {
  failed: string;
  reason: string;
}

export type RecordKind = "pending" | "failed" | "done";

const DAY = 24 * 60 * 60 * 1000;
const HEARTBEAT_MS = 30_000;
const STALE_MS = 10 * 60 * 1000;

const namespaceRE = /^ferrybox(-[a-z0-9]+)*$/;

/**
 * The namespace the default folders are named after, as the daemon's: $FERRYBOX_NAMESPACE, else "ferrybox".
 * A development copy (FERRYBOX_NAMESPACE=ferrybox-dev) keeps its outbox and pins apart from an installed one's.
 */
export function namespace(env: NodeJS.ProcessEnv = process.env): string {
  const ns = env.FERRYBOX_NAMESPACE;
  if (ns === undefined) return "ferrybox";
  if (ns.length > 32 || !namespaceRE.test(ns)) {
    throw new Error(`FERRYBOX_NAMESPACE=${JSON.stringify(ns)} is not a namespace: use ferrybox or ferrybox-<name> (lowercase letters, digits and hyphens, at most 32 characters)`);
  }
  return ns;
}

/** The state folder: $FERRYBOX_STATE, else $XDG_STATE_HOME/ferrybox, else ~/.local/state/ferrybox (ferrybox is the namespace()). */
export function defaultStateDir(env: NodeJS.ProcessEnv = process.env): string {
  if (env.FERRYBOX_STATE) return env.FERRYBOX_STATE;
  if (env.XDG_STATE_HOME) return join(env.XDG_STATE_HOME, namespace(env));
  return join(homedir(), ".local", "state", namespace(env));
}

/** The outbox folder: $FERRYBOX_OUTBOX, else $XDG_STATE_HOME/ferrybox/outbox, else ~/.local/state/ferrybox/outbox (ferrybox is the namespace()). */
export function defaultOutboxDir(env: NodeJS.ProcessEnv = process.env): string {
  if (env.FERRYBOX_OUTBOX) return env.FERRYBOX_OUTBOX;
  if (env.XDG_STATE_HOME) return join(env.XDG_STATE_HOME, namespace(env), "outbox");
  return join(homedir(), ".local", "state", namespace(env), "outbox");
}

const isErr = (e: unknown, code: string) => (e as NodeJS.ErrnoException | undefined)?.code === code;

async function fsyncDir(dir: string): Promise<void> {
  let h: fs.FileHandle | undefined;
  try {
    h = await fs.open(dir, "r");
    await h.sync();
  } catch {
    // not every platform can fsync a folder
  } finally {
    await h?.close();
  }
}

/** Thrown when another client took over the outbox's lock: stop at once, delete nothing. */
export class LockLostError extends Error {
  override name = "LockLostError";
}

/** Thrown when another live client holds the outbox. */
export class OutboxBusyError extends Error {
  override name = "OutboxBusyError";
}

interface LockInfo {
  pid: number;
  host: string;
  started: string;
  heartbeat: string;
}

function pidRunning(pid: number): boolean {
  try {
    process.kill(pid, 0);
    return true;
  } catch (e) {
    return isErr(e, "EPERM");
  }
}

/** What building a snapshot needs of an outbox. A pull has one that uploads at once (pull.ts). */
export type BlobSink = Pick<Outbox, "writeBlob" | "checkLock" | "tmpPath">;

/** The outbox of one machine: <dir>/v1. */
export class Outbox {
  readonly root: string;
  #lock: LockInfo | undefined;
  #timer: ReturnType<typeof setInterval> | undefined;
  #lost = false;

  private constructor(dir: string) {
    this.root = join(dir, "v1");
  }

  /** Opens (and makes) the outbox in dir. */
  static async open(dir: string = defaultOutboxDir()): Promise<Outbox> {
    const o = new Outbox(dir);
    for (const d of ["", "blobs/sha256", "pending", "failed", "done", "tmp"]) {
      await fs.mkdir(join(o.root, d), { recursive: true, mode: 0o700 });
    }
    return o;
  }

  // --- the lock ---

  get #lockPath(): string {
    return join(this.root, "lock");
  }

  /**
   * Takes the outbox's lock, or throws OutboxBusyError if a live client holds
   * it. The lock is kept fresh with a heartbeat until unlock().
   */
  async lock(): Promise<void> {
    const now = formatTime(Date.now());
    const info: LockInfo = { pid: process.pid, host: hostname(), started: now, heartbeat: now };
    for (let attempt = 0; ; attempt++) {
      try {
        const h = await fs.open(this.#lockPath, fsc.O_WRONLY | fsc.O_CREAT | fsc.O_EXCL, 0o600);
        try {
          await h.writeFile(JSON.stringify(info));
          await h.sync();
        } finally {
          await h.close();
        }
        break;
      } catch (e) {
        if (!isErr(e, "EEXIST") || attempt > 0) {
          if (isErr(e, "EEXIST")) throw new OutboxBusyError(`the outbox ${this.root} is in use by another client`);
          throw e;
        }
        const held = await this.#readLock();
        if (!(await this.#stale(held))) {
          throw new OutboxBusyError(
            `the outbox ${this.root} is in use by another client` + (held.info ? ` (pid ${held.info.pid} on ${held.info.host}, since ${held.info.started})` : ""),
          );
        }
        await fs.rm(this.#lockPath, { force: true });
      }
    }
    this.#lock = info;
    this.#lost = false;
    this.#timer = setInterval(() => void this.heartbeat(), HEARTBEAT_MS);
    this.#timer.unref?.();
  }

  async #readLock(): Promise<{ info?: LockInfo; mtime: number }> {
    try {
      const [text, st] = await Promise.all([fs.readFile(this.#lockPath, "utf8"), fs.stat(this.#lockPath)]);
      try {
        return { info: JSON.parse(text) as LockInfo, mtime: st.mtimeMs };
      } catch {
        return { mtime: st.mtimeMs };
      }
    } catch (e) {
      if (isErr(e, "ENOENT")) return { mtime: 0 };
      throw e;
    }
  }

  async #stale(held: { info?: LockInfo; mtime: number }): Promise<boolean> {
    const beat = held.info ? Date.parse(held.info.heartbeat) : NaN;
    const last = Number.isNaN(beat) ? held.mtime : beat;
    if (Date.now() - last > STALE_MS) return true;
    return held.info !== undefined && held.info.host === hostname() && Number.isInteger(held.info.pid) && !pidRunning(held.info.pid);
  }

  /**
   * Refreshes the lock's heartbeat now (a timer does it every 30 s). If
   * another client took the lock over, marks it lost: checkLock() then throws.
   */
  async heartbeat(): Promise<void> {
    if (!this.#lock || this.#lost) return;
    const held = await this.#readLock().catch(() => ({ mtime: 0 }) as { info?: LockInfo; mtime: number });
    if (!held.info || held.info.pid !== this.#lock.pid || held.info.started !== this.#lock.started) {
      this.#lost = true;
      clearInterval(this.#timer);
      return;
    }
    this.#lock.heartbeat = formatTime(Date.now());
    await this.#writeAtomic(this.#lockPath, JSON.stringify(this.#lock)).catch(() => {});
  }

  /** Throws LockLostError if another client took the lock from under us. */
  checkLock(): void {
    if (!this.#lock) throw new LockLostError("the outbox is not locked");
    if (this.#lost) throw new LockLostError("another client took over the outbox; stopping");
  }

  /** Releases the lock (only if it is still ours). */
  async unlock(): Promise<void> {
    clearInterval(this.#timer);
    if (!this.#lock || this.#lost) return;
    const held = await this.#readLock().catch(() => ({ mtime: 0 }) as { info?: LockInfo; mtime: number });
    if (held.info?.pid === this.#lock.pid && held.info.started === this.#lock.started) await fs.rm(this.#lockPath, { force: true });
    this.#lock = undefined;
  }

  // --- atomic writes ---

  async #writeAtomic(dest: string, data: Uint8Array | string): Promise<void> {
    const tmp = join(this.root, "tmp", `${randomBytes(8).toString("hex")}.tmp`);
    const h = await fs.open(tmp, fsc.O_WRONLY | fsc.O_CREAT | fsc.O_EXCL, 0o600);
    try {
      await h.writeFile(data);
      await h.sync();
    } catch (e) {
      await h.close();
      await fs.rm(tmp, { force: true });
      throw e;
    }
    await h.close();
    const dir = join(dest, "..");
    await fs.mkdir(dir, { recursive: true, mode: 0o700 });
    await fs.rename(tmp, dest);
    await fsyncDir(dir);
  }

  /** A temporary file path in the outbox (same file system), for a database backup. */
  tmpPath(suffix = ""): string {
    return join(this.root, "tmp", `${randomBytes(8).toString("hex")}${suffix}`);
  }

  // --- blobs ---

  #blobPath(digest: string): string {
    const hex = digest.slice(7);
    return join(this.root, "blobs", "sha256", hex.slice(0, 2), hex);
  }

  /** Whether the outbox holds the blob, in either form. */
  async hasBlob(digest: string): Promise<boolean> {
    const p = this.#blobPath(digest);
    for (const f of [p + ".zst", p]) {
      try {
        await fs.access(f);
        return true;
      } catch {
        // try the other form
      }
    }
    return false;
  }

  /** Writes a blob (zstd when the runtime has it) unless the outbox has it already. */
  async writeBlob(content: Uint8Array, digest = digestOf(content)): Promise<string> {
    if (await this.hasBlob(digest)) return digest;
    const p = this.#blobPath(digest);
    if (hasZstd) await this.#writeAtomic(p + ".zst", zstdCompress(content));
    else await this.#writeAtomic(p, content);
    return digest;
  }

  /**
   * A blob as stored, ready to upload as is: zstd frames or raw bytes. Undefined
   * if the outbox does not have it.
   */
  async readBlob(digest: string): Promise<{ body: Buffer; zstd: boolean } | undefined> {
    if (!validDigest(digest)) throw new Error(`bad digest ${digest}`);
    const p = this.#blobPath(digest);
    try {
      return { body: await fs.readFile(p + ".zst"), zstd: true };
    } catch (e) {
      if (!isErr(e, "ENOENT")) throw e;
    }
    try {
      return { body: await fs.readFile(p), zstd: false };
    } catch (e) {
      if (isErr(e, "ENOENT")) return undefined;
      throw e;
    }
  }

  /** A blob's content (decompressed), or undefined. */
  async readBlobContent(digest: string, maxSize: number): Promise<Buffer | undefined> {
    const b = await this.readBlob(digest);
    if (!b) return undefined;
    if (!b.zstd) return b.body;
    if (!hasZstd) throw new Error(`blob ${digest} in the outbox is zstd, which this runtime cannot read`);
    return zstdDecompress(b.body, maxSize + 1);
  }

  // --- records ---

  #recordPath(kind: RecordKind, tenant: string, job: string, tag: string): string {
    if (!validName(tenant) || !validName(job) || !validTag(tag)) throw new Error(`bad record name ${tenant}/${job}/${tag}`);
    return join(this.root, kind, tenant, job, `${tag}.json`);
  }

  /** Writes a record atomically (the pending record is the snapshot's commit point). */
  async writeRecord(kind: RecordKind, rec: PendingRecord | FailedRecord): Promise<void> {
    await this.#writeAtomic(this.#recordPath(kind, rec.tenant, rec.job, rec.tag), JSON.stringify(rec));
  }

  /** Writes a verified commit response to done/. */
  async writeDone(tenant: string, job: string, tag: string, body: Uint8Array): Promise<void> {
    await this.#writeAtomic(this.#recordPath("done", tenant, job, tag), body);
  }

  async removeRecord(kind: RecordKind, tenant: string, job: string, tag: string): Promise<void> {
    await fs.rm(this.#recordPath(kind, tenant, job, tag), { force: true });
    await fsyncDir(join(this.root, kind, tenant, job));
  }

  /**
   * Lists the records of a kind: their names and, unless the file cannot be
   * read or parsed, their contents (error says why not).
   */
  async listRecords(kind: RecordKind): Promise<{ tenant: string; job: string; tag: string; path: string; mtime: number; record?: Record<string, unknown>; error?: string }[]> {
    const out = [];
    const base = join(this.root, kind);
    for (const tenant of await readdirSafe(base)) {
      for (const job of await readdirSafe(join(base, tenant))) {
        for (const f of await readdirSafe(join(base, tenant, job))) {
          if (!f.endsWith(".json")) continue;
          const path = join(base, tenant, job, f);
          const tag = f.slice(0, -5);
          let mtime = 0;
          try {
            const text = await fs.readFile(path, "utf8");
            mtime = (await fs.stat(path)).mtimeMs;
            out.push({ tenant, job, tag, path, mtime, record: JSON.parse(text) as Record<string, unknown> });
          } catch (e) {
            out.push({ tenant, job, tag, path, mtime, error: (e as Error).message });
          }
        }
      }
    }
    return out;
  }

  /** The pending records, oldest created first. */
  async pending(): Promise<PendingRecord[]> {
    const recs = (await this.listRecords("pending")).filter((r) => r.record).map((r) => r.record as unknown as PendingRecord);
    return recs.sort((a, b) => (a.created < b.created ? -1 : a.created > b.created ? 1 : 0));
  }

  /** The failed records. */
  async failed(): Promise<FailedRecord[]> {
    return (await this.listRecords("failed")).filter((r) => r.record).map((r) => r.record as unknown as FailedRecord);
  }

  /** Moves a pending record to failed/ with a reason. */
  async fail(rec: PendingRecord, reason: string): Promise<FailedRecord> {
    const f: FailedRecord = { ...rec, failed: formatTime(Date.now()), reason };
    await this.writeRecord("failed", f);
    await this.removeRecord("pending", rec.tenant, rec.job, rec.tag);
    return f;
  }

  /** Reads and parses a manifest the outbox holds. */
  async manifest(digest: string, size: number): Promise<Manifest | undefined> {
    const b = await this.readBlobContent(digest, size);
    if (!b) return undefined;
    if (b.length !== size || digestOf(b) !== digest) throw new Error(`manifest ${digest} in the outbox is damaged`);
    return parseManifest(b);
  }

  // --- the sweep ---

  /**
   * Deletes blobs no record's manifest names that are over 24 hours old, and
   * done/ records over keepRemoteDays old (section 11). If any record or
   * manifest cannot be read, it deletes nothing and says why.
   */
  async sweep(keepRemoteDays = 0): Promise<{ blobs: number; done: number; skipped?: string }> {
    this.checkLock();
    const named = new Set<string>();
    const recs = [...(await this.listRecords("pending")), ...(await this.listRecords("failed"))];
    const done = await this.listRecords("done");
    for (const r of recs) {
      if (!r.record) return { blobs: 0, done: 0, skipped: `cannot read ${r.path}: ${r.error}` };
      const rec = r.record as unknown as PendingRecord;
      try {
        const m = validDigest(rec.manifest) ? await this.manifest(rec.manifest, rec.size) : undefined;
        if (!m) return { blobs: 0, done: 0, skipped: `${r.path}: its manifest ${rec.manifest} is not in the outbox` };
        named.add(rec.manifest);
        for (const e of m.entries) for (const b of e.blobs ?? []) named.add(b.digest);
      } catch (e) {
        return { blobs: 0, done: 0, skipped: `${r.path}: ${(e as Error).message}` };
      }
    }
    for (const r of done) {
      if (!r.record) return { blobs: 0, done: 0, skipped: `cannot read ${r.path}: ${r.error}` };
      const m = (r.record as { receipt?: { manifest?: string } }).receipt?.manifest;
      if (!validDigest(m)) return { blobs: 0, done: 0, skipped: `${r.path}: no manifest in the record` };
      named.add(m);
      // Its manifest may be gone already (swept after an earlier done); if it
      // is here, it names its blobs.
      try {
        const b = await this.readBlobContent(m, 64 << 20);
        if (b) for (const e of parseManifest(b).entries) for (const x of e.blobs ?? []) named.add(x.digest);
      } catch (e) {
        return { blobs: 0, done: 0, skipped: `${r.path}: its manifest: ${(e as Error).message}` };
      }
    }
    const cutoff = Date.now() - DAY;
    let blobs = 0;
    const dir = join(this.root, "blobs", "sha256");
    for (const pre of await readdirSafe(dir)) {
      for (const f of await readdirSafe(join(dir, pre))) {
        const d = "sha256:" + f.replace(/\.zst$/, "");
        if (named.has(d)) continue;
        const p = join(dir, pre, f);
        const st = await fs.stat(p).catch(() => undefined);
        if (!st || st.mtimeMs > cutoff) continue;
        this.checkLock();
        await fs.rm(p, { force: true });
        blobs++;
      }
    }
    let gone = 0;
    const doneCutoff = Date.now() - keepRemoteDays * DAY;
    for (const r of done) {
      if (r.mtime <= doneCutoff) {
        this.checkLock();
        await fs.rm(r.path, { force: true });
        gone++;
      }
    }
    // Temporary files a crash left behind.
    for (const f of await readdirSafe(join(this.root, "tmp"))) {
      const p = join(this.root, "tmp", f);
      const st = await fs.stat(p).catch(() => undefined);
      if (st && st.mtimeMs < cutoff) await fs.rm(p, { force: true, recursive: true });
    }
    return { blobs, done: gone };
  }
}

async function readdirSafe(dir: string): Promise<string[]> {
  try {
    return (await fs.readdir(dir)).sort();
  } catch (e) {
    if (isErr(e, "ENOENT")) return [];
    throw e;
  }
}
