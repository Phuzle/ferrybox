// The client: back up sources through the outbox, drain it, and restore,
// list and verify snapshots (docs/protocol.md, sections 7.12, 8.3 and 11).
import { createReadStream, promises as fs } from "node:fs";
import { join } from "node:path";
import { CHUNKER_ID, chunkStream } from "./chunker.js";
import { FileIndex } from "./fileindex.js";
import { FerryboxError, HttpClient, isLoopbackHost, type Capabilities, type RetryOptions, type SnapshotListItem } from "./http.js";
import { encodeManifest, ManifestError, manifestStats, MANIFEST_MEDIA_TYPE, parseManifest, sortManifest, type Manifest } from "./manifest.js";
import { defaultOutboxDir, defaultStateDir, Outbox, type PendingRecord } from "./outbox.js";
import { digest, formatTime, timeTag, validName, validTag } from "./protocol.js";
import { ReceiptError, validKeyId, verifyReceipt, type Receipt } from "./receipt.js";
import { restoreTree, type RestoreResult } from "./restore.js";
import { loadHint } from "./databases.js";
import { buildSnapshot, type Source, type Warning } from "./sources.js";
import { CLIENT_NAME, CLIENT_VERSION } from "./version.js";

export interface FerryOptions {
  /** The daemon's push URL, e.g. https://backup.example.com (HTTPS unless loopback). */
  url: string;
  tenant: string;
  /** The tenant's token. Never put it on a command line. */
  token: string;
  /** Receipt keys to trust (ed25519:…). Without them the client pins the daemon's keys on first use. */
  receiptKeys?: string[];
  /** The outbox folder (default $FERRYBOX_OUTBOX, else the state folder's outbox). */
  outbox?: string;
  /** The state folder: pins and the file index (default $FERRYBOX_STATE, else $XDG_STATE_HOME/ferrybox, else ~/.local/state/ferrybox). */
  state?: string;
  /** Allow plain HTTP to a host that is not loopback. */
  insecure?: boolean;
  /** Labels for every snapshot. */
  labels?: Record<string, string>;
  /** Days to keep done/ records (default 0). */
  keepRemoteDays?: number;
  retry?: RetryOptions;
  /** Sends the requests instead of the global fetch; then no token is needed (a pull, pull.ts). */
  fetch?: typeof fetch;
  /** Progress and warnings; default none. */
  log?: (msg: string) => void;
}

export interface BackupOptions {
  job: string;
  sources: Source[];
  /** Default: the time tag, e.g. 20261218T100000Z. */
  tag?: string;
  labels?: Record<string, string>;
  /** Read every file again even if the index says it is unchanged. */
  noIndex?: boolean;
  /**
   * Aborting it stops the run while it reads its sources, and any command they
   * run: nothing is recorded, and backup() rejects. Once the snapshot is in
   * the outbox it is kept, and sent, as always.
   */
  signal?: AbortSignal;
}

/** What happened to one snapshot in a drain. */
export interface DrainResult {
  tenant: string;
  job: string;
  /** The tag committed (with .1, .2… if the time tag was taken), or the tag tried. */
  tag: string;
  manifest: string;
  status: "committed" | "pending" | "failed";
  receipt?: Receipt;
  error?: string;
  code?: string;
}

export interface BackupResult extends DrainResult {
  warnings: Warning[];
  files: number;
  bytes: number;
  filesRead: number;
  filesReused: number;
  bytesRead: number;
  /** Earlier snapshots this run drained from the outbox. */
  drained: DrainResult[];
}

/** A database dump among the restored files, and how to load it (docs/site/sync/databases.md). */
export interface RestoredDump {
  path: string;
  kind: string;
  load: string;
}

export interface OutboxStatus {
  pending: PendingRecord[];
  failed: (PendingRecord & { failed: string; reason: string })[];
}

const errMsg = (e: unknown) => (e instanceof Error ? e.message : String(e));
const errCode = (e: unknown) => (e instanceof FerryboxError || e instanceof ReceiptError ? e.code : e instanceof Error ? "CLIENT_ERROR" : "ERROR");

async function pool<T>(items: T[], n: number, fn: (t: T) => Promise<void>): Promise<void> {
  let i = 0;
  const worker = async () => {
    while (i < items.length) await fn(items[i++]!);
  };
  await Promise.all(Array.from({ length: Math.max(1, Math.min(n, items.length)) }, worker));
}

export class Ferry {
  readonly http: HttpClient;
  readonly tenant: string;
  readonly stateDir: string;
  readonly outboxDir: string;
  readonly #opts: FerryOptions;
  readonly #log: (msg: string) => void;
  #caps: Capabilities | undefined;

