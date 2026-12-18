// fastcdc-v1 (docs/protocol.md, section 3): FastCDC with a Gear hash and
// normalized chunking, the 64-bit hash kept as two uint32 halves (3.6).
import { createHash } from "node:crypto";

/** The chunker's id, as manifests name it. */
export const CHUNKER_ID = "fastcdc-v1";
export const MIN_SIZE = 262_144;
export const AVG_SIZE = 1_048_576;
export const MAX_SIZE = 4_194_304;
/** The masks' high 32 bits; their low halves are 0. */
const MASK_S_HI = 0xfffffc00;
const MASK_L_HI = 0xffffc000;

/** The SHA-256 of the gear table as 256 big-endian uint64s (section 3.3). */
export const GEAR_SHA256 = "7a88462c416863e2efe9335b1e781b088895b76f71d84fff27302a3751bb6910";

const GEAR_HI = new Uint32Array(256);
const GEAR_LO = new Uint32Array(256);
{
  const seed = Buffer.from("ferrybox fastcdc gear v1", "ascii");
  for (let i = 0; i < 256; i++) {
    const h = createHash("sha256").update(seed).update(Uint8Array.of(i)).digest();
    GEAR_HI[i] = h.readUInt32BE(0);
    GEAR_LO[i] = h.readUInt32BE(4);
  }
}

/** The gear table as 2048 bytes (256 big-endian uint64s), to check against GEAR_SHA256. */
export function gearTable(): Uint8Array {
  const out = Buffer.alloc(2048);
  for (let i = 0; i < 256; i++) {
    out.writeUInt32BE(GEAR_HI[i]!, i * 8);
    out.writeUInt32BE(GEAR_LO[i]!, i * 8 + 4);
  }
  return out;
}

/**
 * The length of the chunk that starts at data[start], where data[start:end]
 * holds the rest of the stream or at least MAX_SIZE bytes of it.
 */
export function cut(data: Uint8Array, start = 0, end = data.length): number {
  let n = end - start;
  if (n <= MIN_SIZE) return n;
  if (n > MAX_SIZE) n = MAX_SIZE;
  const normal = n < AVG_SIZE ? n : AVG_SIZE;
  let hi = 0;
  let lo = 0;
  let i = MIN_SIZE;
  for (; i < normal; i++) {
    const b = data[start + i]!;
    const sumLo = ((lo << 1) >>> 0) + GEAR_LO[b]!;
    hi = (((hi << 1) | (lo >>> 31)) + GEAR_HI[b]! + (sumLo > 0xffffffff ? 1 : 0)) >>> 0;
    lo = sumLo >>> 0;
    if ((hi & MASK_S_HI) === 0) return i + 1;
  }
  for (; i < n; i++) {
    const b = data[start + i]!;
    const sumLo = ((lo << 1) >>> 0) + GEAR_LO[b]!;
    hi = (((hi << 1) | (lo >>> 31)) + GEAR_HI[b]! + (sumLo > 0xffffffff ? 1 : 0)) >>> 0;
    lo = sumLo >>> 0;
    if ((hi & MASK_L_HI) === 0) return i + 1;
  }
  return n;
}

/** Splits bytes held in memory into chunks (views into data). */
export function split(data: Uint8Array): Uint8Array[] {
  const out: Uint8Array[] = [];
  for (let off = 0; off < data.length; ) {
    const n = cut(data, off, data.length);
    out.push(data.subarray(off, off + n));
    off += n;
  }
  return out;
}

/**
 * Cuts a stream into chunks, with one buffer of 2 × MAX_SIZE: before each
 * cut it holds MAX_SIZE unread bytes or the rest of the stream (section 3.5).
 * Each chunk yielded is a fresh copy the caller may keep.
 */
export async function* chunkStream(source: AsyncIterable<Uint8Array | string>): AsyncGenerator<Uint8Array> {
  const it = source[Symbol.asyncIterator]();
  const buf = new Uint8Array(2 * MAX_SIZE);
  let start = 0;
  let end = 0;
  let pending: Uint8Array = new Uint8Array(0);
  let eof = false;
  try {
    for (;;) {
      while (!eof && end - start < MAX_SIZE) {
        if (pending.length === 0) {
          const r = await it.next();
          if (r.done) {
            eof = true;
            break;
          }
          pending = typeof r.value === "string" ? Buffer.from(r.value) : r.value;
          continue;
        }
        if (buf.length - end < pending.length && start > 0) {
          buf.copyWithin(0, start, end);
          end -= start;
          start = 0;
        }
        const n = Math.min(pending.length, buf.length - end);
        buf.set(pending.subarray(0, n), end);
        end += n;
        pending = pending.subarray(n);
      }
      if (end === start) return;
      const n = cut(buf, start, end);
      yield buf.slice(start, start + n);
      start += n;
    }
  } finally {
    if (!eof) await it.return?.();
  }
}
