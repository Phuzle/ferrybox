// Every vector in testdata/vectors (docs/protocol.md, section 9).
import { createHash } from "node:crypto";
import { readFileSync } from "node:fs";
import { fileURLToPath } from "node:url";
import * as fb from "../dist/index.mjs";
import { test, assert, equal, deepEqual } from "./harness.mjs";

const dir = fileURLToPath(new URL("../../../testdata/vectors/", import.meta.url));
const load = (n) => JSON.parse(readFileSync(dir + n, "utf8"));
const sha = (b) => createHash("sha256").update(b).digest();

// sha256-ctr-v1 (section 9.1).
function rand(seed, offset, length) {
  const out = Buffer.alloc(length + 64);
  let w = 0;
  for (let i = Math.floor(offset / 32); w < length + (offset % 32); i++) {
    const c = Buffer.alloc(8);
    c.writeBigUInt64BE(BigInt(i));
    sha(Buffer.concat([Buffer.from(seed, "utf8"), c])).copy(out, w);
    w += 32;
  }
  return out.subarray(offset % 32, (offset % 32) + length);
}
export const generate = (segs) =>
  Buffer.concat(segs.map((s) => (s.kind === "rand" ? rand(s.seed, s.offset ?? 0, s.length) : Buffer.alloc(s.length, s.byte))));

async function* pieces(buf, size) {
  for (let i = 0; i < buf.length; i += size) yield buf.subarray(i, Math.min(buf.length, i + size));
}

test("chunk.json: parameters and gear table", () => {
  const v = load("chunk.json");
  equal(v.chunker, fb.CHUNKER_ID);
  equal(v.minSize, fb.MIN_SIZE);
  equal(v.avgSize, fb.AVG_SIZE);
  equal(v.maxSize, fb.MAX_SIZE);
  equal(sha(fb.gearTable()).toString("hex"), v.gearSha256);
  equal(fb.GEAR_SHA256, v.gearSha256);
});

test("chunk.json: every vector, in memory", () => {
  for (const v of load("chunk.json").vectors) {
    const data = generate(v.input);
    equal(sha(data).toString("hex"), v.sha256, `${v.name}: input`);
    let off = 0;
    const got = fb.split(data).map((c) => {
      const r = { offset: off, length: c.length, digest: fb.digest(c) };
      off += c.length;
      return r;
    });
    deepEqual(got, v.chunks, v.name);
  }
});

test("chunk.json: streaming equals in memory (odd pieces)", async () => {
  const vs = load("chunk.json").vectors;
  for (const v of vs.filter((v) => v.chunks.length > 2).slice(0, 3)) {
    const data = generate(v.input);
    for (const size of [1 << 20, 65537, 3 << 21]) {
      const got = [];
      for await (const c of fb.chunkStream(pieces(data, size))) got.push(fb.digest(c));
      deepEqual(got, v.chunks.map((c) => c.digest), `${v.name} in ${size}-byte pieces`);
    }
  }
});

test("canonical-json.json: encode and check", () => {
  const v = load("canonical-json.json");
  for (const e of v.encode) equal(fb.canonical(JSON.parse(e.input)), e.canonical, e.name);
  for (const c of v.check) equal(fb.isCanonical(Buffer.from(c.inputHex, "hex")), c.canonical, c.name);
});

test("manifest.json: the valid manifest", async () => {
  const v = load("manifest.json").valid[0];
  equal(fb.canonical(v.manifest), v.canonical);
  const { bytes, digest } = fb.encodeManifest(structuredClone(v.manifest));
  equal(Buffer.from(bytes).toString("utf8"), v.canonical);
  equal(digest, v.digest);
  const parsed = fb.parseManifest(Buffer.from(v.canonical));
  equal(parsed.entries.length, v.manifest.entries.length);
  // Its files, chunked, give its blob lists.
  for (const [path, segs] of Object.entries(v.files)) {
    const e = v.manifest.entries.find((x) => x.path === path);
    const blobs = [];
    for await (const c of fb.chunkStream(pieces(generate(segs), 1 << 20))) blobs.push({ digest: fb.digest(c), size: c.length });
    deepEqual(blobs, e.blobs, path);
  }
  // Sorting a shuffled copy gives the same bytes (bytewise path order).
  const shuffled = structuredClone(v.manifest);
  shuffled.entries.reverse();
  shuffled.sources.reverse();
  equal(Buffer.from(fb.encodeManifest(fb.sortManifest(shuffled)).bytes).toString("utf8"), v.canonical);
});

test("manifest.json: every invalid manifest is refused", () => {
  const v = load("manifest.json");
  assert(v.invalid.length >= 36, "36 invalid manifests");
  for (const c of v.invalid) {
    let refused = false;
    try {
      fb.parseManifest(Buffer.from(c.bytes, "utf8"));
    } catch (e) {
      refused = e instanceof fb.ManifestError;
    }
    assert(refused, `accepted: ${c.name}`);
  }
});

test("receipt.json: every case", () => {
  const v = load("receipt.json");
  for (const c of v.cases) {
    let ok = true;
    try {
      fb.verifyReceipt(Buffer.from(c.body, "utf8"), c.expect, c.trusted);
    } catch (e) {
      if (!(e instanceof fb.ReceiptError)) throw e;
      ok = false;
    }
    equal(ok, c.valid, c.name);
  }
});
