// Names, blob ids and times of the ferrybox Sync protocol (docs/protocol.md,
// sections 2.1, 4.2 and 4.3).
import { createHash } from "node:crypto";

/** The protocol version: the /v1 path prefix and the Ferrybox-Protocol header. */
export const PROTOCOL_VERSION = 1;

const DIGEST_RE = /^sha256:[0-9a-f]{64}$/;
const NAME_RE = /^[a-z0-9][a-z0-9-]{0,62}$/;
const TAG_RE = /^[A-Za-z0-9_][A-Za-z0-9._-]{0,127}$/;
const SOURCE_RE = /^[a-z0-9][a-z0-9._-]{0,62}$/;
const TIME_RE = /^(\d{4})-(\d{2})-(\d{2})T(\d{2}):(\d{2}):(\d{2})(?:\.(\d{1,9}))?Z$/;

/** The largest integer canonical JSON allows: 2^53 - 1. */
export const MAX_SAFE = Number.MAX_SAFE_INTEGER;

/** The blob id of bytes: "sha256:" and 64 lowercase hex digits. */
export function digest(bytes: Uint8Array): string {
  return "sha256:" + createHash("sha256").update(bytes).digest("hex");
}

/** Whether s is a blob id in canonical form. */
export const validDigest = (s: unknown): s is string => typeof s === "string" && DIGEST_RE.test(s);
/** Whether s is a valid tenant or job name. */
export const validName = (s: unknown): s is string => typeof s === "string" && NAME_RE.test(s);
/** Whether s is a valid tag ("latest" is valid but reserved for the daemon). */
export const validTag = (s: unknown): s is string => typeof s === "string" && TAG_RE.test(s);
/** Whether s is a valid source name or label key. */
export const validSourceName = (s: unknown): s is string => typeof s === "string" && SOURCE_RE.test(s);

/**
 * Whether s is a time in exactly the form Go's time.RFC3339Nano gives for a
 * UTC time: no offset, a fraction of 1 to 9 digits without trailing zeros,
 * or none.
 */
export function isCanonicalTime(s: unknown): boolean {
  if (typeof s !== "string") return false;
  const m = TIME_RE.exec(s);
  if (!m) return false;
  const [, y, mo, d, h, mi, se, frac] = m;
  if (frac !== undefined && frac.endsWith("0")) return false;
  const year = Number(y), month = Number(mo), day = Number(d);
  if (month < 1 || month > 12 || day < 1 || Number(h) > 23 || Number(mi) > 59 || Number(se) > 59) return false;
  const daysIn = new Date(Date.UTC(2000, month, 0)).getUTCDate(); // a leap year, so February has 29
  if (day > daysIn) return false;
  if (month === 2 && day === 29 && !(year % 4 === 0 && (year % 100 !== 0 || year % 400 === 0))) return false;
  return true;
}

/** A canonical protocol time for t (milliseconds since the epoch, or a Date). */
export function formatTime(t: Date | number): string {
  const ms = typeof t === "number" ? t : t.getTime();
  const s = formatTimeNs(BigInt(Math.floor(ms)) * 1_000_000n);
  if (s === undefined) throw new RangeError(`time ${ms} is outside the years 0000 to 9999`);
  return s;
}

/**
 * A canonical protocol time for ns nanoseconds since the epoch, as
 * fs.stat(..., { bigint: true }).mtimeNs gives it. Returns undefined for a
 * time outside the years 0000 to 9999.
 */
export function formatTimeNs(ns: bigint): string | undefined {
  let sec = ns / 1_000_000_000n;
  let frac = ns % 1_000_000_000n;
  if (frac < 0n) {
    frac += 1_000_000_000n;
    sec -= 1n;
  }
  const ms = Number(sec) * 1000;
  if (!Number.isFinite(ms) || Math.abs(ms) > 8.64e15) return undefined;
  const iso = new Date(ms).toISOString(); // YYYY-MM-DDTHH:MM:SS.sssZ, or ±YYYYYY-… outside 0000-9999
  if (!/^\d{4}-/.test(iso)) return undefined;
  let s = iso.slice(0, 19);
  if (frac > 0n) s += "." + frac.toString().padStart(9, "0").replace(/0+$/, "");
  return s + "Z";
}

/** The recommended tag for a snapshot made at t: "20261218T100000Z". */
export function timeTag(t: Date = new Date()): string {
  return t.toISOString().slice(0, 19).replace(/[-:]/g, "") + "Z";
}

const utf8 = new TextEncoder();
/** The UTF-8 bytes of s. */
export const utf8Bytes = (s: string): Uint8Array => utf8.encode(s);
/** The UTF-8 length of s, in bytes. */
export const utf8Length = (s: string): number => utf8.encode(s).length;

/** Compares two strings by their UTF-8 bytes, as the protocol orders paths. */
export function compareUtf8(a: string, b: string): number {
  if (a === b) return 0;
  return Buffer.compare(utf8.encode(a), utf8.encode(b));
}
