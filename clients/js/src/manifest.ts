// The snapshot manifest (docs/protocol.md, section 5): building, encoding and
// the validation every restore runs (rules 1-10 of section 5.4).
import { canonicalBytes, parseCanonical, CanonicalError, type JSONValue } from "./canonical.js";
import { CHUNKER_ID, MAX_SIZE } from "./chunker.js";
import { compareUtf8, digest, isCanonicalTime, MAX_SAFE, utf8Length, validDigest, validSourceName } from "./protocol.js";

export const MANIFEST_MEDIA_TYPE = "application/vnd.ferrybox.manifest.v1+json";
export const MANIFEST_MAX_BYTES = 64 << 20;
export const MANIFEST_MAX_ENTRIES = 1_000_000;
export const PATH_MAX_BYTES = 4096;
export const SEGMENT_MAX_BYTES = 255;
const LABEL_MAX_BYTES = 256;
const LABELS_MAX = 64;
const CLIENT_FIELD_MAX = 128;

/** Source kinds the protocol names; readers treat others like "file". */
export type SourceKind = "folder" | "file" | "sqlite" | "postgres" | "mysql" | "mongodb" | "redis" | "stdin" | "command";

export interface BlobRef {
  digest: string;
  size: number;
}

export interface Entry {
  path: string;
  type: "file" | "dir" | "symlink";
  mode?: number;
  mtime?: string;
  size?: number;
  blobs?: BlobRef[];
  target?: string;
}

export interface Manifest {
  schemaVersion: 1;
  mediaType: string;
  chunker: string;
  created: string;
  client: { name: string; version: string };
  labels?: Record<string, string>;
  sources: { name: string; kind: string }[];
  entries: Entry[];
}

/** Thrown for a manifest that breaks section 5.4. */
export class ManifestError extends Error {
  override name = "ManifestError";
  constructor(message: string) {
    super("manifest: " + message);
  }
}

/** Sorts sources by name and entries by the UTF-8 bytes of their paths, in place. */
export function sortManifest(m: Manifest): Manifest {
  m.sources.sort((a, b) => compareUtf8(a.name, b.name));
  m.entries.sort((a, b) => compareUtf8(a.path, b.path));
  return m;
}

/** Validates m (sorted) and returns its canonical bytes and blob id. */
export function encodeManifest(m: Manifest): { bytes: Uint8Array; digest: string } {
  const bytes = canonicalBytes(m);
  // Validate what a daemon will read: the encoded bytes.
  parseManifest(bytes);
  return { bytes, digest: digest(bytes) };
}

/** What a receipt counts: file entries, their bytes, and the distinct blobs they use. */
export function manifestStats(m: Manifest): { files: number; bytes: number; blobs: string[] } {
  let files = 0;
  let bytes = 0;
  const seen = new Set<string>();
  for (const e of m.entries) {
    if (e.type !== "file") continue;
    files++;
    bytes += e.size ?? 0;
    for (const b of e.blobs ?? []) seen.add(b.digest);
  }
  return { files, bytes, blobs: [...seen] };
}

// The field names of a v1 manifest. Go's decoder matches keys regardless of
// case, so a key differing from one of these only in case is refused (rule 9).
const KNOWN_KEYS = ["schemaVersion", "mediaType", "chunker", "created", "client", "labels", "sources", "entries",
  "name", "version", "kind", "path", "type", "mode", "mtime", "size", "blobs", "target", "digest"];
const KNOWN_LOWER = new Map(KNOWN_KEYS.map((k) => [k.toLowerCase(), k]));

function checkKeys(v: unknown): void {
  if (Array.isArray(v)) {
    for (const e of v) checkKeys(e);
  } else if (v !== null && typeof v === "object") {
    for (const [k, e] of Object.entries(v)) {
      const known = KNOWN_LOWER.get(k.toLowerCase());
      if (known !== undefined && known !== k) throw new ManifestError(`key ${JSON.stringify(k)} differs from ${JSON.stringify(known)} only in case`);
      checkKeys(e);
    }
  }
}

const isObject = (v: unknown): v is Record<string, unknown> => v !== null && typeof v === "object" && !Array.isArray(v);
const isInt = (v: unknown): v is number => typeof v === "number" && Number.isSafeInteger(v);

/**
 * Checks that bytes are a canonical, valid manifest (section 5.4) and returns
 * it. Unknown fields are allowed and ignored.
 */
export function parseManifest(bytes: Uint8Array): Manifest {
  if (bytes.length > MANIFEST_MAX_BYTES) throw new ManifestError(`${bytes.length} bytes, over the ${MANIFEST_MAX_BYTES} limit`);
  let v: JSONValue;
  try {
    v = parseCanonical(bytes);
  } catch (e) {
    throw new ManifestError((e as CanonicalError).message);
  }
  checkKeys(v);
  if (!isObject(v)) throw new ManifestError("not an object");
  validate(v);
  return v as unknown as Manifest;
}

function fail(msg: string): never {
  throw new ManifestError(msg);
}