  constructor(opts: FerryOptions) {
    if (!validName(opts.tenant)) throw new Error(`tenant ${JSON.stringify(opts.tenant)}: use a-z, 0-9 and "-", starting with a letter or digit`);
    if (!opts.token && !opts.fetch) throw new Error("no token");
    for (const k of opts.receiptKeys ?? []) if (!validKeyId(k)) throw new Error(`receipt key ${JSON.stringify(k)}: want ed25519:<43 base64url characters>`);
    this.#opts = opts;
    this.#log = opts.log ?? (() => {});
    this.http = new HttpClient({ url: opts.url, tenant: opts.tenant, token: opts.token, insecure: opts.insecure ?? false, retry: opts.retry ?? {}, log: this.#log, ...(opts.fetch ? { fetch: opts.fetch } : {}) });
    this.tenant = opts.tenant;
    this.stateDir = opts.state ?? defaultStateDir();
    this.outboxDir = opts.outbox ?? (process.env.FERRYBOX_OUTBOX || !opts.state ? defaultOutboxDir() : join(opts.state, "outbox"));
  }

  // --- receipt keys (section 8.3) ---

  async #capabilities(): Promise<Capabilities> {
    this.#caps ??= await this.http.capabilities();
    return this.#caps;
  }

  get #pinFile(): string {
    return join(this.stateDir, "receipt-keys.json");
  }

