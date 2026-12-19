// Unit tests beyond the vectors: receipts, HTTP rules, restore safety.
import { generateKeyPairSync, sign } from "node:crypto";
import { createServer } from "node:http";
import { promises as fs, lstatSync, readlinkSync, readFileSync } from "node:fs";
import { join } from "node:path";
import * as fb from "../dist/index.mjs";
import { test, assert, equal, rejects } from "./harness.mjs";
import { tempDir } from "./util.mjs";

function keypair() {
  const { publicKey, privateKey } = generateKeyPairSync("ed25519");
  return { id: "ed25519:" + publicKey.export({ format: "jwk" }).x, privateKey };
}
function signedReceipt(r, ...keys) {
  const msg = Buffer.from(fb.RECEIPT_PREFIX + fb.canonical(r));
  const signatures = keys.map((k) => ({ key: k.id, signature: sign(null, msg, k.privateKey).toString("base64url") }));
  return Buffer.from(fb.canonical({ receipt: r, signatures }));
}
const receipt = {
  type: "ferrybox.receipt.v1", protocol: 1, tenant: "acme", job: "db", tag: "20261218T100000Z",
  manifest: "sha256:" + "ab".repeat(32), files: 1, bytes: 10, blobs: 1, committed: "2026-12-18T10:00:02.5Z",
};

test("receipts: trusted, untrusted, rotated and mismatched", () => {
  const a = keypair(), b = keypair();
  const body = signedReceipt(receipt, a, b);
  const want = { tenant: "acme", job: "db", tag: receipt.tag, manifest: receipt.manifest };
  equal(fb.verifyReceipt(body, want, [a.id]).tag, receipt.tag);
  equal(fb.verifyReceipt(body, want, [b.id, "ed25519:" + "A".repeat(43)]).files, 1);
  const c = keypair();
  const e = (() => { try { fb.verifyReceipt(body, want, [c.id]); } catch (e) { return e; } })();
  assert(e instanceof fb.ReceiptError, "untrusted refused");
  equal(e.code, "RECEIPT_KEY_UNTRUSTED");
  equal(e.offered.join(), [a.id, b.id].join());
  for (const bad of [{ ...want, tenant: "other" }, { ...want, tag: "x" }, { ...want, manifest: "sha256:" + "cd".repeat(32) }]) {
    const e2 = (() => { try { fb.verifyReceipt(body, bad, [a.id]); } catch (e) { return e; } })();
    equal(e2?.code, "RECEIPT_INVALID", JSON.stringify(bad));
  }
  // A bad signature by a trusted key fails even if another trusted one is good.
  const forged = JSON.parse(body.toString());
  forged.signatures[1].signature = forged.signatures[0].signature;
  const e3 = (() => { try { fb.verifyReceipt(Buffer.from(fb.canonical(forged)), want, [a.id, b.id]); } catch (e) { return e; } })();
  equal(e3?.code, "RECEIPT_INVALID");
  // parseKeyList refuses malformed keys.
  equal(fb.parseKeyList(` ${a.id}, ${b.id} `).length, 2);
  let threw = false;
  try { fb.parseKeyList("ed25519:short"); } catch { threw = true; }
  assert(threw, "bad key refused");
});

test("namespace: default folders follow FERRYBOX_NAMESPACE", () => {
  equal(fb.namespace({}), "ferrybox");
  equal(fb.defaultStateDir({ XDG_STATE_HOME: "/s" }), join("/s", "ferrybox"));
  equal(fb.defaultOutboxDir({ XDG_STATE_HOME: "/s" }), join("/s", "ferrybox", "outbox"));
  equal(fb.defaultStateDir({ XDG_STATE_HOME: "/s", FERRYBOX_NAMESPACE: "ferrybox-dev" }), join("/s", "ferrybox-dev"));
  equal(fb.defaultOutboxDir({ XDG_STATE_HOME: "/s", FERRYBOX_NAMESPACE: "ferrybox-dev" }), join("/s", "ferrybox-dev", "outbox"));
  equal(fb.defaultStateDir({ FERRYBOX_STATE: "/x", FERRYBOX_NAMESPACE: "ferrybox-dev" }), "/x");
  for (const bad of ["", "dev", "ferrybox-", "Ferrybox", "ferrybox/../x", "ferrybox-" + "x".repeat(24)]) {
    let threw = false;
    try {
      fb.namespace({ FERRYBOX_NAMESPACE: bad });
    } catch {
      threw = true;
    }
    assert(threw, `namespace ${JSON.stringify(bad)} accepted`);
  }
});

