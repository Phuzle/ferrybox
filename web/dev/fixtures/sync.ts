// sync: every state of the Sync pages (T-82). acme has a damaged snapshot,
// one whose file list cannot be read, a folder with over 200 files and file
// names meant to mislead; metrics has over 100 snapshots (pages); blog has
// no backup yet; old-shop is disabled. Tasks: a restore running, one that
// failed with problems, one cancelled, a check that found damage and one
// that did not. The folder the restore dialog suggests for acme's newest
// snapshot exists (destination_exists). Fixture confirm409 refuses the
// first confirmation (confirm_stale); empty has no apps; error fails.

import base from "./default"
import { noPull, push, site, snapshot, tagOf, type Leaf, type MockSync } from "./sync-data"
import { day, hour, iso, min, type Fixture, type FixtureFn } from "./types"

const awkward: Leaf[] = [
  ["files/awkward/two\nlines.txt", 12],
  ["files/awkward/\"quoted\" & <img src=x onerror=alert(1)>.txt", 340],
  // Reads "invoice-exe.pdf" where the override is obeyed.
  ["files/awkward/invoice-\u202Efdp.exe", 88_000, 0o755],
  ["files/awkward/חשבונית 2026.pdf", 71_200],
  ["files/awkward/zero\u200Bwidth.txt", 5],
  ["files/awkward/trailing space ", 7],
  ["files/awkward/tab\tand\u001B[31mescape", 9],
  ["files/awkward/👩‍💻 notes.md", 2_048],
  [`files/awkward/${"a-very-long-name-".repeat(12)}.log`, 1_000],
  ["files/awkward/link", "../../\u202Egnp.x\nnext"],
  ["files/awkward/#50% off?.txt", 44],
]

const logs: Leaf[] = Array.from({ length: 450 }, (_, i) => [`files/logs/access-${String(i + 1).padStart(4, "0")}.log`, 10_000 + i * 17])

