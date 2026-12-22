// The push API (docs/protocol.md, section 7) over fetch, with the retry rules
// of section 7.12.
import { MANIFEST_MAX_BYTES } from "./manifest.js";
import { digest as digestOf, PROTOCOL_VERSION, validDigest } from "./protocol.js";
import { RECEIPT_MAX_BYTES } from "./receipt.js";
import { USER_AGENT } from "./version.js";
import { hasZstd, zstdDecompress } from "./zstd.js";

/** An error answer from the daemon, or a refusal by the client. */
export class FerryboxError extends Error {
  override name = "FerryboxError";
  constructor(
    message: string,
    /** The protocol error code (BLOB_UNKNOWN, TAG_EXISTS, …), or a client one (NETWORK, HTTP_NOT_ALLOWED, …). */
    readonly code: string,
    /** The HTTP status, 0 when there was no answer. */
    readonly status = 0,
    readonly detail: Record<string, unknown> = {},
  ) {
    super(message);
  }
}

export interface Capabilities {
  protocol: number;
  versions: number[];
  chunkers: string[];
  blobTypes: string[];
  limits: Record<string, number>;
  receiptKeys: { key: string; status: string }[];
}

export interface SnapshotListItem {
  tag: string;
  manifest: string;
  committed: string;
}

export interface RetryOptions {
  /** Attempts per request in one run; default 8. */
  attempts?: number;
  /** First backoff, doubling to maxDelayMs, with full jitter; default 1000. */
  baseDelayMs?: number;
  /** Default 60 000. */
  maxDelayMs?: number;
}

export interface HttpOptions {
  url: string;
  tenant: string;
  token: string;
  /** Allow plain HTTP to a host that is not loopback. */
  insecure?: boolean;
  retry?: RetryOptions;
  /** Per request; default 10 minutes. */
  timeoutMs?: number;
  /** Logs retries; default none. */
  log?: (msg: string) => void;
  /** Sends the requests instead of the global fetch, e.g. over a pull's pipe (pull.ts). */
  fetch?: typeof fetch;
}

const RETRY_STATUS = new Set([408, 429, 500, 502, 503, 504, 507]);
const RETRY_AFTER_MAX_MS = 10 * 60_000;

/** Whether host names this machine: 127.0.0.0/8, ::1 or localhost. */
export function isLoopbackHost(host: string): boolean {
  const h = host.replace(/^\[|\]$/g, "").toLowerCase();
  return h === "localhost" || h.endsWith(".localhost") || h === "::1" || /^127\.\d{1,3}\.\d{1,3}\.\d{1,3}$/.test(h);
}

/**
 * Checks a push URL: HTTPS, or HTTP to loopback, or HTTP anywhere with
 * insecure. Returns the base URL without a trailing slash.
 */
export function checkPushURL(url: string, insecure = false): URL {
  let u: URL;
  try {
    u = new URL(url);
  } catch {
    throw new FerryboxError(`push URL ${JSON.stringify(url)} is not a URL`, "URL_INVALID");
  }
  if (u.protocol !== "https:" && u.protocol !== "http:") throw new FerryboxError(`push URL must be https:// (got ${u.protocol})`, "URL_INVALID");
  if (u.username || u.password) throw new FerryboxError("push URL must not hold a user or password; use the token", "URL_INVALID");
  if (u.protocol === "http:" && !isLoopbackHost(u.hostname) && !insecure) {
    throw new FerryboxError(`refusing plain HTTP to ${u.host}: use https://, or set insecure if you must`, "HTTP_NOT_ALLOWED");
  }
  u.pathname = u.pathname.replace(/\/+$/, "");
  u.search = "";
  u.hash = "";
  return u;
}

const sleep = (ms: number) => new Promise<void>((r) => setTimeout(r, ms));

function retryAfterMs(h: string | null): number | undefined {
  if (!h) return undefined;
  const s = Number(h);
  if (Number.isFinite(s) && s >= 0) return Math.min(s * 1000, RETRY_AFTER_MAX_MS);
  const t = Date.parse(h);
  if (Number.isNaN(t)) return undefined;
  return Math.min(Math.max(0, t - Date.now()), RETRY_AFTER_MAX_MS);
}

async function errorOf(res: Response): Promise<FerryboxError> {
  let code = `HTTP_${res.status}`;
  let message = `${res.status} ${res.statusText}`;
  let detail: Record<string, unknown> = {};
  try {
    const body = (await res.json()) as { errors?: { code?: string; message?: string; detail?: Record<string, unknown> }[] };
    const e = body.errors?.[0];
    if (e?.code) code = e.code;
    if (e?.message) message = e.message;
    if (e?.detail && typeof e.detail === "object") detail = e.detail;
  } catch {
    // not JSON: keep the status
  }
  return new FerryboxError(`${code}: ${message}`, code, res.status, detail);
}