  async #readPins(): Promise<Record<string, string[]>> {
    try {
      return JSON.parse(await fs.readFile(this.#pinFile, "utf8")) as Record<string, string[]>;
    } catch (e) {
      if ((e as NodeJS.ErrnoException).code === "ENOENT") return {};
      throw new Error(`cannot read the pinned receipt keys in ${this.#pinFile}: ${errMsg(e)}`);
    }
  }

  /** The receipt keys to trust: configured, else pinned, else the daemon's (pinned now unless loopback). */
  async trustedKeys(): Promise<string[]> {
    if (this.#opts.receiptKeys?.length) return this.#opts.receiptKeys;
    const origin = this.http.origin;
    const loopback = isLoopbackHost(this.http.base.hostname);
    if (!loopback) {
      const pinned = (await this.#readPins())[origin];
      if (pinned?.length) return pinned;
    }
    const offered = (await this.#capabilities()).receiptKeys?.map((k) => k.key).filter(validKeyId) ?? [];
    if (offered.length === 0) throw new FerryboxError("the daemon lists no receipt keys, and none is configured", "RECEIPT_KEY_UNTRUSTED");
    if (!loopback) {
      const pins = await this.#readPins();
      if (!pins[origin]?.length) {
        pins[origin] = offered;
        await fs.mkdir(this.stateDir, { recursive: true, mode: 0o700 });
        const tmp = `${this.#pinFile}.${process.pid}.tmp`;
        await fs.writeFile(tmp, JSON.stringify(pins, null, 2) + "\n", { mode: 0o600 });
        await fs.rename(tmp, this.#pinFile);
        this.#log(`pinned the receipt keys of ${origin}: ${offered.join(", ")}`);
      }
      return pins[origin]!;
    }
    return offered;
  }

  // --- backup and drain ---

  async #withOutbox<T>(fn: (o: Outbox) => Promise<T>): Promise<T> {
    const o = await Outbox.open(this.outboxDir);
    await o.lock();
    try {
      return await fn(o);
    } finally {
      await o.unlock();
    }
  }

  /** Whether the daemon answers (capabilities); logs why not. */
  async #online(): Promise<boolean> {
    try {
      const caps = await this.#capabilities();
      if (caps.protocol !== 1 && !(caps.versions ?? []).includes(1)) throw new FerryboxError("the daemon does not speak protocol 1", "UNSUPPORTED_PROTOCOL");
      if (caps.chunkers && !caps.chunkers.includes(CHUNKER_ID)) throw new FerryboxError(`the daemon does not accept ${CHUNKER_ID}`, "UNSUPPORTED_CHUNKER");
      return true;
    } catch (e) {
      this.#log(`cannot reach ${this.http.origin}: ${errMsg(e)}`);
      return false;
    }
  }

  /**
   * Backs up sources as one snapshot of job: every blob goes to the outbox
   * first, then the snapshot is sent. If the daemon is away, the snapshot
   * stays pending in the outbox and the next backup or send() finishes it.
   */
  async backup(opts: BackupOptions): Promise<BackupResult> {
    if (!validName(opts.job)) throw new Error(`job ${JSON.stringify(opts.job)}: use a-z, 0-9 and "-", starting with a letter or digit`);
    if (opts.sources.length === 0) throw new Error("nothing to back up: give at least one source");
    const created = new Date();
    const tag = opts.tag ?? timeTag(created);
    if (!validTag(tag) || tag === "latest") throw new Error(`tag ${JSON.stringify(tag)} is not valid`);
    return this.#withOutbox(async (outbox) => {
      const online = await this.#online();
      const drained = online ? await this.#drainAll(outbox, online) : [];

      const indexPath = FileIndex.pathFor(this.stateDir, this.tenant, opts.job);
      const index = opts.noIndex ? undefined : await FileIndex.load(indexPath);
      const built = await buildSnapshot(opts.sources, {
        outbox,
        ...(index ? { index } : {}),
        ...(online ? { missing: (d: string[]) => this.http.missing(d) } : {}),
        log: this.#log,
        ...(opts.signal ? { signal: opts.signal } : {}),
      });
      opts.signal?.throwIfAborted();
      for (const w of built.warnings) this.#log(`${w.path}: ${w.message}`);
      const labels = { ...this.#opts.labels, ...opts.labels };
      const m: Manifest = sortManifest({
        schemaVersion: 1,
        mediaType: MANIFEST_MEDIA_TYPE,
        chunker: CHUNKER_ID,
        created: formatTime(created),
        client: { name: CLIENT_NAME, version: CLIENT_VERSION },
        ...(Object.keys(labels).length ? { labels } : {}),
        sources: built.sources,
        entries: built.entries,
      });
      const { bytes, digest: manifest } = encodeManifest(m);
      outbox.checkLock();
      await outbox.writeBlob(bytes, manifest);
      const rec: PendingRecord = {
        version: 1,
        tenant: this.tenant,
        job: opts.job,
        tag,
        manifest,
        size: bytes.length,
        created: formatTime(created),
        attempts: 0,
        ...(Object.keys(built.reread).length ? { reread: built.reread } : {}),
      };
      await outbox.writeRecord("pending", rec);

      let result: DrainResult;
      if (online) {
        result = await this.#drain(outbox, rec, m);
      } else {
        await this.#recordAttempt(outbox, rec, "UNAVAILABLE");
        result = { tenant: this.tenant, job: opts.job, tag, manifest, status: "pending", error: `cannot reach ${this.http.origin}`, code: "UNAVAILABLE" };
      }
      if (result.status === "committed" && index) {
        index.files.clear();
        for (const [k, v] of built.index) index.files.set(k, v);
        await index.save().catch((e) => this.#log(`cannot save the file index: ${errMsg(e)}`));
      }
      await this.#sweep(outbox);
      const st = manifestStats(m);
      return { ...result, warnings: built.warnings, files: st.files, bytes: st.bytes, ...built.stats, drained };
    });
  }

  /** Sends every pending snapshot of this tenant in the outbox. */
  async send(): Promise<DrainResult[]> {
    return this.#withOutbox(async (outbox) => {
      const online = await this.#online();
      const out = await this.#drainAll(outbox, online);
      await this.#sweep(outbox);
      return out;
    });
  }

  /** The outbox's pending and failed snapshots (all tenants). */
  async status(): Promise<OutboxStatus> {
    const o = await Outbox.open(this.outboxDir);
    return { pending: await o.pending(), failed: await o.failed() };
  }

  async #sweep(outbox: Outbox): Promise<void> {
    try {
      const r = await outbox.sweep(this.#opts.keepRemoteDays ?? 0);
      if (r.skipped) this.#log(`outbox sweep skipped: ${r.skipped}`);
    } catch (e) {
      this.#log(`outbox sweep failed: ${errMsg(e)}`);
    }
  }

  async #drainAll(outbox: Outbox, online: boolean): Promise<DrainResult[]> {
    const out: DrainResult[] = [];
    for (const rec of await outbox.pending()) {
      if (rec.tenant !== this.tenant) {
        this.#log(`${rec.job}@${rec.tag} in the outbox is of another app (${rec.tenant}): left alone`);
        continue;
      }
      if (!online) {
        await this.#recordAttempt(outbox, rec, "UNAVAILABLE");
        out.push({ tenant: rec.tenant, job: rec.job, tag: rec.tag, manifest: rec.manifest, status: "pending", error: `cannot reach ${this.http.origin}`, code: "UNAVAILABLE" });
        continue;
      }
      out.push(await this.#drain(outbox, rec));
    }
    for (const f of await outbox.failed()) {
      if (f.tenant === this.tenant) this.#log(`failed snapshot ${f.job}@${f.tag} stays in the outbox: ${f.reason}`);
    }
    return out;
  }

  async #recordAttempt(outbox: Outbox, rec: PendingRecord, error: string, offeredKeys?: string[]): Promise<void> {
    rec.attempts++;
    rec.lastAttempt = formatTime(Date.now());
    rec.lastError = error;
    if (offeredKeys) rec.offeredKeys = offeredKeys;
    else delete rec.offeredKeys;
    await outbox.writeRecord("pending", rec);
  }