function validate(m: Record<string, unknown>): void {
  if (m.schemaVersion !== 1) fail(`schemaVersion ${JSON.stringify(m.schemaVersion)}, want 1`);
  if (m.mediaType !== MANIFEST_MEDIA_TYPE) fail(`mediaType ${JSON.stringify(m.mediaType)}`);
  if (m.chunker !== CHUNKER_ID) fail(`unknown chunker ${JSON.stringify(m.chunker)}`);
  if (!isCanonicalTime(m.created)) fail(`created ${JSON.stringify(m.created)} is not a canonical UTC time`);
  const client = m.client;
  if (!isObject(client)) fail("no client");
  for (const s of [client.name, client.version]) {
    if (typeof s !== "string" || s === "" || utf8Length(s) > CLIENT_FIELD_MAX) fail(`client name and version must be 1 to ${CLIENT_FIELD_MAX} bytes`);
  }
  if (m.labels !== undefined) {
    if (!isObject(m.labels)) fail("labels must be an object");
    const labels = Object.entries(m.labels);
    if (labels.length > LABELS_MAX) fail(`${labels.length} labels, at most ${LABELS_MAX}`);
    for (const [k, val] of labels) {
      if (!validSourceName(k) || typeof val !== "string" || utf8Length(val) > LABEL_MAX_BYTES) fail(`bad label ${JSON.stringify(k)}`);
    }
  }

  if (!Array.isArray(m.sources) || m.sources.length === 0) fail("no sources");
  const kinds = new Map<string, string>();
  let prev: string | undefined;
  for (const s of m.sources) {
    if (!isObject(s) || !validSourceName(s.name) || !validSourceName(s.kind)) fail(`bad source ${JSON.stringify(s)}`);
    if (prev !== undefined && compareUtf8(s.name, prev) <= 0) fail("sources must be sorted by name, without repeats");
    prev = s.name;
    kinds.set(s.name, s.kind);
  }

  if (!Array.isArray(m.entries)) fail('no entries field (an empty snapshot has "entries":[])');
  const entries = m.entries as unknown[];
  if (entries.length > MANIFEST_MAX_ENTRIES) fail(`${entries.length} entries, at most ${MANIFEST_MAX_ENTRIES}`);
  const perSource = new Map<string, number>();
  const types = new Map<string, string>();
  let prevPath: string | undefined;
  for (const e of entries) {
    if (!isObject(e) || typeof e.path !== "string") fail("an entry without a path");
    const p = e.path;
    if (prevPath !== undefined && compareUtf8(p, prevPath) <= 0) fail(`entries must be sorted by path (bytewise), without repeats: ${JSON.stringify(p)}`);
    prevPath = p;
    validPath(p);
    const slash = p.indexOf("/");
    const src = slash < 0 ? p : p.slice(0, slash);
    const rest = slash < 0 ? "" : p.slice(slash + 1);
    const kind = kinds.get(src);
    if (kind === undefined) fail(`${JSON.stringify(p)}: no source named ${JSON.stringify(src)}`);
    const n = (perSource.get(src) ?? 0) + 1;
    perSource.set(src, n);
    if (rest === "" && (kind !== "folder" || e.type !== "dir")) fail(`${JSON.stringify(p)}: only a folder source has a root entry, and it is a dir`);
    if (kind !== "folder" && (rest.includes("/") || e.type !== "file")) fail(`${JSON.stringify(p)}: a ${kind} source holds one file, <source>/<name>`);
    if (kind !== "folder" && n > 1) fail(`${JSON.stringify(p)}: a ${kind} source holds one file`);
    validEntry(e, p);
    types.set(p, e.type as string);
  }
  // Nothing lives under a file or a symlink (rule 10).
  for (const p of types.keys()) {
    for (let q = p, i = q.lastIndexOf("/"); i >= 0; i = q.lastIndexOf("/")) {
      q = q.slice(0, i);
      const t = types.get(q);
      if (t !== undefined && t !== "dir") fail(`${JSON.stringify(p)} is under ${JSON.stringify(q)}, which is a ${t}`);
    }
  }
}

function validPath(p: string): void {
  if (p === "" || utf8Length(p) > PATH_MAX_BYTES || p.includes("\0") || !p.isWellFormed()) {
    fail(`${JSON.stringify(p)}: a path is 1 to 4096 bytes of UTF-8 without NUL`);
  }
  for (const seg of p.split("/")) {
    if (seg === "" || seg === "." || seg === ".." || utf8Length(seg) > SEGMENT_MAX_BYTES) {
      fail(`${JSON.stringify(p)}: path segments are 1 to 255 bytes, not . or ..`);
    }
  }
}

function validEntry(e: Record<string, unknown>, p: string): void {
  const where = JSON.stringify(p);
  if (e.mode !== undefined && (!isInt(e.mode) || e.mode < 0 || e.mode > 0o7777)) fail(`${where}: mode must be 0 to 07777`);
  if (e.mtime !== undefined && !isCanonicalTime(e.mtime)) fail(`${where}: mtime ${JSON.stringify(e.mtime)} is not a canonical UTC time`);
  switch (e.type) {
    case "file": {
      if (!isInt(e.size) || e.size < 0 || !Array.isArray(e.blobs) || e.target !== undefined) fail(`${where}: a file has size and blobs, and no target`);
      let sum = 0;
      for (const b of e.blobs) {
        if (!isObject(b) || !validDigest(b.digest)) fail(`${where}: bad blob ${JSON.stringify(b)}`);
        if (!isInt(b.size) || b.size < 1 || b.size > MAX_SIZE) fail(`${where}: blob size ${JSON.stringify(b.size)} outside 1..${MAX_SIZE}`);
        sum += b.size;
      }
      if (sum !== e.size || sum > MAX_SAFE) fail(`${where}: blob sizes add up to ${sum}, size says ${e.size}`);
      break;
    }
    case "dir":
      if (e.size !== undefined || e.blobs !== undefined || e.target !== undefined) fail(`${where}: a dir has no size, blobs or target`);
      break;
    case "symlink":
      if (e.size !== undefined || e.blobs !== undefined) fail(`${where}: a symlink has no size or blobs`);
      if (typeof e.target !== "string" || e.target === "" || utf8Length(e.target) > PATH_MAX_BYTES || e.target.includes("\0")) {
        fail(`${where}: a symlink target is 1 to 4096 bytes of UTF-8 without NUL`);
      }
      break;
    default:
      fail(`${where}: unknown type ${JSON.stringify(e.type)}`);
  }
}