async function readLimited(res: Response, max: number): Promise<Buffer> {
  const len = Number(res.headers.get("content-length") ?? "-1");
  if (len > max) throw new FerryboxError(`answer of ${len} bytes, over ${max}`, "TOO_LARGE", res.status);
  const b = Buffer.from(await res.arrayBuffer());
  if (b.length > max) throw new FerryboxError(`answer of ${b.length} bytes, over ${max}`, "TOO_LARGE", res.status);
  return b;
}

/** The push API of one tenant. */
export class HttpClient {
  readonly base: URL;
  readonly origin: string;
  readonly tenant: string;
  readonly #token: string;
  readonly #retry: Required<RetryOptions>;
  readonly #timeout: number;
  readonly #log: (msg: string) => void;
  readonly #fetch: typeof fetch;

  constructor(opts: HttpOptions) {
    this.base = checkPushURL(opts.url, opts.insecure);
    this.origin = this.base.origin;
    this.tenant = opts.tenant;
    this.#token = opts.token;
    this.#retry = { attempts: opts.retry?.attempts ?? 8, baseDelayMs: opts.retry?.baseDelayMs ?? 1000, maxDelayMs: opts.retry?.maxDelayMs ?? 60_000 };
    this.#timeout = opts.timeoutMs ?? 10 * 60_000;
    this.#log = opts.log ?? (() => {});
    this.#fetch = opts.fetch ?? fetch;
  }

