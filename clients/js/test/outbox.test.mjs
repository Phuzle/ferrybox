// The outbox: its lock, atomic records and the sweep (section 11).
import { promises as fs, utimesSync, writeFileSync, existsSync, readdirSync } from "node:fs";
import { hostname } from "node:os";
import { join } from "node:path";
import * as fb from "../dist/index.mjs";
import { test, assert, equal, rejects } from "./harness.mjs";
import { tempDir } from "./util.mjs";

const lockFile = (o) => join(o.root, "lock");

test("the lock is exclusive while its holder lives", async () => {
  const dir = tempDir();
  const a = await fb.Outbox.open(dir);
  await a.lock();
  const b = await fb.Outbox.open(dir);
  await rejects(b.lock(), /in use/);
  await a.unlock();
  await b.lock();
  await b.unlock();
  assert(!existsSync(lockFile(b)), "unlock removes the lock");
});

test("a lock of a dead process on this host, or with an old heartbeat, is stale", async () => {
  const dir = tempDir();
  const o = await fb.Outbox.open(dir);
  const now = fb.formatTime(Date.now());
  writeFileSync(lockFile(o), JSON.stringify({ pid: 2 ** 22 + 12345, host: hostname(), started: now, heartbeat: now }));
  await o.lock();
  await o.unlock();
  const old = fb.formatTime(Date.now() - 11 * 60_000);
  writeFileSync(lockFile(o), JSON.stringify({ pid: 1, host: "elsewhere", started: old, heartbeat: old }));
  await o.lock();
  await o.unlock();
  // A live one elsewhere with a fresh heartbeat is not.
  writeFileSync(lockFile(o), JSON.stringify({ pid: 1, host: "elsewhere", started: now, heartbeat: now }));
  await rejects(o.lock(), /in use/);
});

test("a holder whose lock was taken over stops and deletes nothing", async () => {
  const dir = tempDir();
  const o = await fb.Outbox.open(dir);
  await o.lock();
  const now = fb.formatTime(Date.now());
  writeFileSync(lockFile(o), JSON.stringify({ pid: 1, host: "elsewhere", started: now, heartbeat: now }));
  o.checkLock(); // not noticed until the next heartbeat
  await o.heartbeat();
  let lost;
  try {
    o.checkLock();
  } catch (e) {
    lost = e;
  }
  assert(lost instanceof fb.LockLostError, "checkLock throws LockLostError");
  await rejects(o.sweep(), /took over/);
  await o.unlock(); // must not remove the other client's lock
  assert(existsSync(lockFile(o)), "the other client's lock stays");
});

test("records and blobs are written whole, 0600 in 0700 folders", async () => {
  const dir = tempDir();
  const o = await fb.Outbox.open(dir);
  await o.lock();
  const d = await o.writeBlob(Buffer.from("hello"));
  equal(d, fb.digest(Buffer.from("hello")));
  const got = await o.readBlobContent(d, 5);
  equal(got.toString(), "hello");
  const rec = { version: 1, tenant: "acme", job: "db", tag: "t1", manifest: d, size: 5, created: fb.formatTime(Date.now()), attempts: 0 };
  await o.writeRecord("pending", rec);
  const st = await fs.stat(join(o.root, "pending", "acme", "db", "t1.json"));
  equal(st.mode & 0o777, 0o600, "record mode");
  equal((await fs.stat(join(o.root, "pending"))).mode & 0o777, 0o700, "folder mode");
  equal((await o.pending()).length, 1);
  equal(readdirSync(join(o.root, "tmp")).length, 0, "nothing left in tmp");
  await o.unlock();
});

test("the sweep keeps named and young blobs, and skips when a record is unreadable", async () => {
  const dir = tempDir();
  const o = await fb.Outbox.open(dir);
  await o.lock();
  const content = Buffer.from("file content");
  const blob = await o.writeBlob(content);
  const m = fb.sortManifest({
    schemaVersion: 1, mediaType: fb.MANIFEST_MEDIA_TYPE, chunker: fb.CHUNKER_ID, created: fb.formatTime(Date.now()),
    client: { name: "t", version: "1" }, sources: [{ name: "f", kind: "file" }],
    entries: [{ path: "f/a", type: "file", size: content.length, blobs: [{ digest: blob, size: content.length }] }],
  });
  const { bytes, digest } = fb.encodeManifest(m);
  await o.writeBlob(bytes, digest);
  await o.writeRecord("pending", { version: 1, tenant: "acme", job: "db", tag: "t1", manifest: digest, size: bytes.length, created: fb.formatTime(Date.now()), attempts: 0 });
  const orphan = await o.writeBlob(Buffer.from("orphan"));
  const young = await o.writeBlob(Buffer.from("young orphan"));
  const age = (d) => {
    const hex = d.slice(7);
    for (const f of [hex, hex + ".zst"]) {
      const p = join(o.root, "blobs", "sha256", hex.slice(0, 2), f);
      if (existsSync(p)) utimesSync(p, new Date(Date.now() - 2 * 86400_000), new Date(Date.now() - 2 * 86400_000));
    }
  };
  for (const d of [blob, digest, orphan]) age(d);
  // An unreadable record: nothing is deleted.
  await fs.mkdir(join(o.root, "failed", "acme", "db"), { recursive: true });
  writeFileSync(join(o.root, "failed", "acme", "db", "bad.json"), "{not json");
  let r = await o.sweep();
  assert(r.skipped, "sweep skipped");
  assert(await o.hasBlob(orphan), "orphan kept while a record is unreadable");
  await fs.rm(join(o.root, "failed", "acme", "db", "bad.json"));
  r = await o.sweep();
  equal(r.blobs, 1, "one blob swept");
  assert(!(await o.hasBlob(orphan)), "old orphan swept");
  assert(await o.hasBlob(young), "young orphan kept");
  assert(await o.hasBlob(blob) && (await o.hasBlob(digest)), "named blobs kept");
  await o.unlock();
});