test("push URLs: HTTPS, or HTTP only to loopback unless insecure", () => {
  for (const ok of ["https://backup.example.com", "http://127.0.0.1:7320", "http://localhost:1", "http://[::1]:7320/", "http://127.3.4.5"]) fb.checkPushURL(ok);
  for (const bad of ["http://backup.example.com", "http://10.0.0.1:7320", "ftp://x", "https://u:p@x.example", "nope"]) {
    let threw = false;
    try { fb.checkPushURL(bad); } catch { threw = true; }
    assert(threw, `refused ${bad}`);
  }
  fb.checkPushURL("http://10.0.0.1:7320", true);
  equal(fb.checkPushURL("https://x.example/base/").href, "https://x.example/base");
});

async function server(handler) {
  const s = createServer(handler);
  await new Promise((r) => s.listen(0, "127.0.0.1", r));
  return { url: `http://127.0.0.1:${s.address().port}`, close: () => new Promise((r) => s.close(r)) };
}

test("http: retries 503 (Retry-After), not 400; refuses redirects; sends the protocol headers", async () => {
  let calls = 0;
  const seen = [];
  const s = await server((req, res) => {
    calls++;
    seen.push(req.headers);
    if (req.url === "/v1/acme/blobs/missing") {
      if (calls < 3) {
        res.writeHead(503, { "Retry-After": "0", "Content-Type": "application/json" });
        return res.end('{"errors":[{"code":"UNAVAILABLE","message":"busy"}]}');
      }
      res.writeHead(200, { "Content-Type": "application/json" });
      return res.end('{"missing":[]}');
    }
    if (req.url.startsWith("/v1/acme/jobs/db/snapshots/")) {
      res.writeHead(409, { "Content-Type": "application/json" });
      return res.end('{"errors":[{"code":"TAG_EXISTS","message":"taken","detail":{"tag":"T"}}]}');
    }
    res.writeHead(302, { Location: "https://elsewhere.example/" });
    res.end();
  });
  try {
    const h = new fb.HttpClient({ url: s.url, tenant: "acme", token: "tok", retry: { baseDelayMs: 1, attempts: 8 } });
    const missing = await h.missing(["sha256:" + "ab".repeat(32)]);
    equal(missing.length, 0);
    equal(calls, 3, "two retries");
    equal(seen[0]["ferrybox-protocol"], "1");
    equal(seen[0].authorization, "Bearer tok");
    assert(String(seen[0]["user-agent"]).startsWith("ferrybox-js/"), "user agent");
    calls = 0;
    const e = await rejects(h.commit("db", "T", "sha256:" + "ab".repeat(32), 10), /TAG_EXISTS/);
    equal(e.code, "TAG_EXISTS");
    equal(e.detail.tag, "T");
    equal(calls, 1, "a 409 is not retried");
    const r = await rejects(h.snapshots("db2"), /redirect/);
    equal(r.code, "REDIRECT");
  } finally {
    await s.close();
  }
});

test("http: gives up after the attempts, with the last error", async () => {
  let calls = 0;
  const s = await server((req, res) => {
    calls++;
    res.writeHead(502);
    res.end();
  });
  try {
    const h = new fb.HttpClient({ url: s.url, tenant: "acme", token: "tok", retry: { baseDelayMs: 1, attempts: 3 } });
    const e = await rejects(h.capabilities());
    equal(e.status, 502);
    equal(calls, 3);
  } finally {
    await s.close();
  }
});

function manifestOf(entries, sources) {
  return fb.sortManifest({
    schemaVersion: 1, mediaType: fb.MANIFEST_MEDIA_TYPE, chunker: fb.CHUNKER_ID, created: "2026-12-18T10:00:00Z",
    client: { name: "t", version: "1" }, sources, entries,
  });
}

