// Builders for the Sync part of a scenario (T-82): snapshots with a small
// file tree each, and what the daemon derives from them.

import type { FileEntry, Scrub, SnapshotDetail, SyncApp, SyncJob, SyncPush, SyncTask } from "../../src/lib/sync"
import type { Connection, PullApp, PullJob, Run, RunLogLine, Schedule } from "../../src/lib/pulls"
import { day, hour, iso, min } from "./types"

// A mock snapshot: its detail, and every entry of its tree by path.
// unreadable: its file list does not verify (422 snapshot_damaged).
import type { DraftState } from "../../src/lib/drafts"
import type { MockTests } from "../restore-tests"

export type MockSnapshot = { detail: SnapshotDetail; tree: FileEntry[]; unreadable?: boolean }

// A mock app and job keep only what is set; counts, last backup and health
// come from the snapshots (dev/sync.ts).
export type MockApp = Pick<SyncApp, "name" | "created" | "disabled" | "createJobs" | "tokenCreated">
export type MockJob = Pick<SyncJob, "tenant" | "name" | "created" | "keepDays" | "keepLast"> & { snapshots: MockSnapshot[] }

export type MockSync = {
  push: SyncPush
  apps: MockApp[]
  jobs: MockJob[]
  // A running task moves on at rate bytes a second from its start.
  tasks: (SyncTask & { rate?: number })[]
  scrub: Pick<Scrub, "running" | "last" | "bad"> & { damagedBlobs?: Record<string, number> }
  // Folders on the mock's Mac that a restore may not use, as they exist.
  taken: string[]
  pull: MockPull
  // Test restores; null: the daemon has no such routes yet.
  tests?: MockTests | null
  drafts?: DraftState[] | null
}

// A mock run has its log. live: it goes on writing until it is cancelled.
export type MockRun = Run & { lines: RunLogLine[]; live?: boolean }
export type MockPull = {
  connections: Omit<Connection, "apps">[]
  apps: (Omit<PullApp, "host" | "jobs"> & { jobs: Omit<PullJob, "lastRun" | "schedule">[] })[]
  runs: MockRun[] // newest first
  schedules: Schedule[]
}

const GiB = 1024 ** 3
export const pullJob = (job: string, created: string, sources: PullJob["sources"], maxBytes = 50 * GiB): MockPull["apps"][number]["jobs"][number] => ({ job, sources, maxBytes, created })

// run is one of a job's, with a log that fits how it ended.
export function run(id: number, tenant: string, job: string, started: number, extra: Partial<MockRun> = {}): MockRun {
  const took = 42_000
  const r: MockRun = {
    id,
    tenant,
    job,
    trigger: "schedule",
    attempt: 1,
    state: "done",
    mode: "client",
    started: iso(started),
    files: 0,
    bytes: 0,
    stored: 0,
    drained: 0,
    warnings: 0,
    lines: [],
    ...extra,
  }
  if (r.state !== "running") r.ended ??= iso(started + took)
  if (r.state === "done") {
    r.tag ??= tagOf(started)
    r.files ||= 1_284
    r.bytes ||= 402_000_000
    r.stored ||= 6_100_000
  }
  if (r.lines.length === 0) {
    const text = [
      "starting on web-prod (docker web)",
      "using node v22.11.0 of the app",
      "uploads: 1,281 files, 341 MB",
      "db: copied with sqlite3 .backup, 61 MB",
      r.state === "done"
        ? `done: snapshot ${r.tag}, ${r.files} files, ${r.bytes} bytes, ${r.stored} bytes stored`
        : r.state === "running"
          ? "sending 212 new blobs"
          : r.state === "cancelled"
            ? "cancelled"
            : `${r.state}: ${r.error}`,
    ]
    const lines = r.state === "failed" ? [text[0], text[4]] : text
    r.lines = lines.map((t, i) => ({ id: id * 1000 + i, at: iso(started + (i * took) / lines.length), text: t }))
  }
  return r
}

export const schedule = (tenant: string, job: string, extra: Partial<Schedule> = {}): Schedule => ({
  tenant,
  job,
  kind: "daily",
  at: "03:00",
  alertAfter: 0,
  alertAfterSeconds: 2 * 86_400,
  paused: false,
  state: "waiting",
  late: false,
  failing: false,
  ...extra,
})

export const noPull = (): MockPull => ({ connections: [], apps: [], runs: [], schedules: [] })

// healthyPull is the default scenario's: one app in a container, pulled
// every night.
function healthyPull(now: number): MockPull {
  const last = now - 7 * hour
  return {
    connections: [{ name: "vps", host: "web-prod", created: iso(now - 10 * day) }],
    apps: [
      {
        tenant: "shop",
        connection: "vps",
        runtime: "docker",
        target: "web",
        created: iso(now - 10 * day),
        jobs: [
          pullJob("data", iso(now - 10 * day), [
            { kind: "folder", name: "uploads", path: "/app/uploads" },
            { kind: "postgres", name: "main", database: "shop", passwordEnv: "PGPASSWORD" },
          ]),
        ],
      },
    ],
    runs: Array.from({ length: 4 }, (_, i) => run(4 - i, "shop", "data", last - i * day)),
    schedules: [schedule("shop", "data", { next: iso(now + 17 * hour), lastGood: iso(last + min) })],
  }
}

