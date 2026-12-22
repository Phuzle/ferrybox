// Builders for the Sync part of a scenario (T-82): snapshots with a small
// file tree each, and what the daemon derives from them.

import type { FileEntry, Scrub, SnapshotDetail, SyncApp, SyncJob, SyncPush, SyncTask } from "../../src/lib/sync"
import { day, hour, iso } from "./types"

// A mock snapshot: its detail, and every entry of its tree by path.
// unreadable: its file list does not verify (422 snapshot_damaged).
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

export const noSync = (now: number): MockSync => ({ push: push(now), apps: [], jobs: [], tasks: [], scrub: { bad: [] }, taken: [] })

// healthySync is the default scenario's: one app, one job, five backups.
export function healthySync(now: number): MockSync {
  const newest = now - 5 * hour
  return {
    push: push(now),
    apps: [{ name: "acme", created: iso(now - 30 * day), disabled: false, createJobs: true, tokenCreated: iso(now - 30 * day) }],
    jobs: [
      {
        tenant: "acme",
        name: "nightly",
        created: iso(now - 30 * day),
        keepDays: 30,
        keepLast: 7,
        snapshots: Array.from({ length: 5 }, (_, i) => snapshot("acme", "nightly", newest - i * day, site(5 - i))),
      },
    ],
    tasks: [],
    scrub: {
      last: { id: 1, started: iso(now - 2 * day), finished: iso(now - 2 * day + 41_000), blobs: 212, bytes: 61_000_000, bad: 0 },
      bad: [],
    },
    taken: [],
  }
}