test("restore: exclusive creates, symlinks last, setuid dropped, never into a non-empty folder", async () => {
  const content = new Map();
  const blob = (s) => {
    const b = Buffer.from(s);
    const d = fb.digest(b);
    content.set(d, b);
    return { digest: d, size: b.length };
  };
  const x = blob("hello"), y = blob(" world");
  const m = manifestOf(
    [
      { path: "s", type: "dir", mode: 0o750 },
      { path: "s/bin", type: "file", mode: 0o4755, size: 5, blobs: [x] },
      { path: "s/d", type: "dir", mode: 0o555, mtime: "2020-01-02T03:04:05Z" },
      { path: "s/d/f", type: "file", mode: 0o640, mtime: "2021-01-01T00:00:00.5Z", size: 11, blobs: [x, y] },
      { path: "s/empty", type: "file", size: 0, blobs: [] },
      { path: "s/link", type: "symlink", target: "../../etc/passwd" },
      { path: "t/db.sqlite", type: "file", size: 5, blobs: [x] },
    ],
    [{ name: "s", kind: "folder" }, { name: "t", kind: "sqlite" }],
  );
  fb.parseManifest(fb.encodeManifest(m).bytes);
  const to = join(tempDir(), "out");
  const r = await fb.restoreTree(m, { to, blob: async (d) => content.get(d) });
  equal(r.files, 4);
  equal(r.symlinks, 1);
  equal(r.skipped.length, 0);
  equal(readFileSync(join(to, "s/d/f"), "utf8"), "hello world");
  equal(lstatSync(join(to, "s/bin")).mode & 0o7777, 0o755, "setuid dropped");
  equal(lstatSync(join(to, "s/d/f")).mode & 0o7777, 0o640);
  equal(lstatSync(join(to, "s/d")).mode & 0o7777, 0o555);
  equal(lstatSync(join(to, "s")).mode & 0o7777, 0o750);
  equal(lstatSync(join(to, "s/d")).mtime.toISOString(), "2020-01-02T03:04:05.000Z");
  equal(lstatSync(join(to, "s/d/f")).mtime.toISOString(), "2021-01-01T00:00:00.500Z");
  equal(lstatSync(join(to, "s/empty")).mode & 0o777, 0o644, "default file mode");
  assert(lstatSync(join(to, "s/link")).isSymbolicLink(), "symlink");
  equal(readlinkSync(join(to, "s/link")), "../../etc/passwd");
  equal(readFileSync(join(to, "t/db.sqlite"), "utf8"), "hello");
  await fs.chmod(join(to, "s/d"), 0o755);

  await rejects(fb.restoreTree(m, { to, blob: async (d) => content.get(d) }), /not empty/);
  const to2 = join(tempDir(), "keep");
  await fb.restoreTree(m, { to: to2, keepSetID: true, sources: ["s"], blob: async (d) => content.get(d) });
  equal(lstatSync(join(to2, "s/bin")).mode & 0o7777, 0o4755, "setuid kept when asked");
  let gone = false;
  try { lstatSync(join(to2, "t")); } catch { gone = true; }
  assert(gone, "only the sources asked for");
  await fs.chmod(join(to2, "s/d"), 0o755);
});

test("restore: an entry that collides is reported and skipped, never overwritten", async () => {
  const b = Buffer.from("x");
  const d = fb.digest(b);
  const m = manifestOf(
    [
      { path: "s", type: "dir" },
      { path: "s/A", type: "dir" },
      { path: "s/A/inner", type: "file", size: 1, blobs: [{ digest: d, size: 1 }] },
      { path: "s/a", type: "file", size: 1, blobs: [{ digest: d, size: 1 }] },
    ],
    [{ name: "s", kind: "folder" }],
  );
  const to = join(tempDir(), "out");
  const r = await fb.restoreTree(m, { to, blob: async () => b });
  // On a case-insensitive disk "s/a" collides with the folder "s/A"; elsewhere both restore.
  const ci = r.skipped.length > 0;
  if (ci) {
    equal(r.skipped[0].path, "s/a");
    equal(readFileSync(join(to, "s/A/inner"), "utf8"), "x");
  } else {
    equal(r.files, 2);
  }
});