export const push = (now: number): SyncPush => ({
  url: "http://127.0.0.1:7320",
  receiptKeys: [
    { key: "ed25519:bW9jay1yZWNlaXB0LWtleS1hY3RpdmUtMDAwMDAwMDA", status: "active", created: iso(now - 20 * day) },
    { key: "ed25519:bW9jay1yZWNlaXB0LWtleS1yZXRpcmVkLTAwMDAwMDA", status: "retired", created: iso(now - 90 * day) },
  ],
})

// A tree in short: a path with its size, or a symlink with its target.
export type Leaf = [path: string, sizeOrTarget: number | string, mode?: number]

export function tree(leaves: Leaf[], mtime: number): FileEntry[] {
  const out = new Map<string, FileEntry>()
  const at = iso(mtime)
  for (const [path, v, mode] of leaves) {
    const parts = path.split("/")
    const name = parts[parts.length - 1]
    for (let i = 1; i < parts.length; i++) {
      const p = parts.slice(0, i).join("/")
      const d = out.get(p) ?? { name: parts[i - 1], path: p, type: "dir" as const, mode: 0o755, mtime: at, files: 0, bytes: 0 }
      if (typeof v === "number") {
        d.files = (d.files ?? 0) + 1
        d.bytes = (d.bytes ?? 0) + v
      }
      out.set(p, d)
    }
    out.set(path, typeof v === "number" ? { name, path, type: "file", mode: mode ?? 0o644, mtime: at, size: v } : { name, path, type: "symlink", target: v })
  }
  return [...out.values()]
}

const hash = (s: string) => {
  let h = 2166136261
  for (const c of s) h = Math.imul(h ^ c.codePointAt(0)!, 16777619) >>> 0
  return h.toString(16).padStart(8, "0").repeat(8)
}

export const tagOf = (ms: number) => new Date(ms).toISOString().slice(0, 19).replace(/[-:]/g, "") + "Z"

export function snapshot(app: string, job: string, ms: number, leaves: Leaf[], extra: Partial<SnapshotDetail> = {}): MockSnapshot {
  const t = tree(leaves, ms - 3 * hour)
  const files = t.filter((e) => e.type === "file")
  const sources = [...new Set(t.map((e) => e.path.split("/")[0]))]
  return {
    tree: t,
    detail: {
      tag: tagOf(ms),
      manifest: `sha256:${hash(app + job + ms)}`,
      committed: iso(ms),
      created: iso(ms - 40_000),
      files: files.length,
      bytes: files.reduce((n, f) => n + (f.size ?? 0), 0),
      blobs: files.length + 2,
      damaged: false,
      tenant: app,
      job,
      newest: false,
      client: { name: "@phuzle/ferrybox", version: "0.3.0" },
      labels: {},
      sources: sources.map((name) => ({ name, kind: name === "db" ? "sqlite" : "folder" })),
      dirs: t.filter((e) => e.type === "dir").length,
      symlinks: t.filter((e) => e.type === "symlink").length,
      ...extra,
    },
  }
}

// site is an ordinary backup: a site's uploads and its database. n makes
// each day's a little different.
export const site = (n: number): Leaf[] => [
  ["files/images/logo.svg", 4_120],
  ["files/images/hero.jpg", 1_840_300],
  ...Array.from({ length: 6 + (n % 5) }, (_, i): Leaf => [`files/images/photo-${String(i + 1).padStart(2, "0")}.jpg`, 820_000 + i * 31_000]),
  ["files/config/app.toml", 1_204 + n * 3, 0o600],
  ["files/current", "images/hero.jpg"],
  ["db/data.db", 48_200_000 + n * 40_960, 0o600],
]

export const noSync = (now: number): MockSync => ({ push: push(now), apps: [], jobs: [], tasks: [], scrub: { bad: [] }, taken: [], pull: noPull() })

// healthySync is the default scenario's: one app, one job, five backups.
export function healthySync(now: number): MockSync {
  const newest = now - 5 * hour
  return {
    push: push(now),
    apps: [
      { name: "acme", created: iso(now - 30 * day), disabled: false, createJobs: true, tokenCreated: iso(now - 30 * day) },
      { name: "shop", created: iso(now - 10 * day), disabled: false, createJobs: true },
    ],
    jobs: [
      {
        tenant: "acme",
        name: "nightly",
        created: iso(now - 30 * day),
        keepDays: 30,
        keepLast: 7,
        snapshots: Array.from({ length: 5 }, (_, i) => snapshot("acme", "nightly", newest - i * day, site(5 - i))),
      },
      {
        tenant: "shop",
        name: "data",
        created: iso(now - 10 * day),
        keepDays: 30,
        keepLast: 7,
        snapshots: Array.from({ length: 4 }, (_, i) => snapshot("shop", "data", now - 7 * hour - i * day, site(4 - i))),
      },
    ],
    tasks: [],
    scrub: {
      last: { id: 1, started: iso(now - 2 * day), finished: iso(now - 2 * day + 41_000), blobs: 212, bytes: 61_000_000, bad: 0 },
      bad: [],
    },
    taken: [],
    pull: healthyPull(now),
  }
}