  #url(path: string): string {
    return this.base.href.replace(/\/$/, "") + path;
  }

  /** One request, retried on network errors and the statuses of section 7.12. */
  async request(method: string, path: string, init: { body?: Uint8Array | string; headers?: Record<string, string>; auth?: boolean } = {}): Promise<Response> {
    const headers: Record<string, string> = { "Ferrybox-Protocol": String(PROTOCOL_VERSION), "User-Agent": USER_AGENT, ...init.headers };
    if (init.auth !== false && this.#token) headers.Authorization = `Bearer ${this.#token}`;
    let lastErr: unknown;
    for (let attempt = 1; ; attempt++) {
      let res: Response | undefined;
      try {
        res = await this.#fetch(this.#url(path), {
          method,
          headers,
          body: init.body,
          redirect: "manual",
          signal: AbortSignal.timeout(this.#timeout),
        });
      } catch (e) {
        lastErr = new FerryboxError(`${method} ${path}: ${(e as Error).message}${(e as { cause?: Error }).cause ? ` (${(e as { cause: Error }).cause.message})` : ""}`, "NETWORK");
      }
      if (res && res.status >= 300 && res.status < 400) {
        await res.body?.cancel();
        throw new FerryboxError(`${method} ${path}: the daemon answered with a redirect (${res.status}); redirects are not followed`, "REDIRECT", res.status);
      }
      if (res && !RETRY_STATUS.has(res.status)) return res;
      let wait: number | undefined;
      if (res) {
        wait = retryAfterMs(res.headers.get("retry-after"));
        lastErr = await errorOf(res);
      }
      if (attempt >= this.#retry.attempts) throw lastErr;
      const cap = Math.min(this.#retry.maxDelayMs, this.#retry.baseDelayMs * 2 ** (attempt - 1));
      wait ??= Math.random() * cap;
      this.#log(`${method} ${path}: ${(lastErr as Error).message}; retrying in ${Math.round(wait / 100) / 10} s`);
      await sleep(wait);
    }
  }

  async #json<T>(res: Response, ok: number[] = [200]): Promise<T> {
    if (!ok.includes(res.status)) throw await errorOf(res);
    return (await res.json()) as T;
  }

  /** GET /v1/: the daemon's version, limits and receipt keys (no token needed). */
  async capabilities(): Promise<Capabilities> {
    return this.#json(await this.request("GET", "/v1/", { auth: false }));
  }

  /** POST blobs/missing for any number of digests (batches of 10 000). */
  async missing(digests: string[]): Promise<string[]> {
    const out: string[] = [];
    for (let i = 0; i < digests.length; i += 10_000) {
      const batch = digests.slice(i, i + 10_000);
      const res = await this.request("POST", `/v1/${this.tenant}/blobs/missing`, {
        body: JSON.stringify({ digests: batch }),
        headers: { "Content-Type": "application/json" },
      });
      out.push(...(await this.#json<{ missing: string[] }>(res)).missing);
    }
    return out;
  }

  /** PUT one blob: body is zstd frames or the raw content; size is the content's size. */
  async putBlob(digest: string, size: number, body: Uint8Array, zstd: boolean): Promise<void> {
    if (!validDigest(digest)) throw new FerryboxError(`bad digest ${digest}`, "DIGEST_INVALID");
    const res = await this.request("PUT", `/v1/${this.tenant}/blobs/${digest}`, {
      body,
      headers: { "Content-Type": zstd ? "application/zstd" : "application/octet-stream", "Ferrybox-Blob-Size": String(size) },
    });
    if (res.status !== 200 && res.status !== 201) throw await errorOf(res);
    await res.body?.cancel();
  }

  /** GET one blob, checked against its id and size (section 2.3). */
  async getBlob(digest: string, size?: number): Promise<Buffer> {
    if (!validDigest(digest)) throw new FerryboxError(`bad digest ${digest}`, "DIGEST_INVALID");
    const res = await this.request("GET", `/v1/${this.tenant}/blobs/${digest}`, {
      headers: { Accept: hasZstd ? "application/zstd" : "application/octet-stream" },
    });
    if (res.status !== 200) throw await errorOf(res);
    const blobSize = Number(res.headers.get("ferrybox-blob-size") ?? "-1");
    if (!Number.isSafeInteger(blobSize) || blobSize < 0 || blobSize > MANIFEST_MAX_BYTES || (size !== undefined && blobSize !== size)) {
      await res.body?.cancel();
      throw new FerryboxError(`blob ${digest}: size ${blobSize}, want ${size ?? "at most 64 MiB"}`, "SIZE_INVALID", res.status);
    }
    const type = (res.headers.get("content-type") ?? "").split(";")[0]!.trim();
    const raw = await readLimited(res, type === "application/zstd" ? blobSize + (1 << 20) + blobSize / 8 : blobSize);
    let content: Buffer;
    if (type === "application/zstd") {
      try {
        content = zstdDecompress(raw, blobSize + 1);
      } catch (e) {
        throw new FerryboxError(`blob ${digest}: ${(e as Error).message}`, "BLOB_ENCODING_INVALID");
      }
    } else if (type === "application/octet-stream") {
      content = raw;
    } else {
      throw new FerryboxError(`blob ${digest}: unexpected Content-Type ${type}`, "BLOB_ENCODING_INVALID");
    }
    if (content.length !== blobSize) throw new FerryboxError(`blob ${digest}: ${content.length} bytes, want ${blobSize}`, "SIZE_INVALID");
    if (digestOf(content) !== digest) throw new FerryboxError(`blob ${digest}: content does not match its id`, "DIGEST_INVALID");
    return content;
  }

  /**
   * PUT a snapshot. Returns the response body (to verify) and status (201
   * new, 200 the same tag and manifest committed before).
   */
  async commit(job: string, tag: string, manifest: string, size: number): Promise<{ status: number; body: Buffer }> {
    const res = await this.request("PUT", `/v1/${this.tenant}/jobs/${job}/snapshots/${encodeURIComponent(tag)}`, {
      body: JSON.stringify({ manifest, size }),
      headers: { "Content-Type": "application/json" },
    });
    if (res.status !== 200 && res.status !== 201) throw await errorOf(res);
    return { status: res.status, body: await readLimited(res, RECEIPT_MAX_BYTES) };
  }

  /** GET a snapshot's receipt body (tag may be "latest"). */
  async snapshot(job: string, tag: string): Promise<Buffer> {
    const res = await this.request("GET", `/v1/${this.tenant}/jobs/${job}/snapshots/${encodeURIComponent(tag)}`);
    if (res.status !== 200) throw await errorOf(res);
    return readLimited(res, RECEIPT_MAX_BYTES);
  }

  /** Lists a job's snapshots, newest first (every page). */
  async snapshots(job: string, max = Infinity): Promise<SnapshotListItem[]> {
    const out: SnapshotListItem[] = [];
    let last: string | undefined;
    while (out.length < max) {
      const q = new URLSearchParams({ n: String(Math.min(1000, max - out.length)) });
      if (last) q.set("last", last);
      const page = await this.#json<{ snapshots: SnapshotListItem[]; next?: string }>(await this.request("GET", `/v1/${this.tenant}/jobs/${job}/snapshots?${q}`));
      out.push(...page.snapshots);
      if (!page.next) break;
      last = page.next;
    }
    return out;
  }
}