  /**
   * The content of a blob a snapshot names: from the outbox, else (a file the
   * index said was unchanged) read again from its source. Undefined if
   * neither has it; throws if the file changed.
   */
  async #blobBody(outbox: Outbox, rec: PendingRecord, m: Manifest, d: string): Promise<{ body: Buffer; zstd: boolean; size: number } | undefined> {
    const size = m.entries.flatMap((e) => e.blobs ?? []).find((b) => b.digest === d)?.size;
    const stored = await outbox.readBlob(d);
    if (stored) return { ...stored, size: size ?? (d === rec.manifest ? rec.size : 0) };
    if (size === undefined) return undefined;
    for (const e of m.entries) {
      if (!e.blobs?.some((b) => b.digest === d)) continue;
      const slash = e.path.indexOf("/");
      const src = rec.reread?.[e.path.slice(0, slash)];
      if (!src) continue;
      const file = src.kind === "folder" ? join(src.path, ...e.path.slice(slash + 1).split("/")) : src.path;
      this.#log(`${e.path}: the daemon lost a blob of this unchanged file; reading it again`);
      let i = 0;
      for await (const c of chunkStream(createReadStream(file, { highWaterMark: 1 << 20 }))) {
        const want = e.blobs[i++];
        const got = digest(c);
        if (!want || want.digest !== got) throw new FerryboxError(`${e.path} changed since it was indexed; the snapshot cannot be completed`, "FILE_CHANGED");
        await outbox.writeBlob(c, got);
      }
      if (i !== e.blobs.length) throw new FerryboxError(`${e.path} changed since it was indexed; the snapshot cannot be completed`, "FILE_CHANGED");
      const again = await outbox.readBlob(d);
      if (again) return { ...again, size };
    }
    return undefined;
  }

  async #upload(outbox: Outbox, rec: PendingRecord, m: Manifest, digests: string[]): Promise<void> {
    const conc = this.#caps?.limits?.uploadConcurrency ?? 6;
    await pool(digests, conc, async (d) => {
      outbox.checkLock();
      const b = await this.#blobBody(outbox, rec, m, d);
      if (!b) throw new FerryboxError(`blob ${d} is in neither the outbox nor a source that can be read again`, "BLOB_LOST");
      await this.http.putBlob(d, b.size, b.body, b.zstd);
    });
  }

  /** Drains one pending record (section 11, Draining). */
  async #drain(outbox: Outbox, rec: PendingRecord, known?: Manifest): Promise<DrainResult> {
    const base: DrainResult = { tenant: rec.tenant, job: rec.job, tag: rec.tag, manifest: rec.manifest, status: "pending" };
    let m: Manifest | undefined;
    try {
      outbox.checkLock();
      try {
        m = known ?? (await outbox.manifest(rec.manifest, rec.size));
      } catch (e) {
        // A damaged or invalid manifest never gets better: fail the record.
        if (e instanceof ManifestError || /damaged/.test(errMsg(e))) throw new FerryboxError(`its manifest in the outbox: ${errMsg(e)}`, "BLOB_LOST");
        throw e;
      }
      if (!m) throw new FerryboxError(`its manifest ${rec.manifest} is not in the outbox`, "BLOB_LOST");
      const all = [...new Set(m.entries.flatMap((e) => (e.blobs ?? []).map((b) => b.digest)))];
      await this.#upload(outbox, rec, m, await this.http.missing(all));
      if ((await this.http.missing([rec.manifest])).length) await this.#upload(outbox, rec, m, [rec.manifest]);

      let tag = rec.tag;
      for (let n = 1, fixes = 0; ; ) {
        outbox.checkLock();
        try {
          const { body } = await this.http.commit(rec.job, tag, rec.manifest, rec.size);
          const receipt = verifyReceipt(body, { tenant: rec.tenant, job: rec.job, tag, manifest: rec.manifest }, await this.trustedKeys());
          await outbox.writeDone(rec.tenant, rec.job, tag, body);
          await outbox.removeRecord("pending", rec.tenant, rec.job, rec.tag);
          this.#log(`committed ${rec.job}@${tag} (${receipt.files} files, ${receipt.bytes} bytes)`);
          return { ...base, tag, status: "committed", receipt };
        } catch (e) {
          if (e instanceof FerryboxError && e.code === "TAG_EXISTS" && n <= 1000) {
            // Another manifest holds this tag (or one differing only in case):
            // try the next suffix. A repeat of an earlier try answers 200.
            tag = `${rec.tag}.${n++}`;
            if (!validTag(tag)) throw e;
            continue;
          }
          if (e instanceof FerryboxError && e.code === "BLOB_UNKNOWN" && fixes++ < 3) {
            const missing = Array.isArray(e.detail.missing) ? (e.detail.missing as string[]) : [];
            await this.#upload(outbox, rec, m, missing);
            continue;
          }
          throw e;
        }
      }
    } catch (e) {
      if (e instanceof ReceiptError) {
        const code = e.code;
        this.#log(`${rec.job}@${rec.tag}: ${e.message}${e.offered.length ? ` (the daemon offered ${e.offered.join(", ")})` : ""}; the snapshot stays in the outbox`);
        await this.#recordAttempt(outbox, rec, code, e.offered.length ? e.offered : undefined);
        return { ...base, error: e.message, code };
      }
      if (e instanceof FerryboxError && (e.code === "BLOB_LOST" || e.code === "FILE_CHANGED" || e.code === "MANIFEST_INVALID" || e.code === "MANIFEST_BLOB_UNKNOWN")) {
        const f = await outbox.fail(rec, `${e.code}: ${e.message}`);
        this.#log(`${rec.job}@${rec.tag} cannot be committed and moved to failed/: ${f.reason}`);
        return { ...base, status: "failed", error: e.message, code: e.code };
      }
      if (e instanceof Error && e.name === "LockLostError") throw e;
      await this.#recordAttempt(outbox, rec, errCode(e));
      this.#log(`${rec.job}@${rec.tag}: ${errMsg(e)}; it stays in the outbox`);
      return { ...base, error: errMsg(e), code: errCode(e) };
    }
  }

  // --- reading snapshots ---

  /** A snapshot's verified receipt (tag may be "latest"). */
  async receipt(job: string, tag = "latest"): Promise<Receipt> {
    const body = await this.http.snapshot(job, tag);
    return verifyReceipt(body, { tenant: this.tenant, job, tag: tag === "latest" ? undefined : tag }, await this.trustedKeys());
  }

  /** A snapshot's verified receipt and manifest. */
  async manifest(job: string, tag = "latest"): Promise<{ receipt: Receipt; manifest: Manifest }> {
    const receipt = await this.receipt(job, tag);
    const bytes = await this.http.getBlob(receipt.manifest);
    return { receipt, manifest: parseManifest(bytes) };
  }

  /** The job's snapshots, newest first. */
  async list(job: string, max?: number): Promise<SnapshotListItem[]> {
    return this.http.snapshots(job, max);
  }

  /**
   * Checks a snapshot: its receipt, its manifest, and that the daemon has
   * every blob. With deep, downloads every blob and checks its content.
   */
  async verify(job: string, tag = "latest", deep = false): Promise<{ receipt: Receipt; files: number; blobs: number; missing: string[] }> {
    const { receipt, manifest } = await this.manifest(job, tag);
    const blobs = new Map(manifest.entries.flatMap((e) => (e.blobs ?? []).map((b) => [b.digest, b.size] as const)));
    const missing = await this.http.missing([...blobs.keys()]);
    if (deep) {
      const gone = new Set(missing);
      await pool([...blobs].filter(([d]) => !gone.has(d)), 4, async ([d, size]) => {
        await this.http.getBlob(d, size);
      });
    }
    return { receipt, files: manifestStats(manifest).files, blobs: blobs.size, missing };
  }

  /** Restores a snapshot into a new or empty folder. */
  async restore(opts: { job: string; tag?: string; to: string; keepSetID?: boolean; sources?: string[] }): Promise<RestoreResult & { receipt: Receipt; dumps: RestoredDump[] }> {
    const { receipt, manifest } = await this.manifest(opts.job, opts.tag ?? "latest");
    const r = await restoreTree(manifest, {
      to: opts.to,
      keepSetID: opts.keepSetID ?? false,
      ...(opts.sources ? { sources: opts.sources } : {}),
      blob: (d, size) => this.http.getBlob(d, size),
      log: this.#log,
    });
    const dumps = manifest.sources.flatMap((s) => {
      const load = loadHint(s.kind);
      const path = manifest.entries.find((e) => e.path.startsWith(`${s.name}/`))?.path;
      return load && path && (!opts.sources || opts.sources.includes(s.name)) ? [{ path, kind: s.kind, load }] : [];
    });
    return { ...r, receipt, dumps };
  }
}