export function fullSync(now: number): MockSync {
  const newest = now - 5 * hour
  const nightly = Array.from({ length: 12 }, (_, i) =>
    snapshot("acme", "nightly", newest - i * day, i < 2 ? [...site(12 - i), ...logs, ...(i === 0 ? awkward : [])] : site(12 - i), {
      labels: i === 0 ? { host: "web-1", note: "before\u202E the move\n" } : {},
    })
  )
  nightly[3].detail.damaged = true
  nightly[6].detail.damaged = true
  nightly[6].unreadable = true
  const ref = (i: number) => ({ tenant: "acme", job: "nightly", tag: nightly[i].detail.tag })
  const d = new Date(newest)
  const today = `${d.getFullYear()}${String(d.getMonth() + 1).padStart(2, "0")}${String(d.getDate()).padStart(2, "0")}`
  return {
    push: push(now),
    apps: [
      { name: "acme", created: iso(now - 60 * day), disabled: false, createJobs: true, tokenCreated: iso(now - 9 * day) },
      { name: "blog", created: iso(now - 20 * min), disabled: false, createJobs: true, tokenCreated: iso(now - 20 * min) },
      { name: "metrics", created: iso(now - 40 * day), disabled: false, createJobs: false, tokenCreated: iso(now - 40 * day) },
      { name: "old-shop", created: iso(now - 200 * day), disabled: true, createJobs: true, tokenCreated: iso(now - 200 * day) },
    ],
    jobs: [
      { tenant: "acme", name: "nightly", created: iso(now - 60 * day), keepDays: 30, keepLast: 7, snapshots: nightly },
      {
        tenant: "acme",
        name: "db",
        created: iso(now - 12 * day),
        keepDays: 0,
        keepLast: 1,
        snapshots: [snapshot("acme", "db", now - 50 * min, [["db/data.db", 48_900_000, 0o600]])],
      },
      { tenant: "blog", name: "weekly", created: iso(now - 15 * min), keepDays: 90, keepLast: 4, snapshots: [] },
      {
        tenant: "metrics",
        name: "hourly",
        created: iso(now - 40 * day),
        keepDays: 14,
        keepLast: 24,
        snapshots: Array.from({ length: 240 }, (_, i) => snapshot("metrics", "hourly", now - 20 * min - i * hour, [["data/points.bin", 5_000_000 + (240 - i) * 900]])),
      },
      {
        tenant: "old-shop",
        name: "nightly",
        created: iso(now - 200 * day),
        keepDays: 30,
        keepLast: 2,
        snapshots: [snapshot("old-shop", "nightly", now - 80 * day, site(2)), snapshot("old-shop", "nightly", now - 81 * day, site(1))],
      },
    ],
    tasks: [
      {
        id: "a1running",
        kind: "restore",
        state: "running",
        ...ref(0),
        to: "/Users/you/Downloads/acme-everything",
        started: iso(now - 2 * min),
        doneBytes: 0,
        totalBytes: 9_000_000_000,
        problemCount: 0,
        rate: 12_000_000,
      },
      {
        id: "b2problems",
        kind: "restore",
        state: "failed",
        ...ref(3),
        path: "files/images",
        to: "/Users/you/Downloads/acme-images",
        started: iso(now - 12 * min),
        ended: iso(now - 11 * min),
        doneBytes: 7_100_000,
        totalBytes: 8_900_000,
        error: "3 entries were not restored",
        problemCount: 3,
        result: {
          files: 7,
          dirs: 1,
          symlinks: 0,
          bytes: 7_100_000,
          blobs: 9,
          setids: 1,
          problems: [
            { path: "files/images/hero.jpg", blob: `sha256:${"4f".repeat(32)}`, reason: "the data is damaged in the backup" },
            { path: "files/images/photo-\u202Egpj.02.sh", reason: "file name too long\nfor this disk", skipped: 1 },
          ],
        },
      },
      {
        id: "c3cancelled",
        kind: "restore",
        state: "cancelled",
        tenant: "metrics",
        job: "hourly",
        tag: tagOf(now - 20 * min - hour),
        to: "/Users/you/Downloads/metrics-hourly",
        started: iso(now - 25 * min),
        ended: iso(now - 24 * min),
        doneBytes: 2_100_000,
        totalBytes: 5_215_100,
        problemCount: 0,
      },
      {
        id: "d4damaged",
        kind: "verify",
        state: "failed",
        ...ref(3),
        started: iso(now - 31 * min),
        ended: iso(now - 30 * min),
        doneBytes: 56_000_000,
        totalBytes: 56_000_000,
        error: "1 blob is damaged",
        problemCount: 1,
        result: {
          files: 12,
          dirs: 4,
          symlinks: 1,
          bytes: 56_000_000,
          blobs: 14,
          setids: 0,
          problems: [{ blob: `sha256:${"4f".repeat(32)}`, reason: "its data does not match its digest" }],
        },
      },
      {
        id: "e5fine",
        kind: "verify",
        state: "done",
        ...ref(1),
        started: iso(now - 41 * min),
        ended: iso(now - 40 * min),
        doneBytes: 60_000_000,
        totalBytes: 60_000_000,
        problemCount: 0,
        result: { files: 463, dirs: 5, symlinks: 1, bytes: 60_000_000, blobs: 465, setids: 0, problems: [] },
      },
    ],
    scrub: {
      last: { id: 7, started: iso(now - 26 * hour), finished: iso(now - 26 * hour + 95_000), blobs: 1_284, bytes: 402_000_000, bad: 1 },
      bad: [{ tenant: "acme", digest: `sha256:${"4f".repeat(32)}`, since: iso(now - 26 * hour) }],
    },
    taken: [`/Users/you/Downloads/acme-nightly-${today}`],
    pull: noPull(),
  }
}

const fixture: FixtureFn = (now) => ({ ...base(now), sync: fullSync(now) }) satisfies Fixture

export default fixture