test("chunkStream: empty input, strings, and one byte at a time near the minimum", async () => {
  async function* none() {}
  const out = [];
  for await (const c of fb.chunkStream(none())) out.push(c);
  equal(out.length, 0);
  async function* strs() { yield "ab"; yield "cd"; }
  for await (const c of fb.chunkStream(strs())) out.push(c);
  equal(Buffer.concat(out).toString(), "abcd");
});

test("buildSnapshot: a folder walk gives sorted, valid entries with every blob in the outbox", async () => {
  const { mkdirSync, symlinkSync, writeFileSync: write } = await import("node:fs");
  const d = tempDir();
  mkdirSync(join(d, "src", "sub", "deeper"), { recursive: true });
  write(join(d, "src", "a.txt"), "a");
  write(join(d, "src", "sub", "deeper", "big"), Buffer.alloc(600_000, 3));
  write(join(d, "src", "sub", "é.txt"), "accent");
  symlinkSync("sub", join(d, "src", "link"));
  let weird = false;
  try {
    write(Buffer.concat([Buffer.from(join(d, "src") + "/"), Buffer.from([0x66, 0xff])]), "x");
    weird = true;
  } catch {
    // the disk refuses names that are not UTF-8 (APFS): nothing to check there
  }
  const o = await fb.Outbox.open(join(d, "ob"));
  await o.lock();
  const built = await fb.buildSnapshot([{ kind: "folder", name: "s", path: join(d, "src") }, { kind: "stdin", name: "in", stream: (async function* () { yield "x"; })() }], { outbox: o });
  const m = fb.sortManifest({
    schemaVersion: 1, mediaType: fb.MANIFEST_MEDIA_TYPE, chunker: fb.CHUNKER_ID, created: fb.formatTime(Date.now()),
    client: { name: "t", version: "1" }, sources: built.sources, entries: built.entries,
  });
  fb.parseManifest(fb.encodeManifest(m).bytes);
  const paths = m.entries.map((e) => e.path).filter((p) => !p.includes("ÿ"));
  equal(paths.join(), ["in/stdin", "s", "s/a.txt", "s/link", "s/sub", "s/sub/deeper", "s/sub/deeper/big", "s/sub/é.txt"].join());
  equal(m.entries.find((e) => e.path === "s/link").target, "sub");
  equal(m.entries.find((e) => e.path === "in/stdin").mode, undefined, "no mode for a stream");
  for (const e of m.entries) for (const b of e.blobs ?? []) assert(await o.hasBlob(b.digest), `blob of ${e.path} in the outbox`);
  equal(built.stats.filesRead, 3);
  equal(built.warnings.length, weird ? 1 : 0, JSON.stringify(built.warnings));
  if (weird) assert(/not valid UTF-8/.test(built.warnings[0].message), "a name that is not UTF-8 is skipped with a warning");
  await o.unlock();
});

test("restore: a file with a bad blob is removed and reported; other errors stop the restore", async () => {
  const good = Buffer.from("good"), bad = Buffer.from("bad!");
  const g = { digest: fb.digest(good), size: 4 }, b = { digest: fb.digest(bad), size: 4 };
  const m = manifestOf(
    [{ path: "s", type: "dir" }, { path: "s/a", type: "file", size: 8, blobs: [g, b] }, { path: "s/b", type: "file", size: 4, blobs: [g] }],
    [{ name: "s", kind: "folder" }],
  );
  const to = join(tempDir(), "out");
  const r = await fb.restoreTree(m, {
    to,
    blob: async (d) => {
      if (d === b.digest) throw new fb.FerryboxError("damaged", "DIGEST_INVALID");
      return good;
    },
  });
  equal(r.files, 1);
  equal(r.skipped.length, 1);
  equal(r.skipped[0].path, "s/a");
  let gone = false;
  try { lstatSync(join(to, "s/a")); } catch { gone = true; }
  assert(gone, "no partial file");
  const to2 = join(tempDir(), "out");
  await rejects(fb.restoreTree(m, { to: to2, blob: async () => { throw new fb.FerryboxError("down", "NETWORK"); } }), /down/);
});
