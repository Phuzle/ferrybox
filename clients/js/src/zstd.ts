// zstd, when the runtime has it (Node 22.15+ and 23.8+, recent bun): blobs
// travel and sit in the outbox compressed. Without it they are sent as is
// (docs/protocol.md, section 2.2).
import * as zlib from "node:zlib";

type ZstdSync = (buf: Uint8Array, opts?: { params?: Record<number, number>; maxOutputLength?: number }) => Buffer;
const z = zlib as unknown as { zstdCompressSync?: ZstdSync; zstdDecompressSync?: ZstdSync; constants: Record<string, number> };

/** Whether this runtime can compress and decompress zstd. */
export const hasZstd = typeof z.zstdCompressSync === "function" && typeof z.zstdDecompressSync === "function";

/** Compresses b as zstd frames with a window of at most 2 MiB (the protocol allows 8). */
export function zstdCompress(b: Uint8Array): Buffer {
  if (!z.zstdCompressSync) throw new Error("zstd is not available in this runtime");
  const params: Record<number, number> = {};
  const c = z.constants;
  if (c.ZSTD_c_compressionLevel !== undefined) params[c.ZSTD_c_compressionLevel] = 3;
  if (c.ZSTD_c_windowLog !== undefined) params[c.ZSTD_c_windowLog] = 21;
  return z.zstdCompressSync(b, { params });
}

/**
 * Decompresses zstd frames, refusing more than max bytes of output and
 * windows over 8 MiB.
 */
export function zstdDecompress(b: Uint8Array, max: number): Buffer {
  if (!z.zstdDecompressSync) throw new Error("zstd is not available in this runtime");
  const params: Record<number, number> = {};
  if (z.constants.ZSTD_d_windowLogMax !== undefined) params[z.constants.ZSTD_d_windowLogMax] = 23;
  return z.zstdDecompressSync(b, { params, maxOutputLength: Math.max(1, max) });
}
