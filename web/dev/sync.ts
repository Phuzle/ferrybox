// The mock's Sync routes (T-81's contract), on the scenario's MockSync.
// Tasks move by the clock; restores, checks and scrubs started here end
// after a few seconds and send the change events the daemon sends.

import type { ActivityItem } from "../src/lib/activity"
import type { DiffChange, FileEntry, Scrub, Snapshot, SnapshotDetail, SyncApp, SyncHealth, SyncJob, SyncTask } from "../src/lib/sync"
import type { MockJob, MockSnapshot, MockSync } from "./fixtures/sync-data"
import { cancelRun, pullActivity, pullRoutes, startRun } from "./pulls"
import { draftRoutes } from "./drafts"
import { iso } from "./fixtures/types"
import { cancelTest, testActivity, testRoutes } from "./restore-tests"
import { fail, json, need, num, type SyncCtx, type SyncRoute } from "./sync-route"

const home = "/Users/you"
const nameRe = /^[a-z0-9][a-z0-9-]{0,62}$/

function health(snaps: MockSnapshot[]): { health: SyncHealth; damagedSnapshots: number } {
  const damagedSnapshots = snaps.filter((s) => s.detail.damaged).length
  return { health: damagedSnapshots ? "damaged" : snaps.length ? "ok" : "empty", damagedSnapshots }
}

// lateOr makes a health "late" when a schedule under name says so: worse
// than anything but damage.
function lateOr(s: MockSync, tenant: string, h: ReturnType<typeof health>, job?: string) {
  const late = s.pull.schedules.some((x) => x.tenant === tenant && (!job || x.job === job) && x.late)
  return late && h.health !== "damaged" ? { ...h, health: "late" } : h
}

function jobOut(s: MockSync, { snapshots, ...j }: MockJob): SyncJob {
  const n = snapshots[0]?.detail
  return { ...j, snapshots: snapshots.length, ...(n && { newest: n.tag, newestAt: n.committed }), ...lateOr(s, j.tenant, health(snapshots), j.name) }
}

export function appOut(s: MockSync, name: string): SyncApp {
  const app = need(s.apps.find((a) => a.name === name), "tenant_unknown", `no app "${name}"`)
  const jobs = s.jobs.filter((j) => j.tenant === name)
  const snaps = jobs.flatMap((j) => j.snapshots)
  const last = snaps.map((x) => x.detail.committed).sort().at(-1)
  return {
    ...app,
    jobs: jobs.length,
    snapshots: snaps.length,
    blobs: snaps.reduce((n, x) => n + x.detail.blobs, 0),
    storedBytes: Math.round(jobs.reduce((n, j) => n + (j.snapshots[0]?.detail.bytes ?? 0) * 1.3, 0)),
    ...(last && { lastBackup: last }),
    ...lateOr(s, name, health(snaps)),
  }
}

function findJob(c: SyncCtx): MockJob {
  appOut(c.sync, c.p.tenant)
  return need(c.sync.jobs.find((j) => j.tenant === c.p.tenant && j.name === c.p.job), "job_unknown", `app ${c.p.tenant} has no job "${c.p.job}"`)
}

function findSnapshot(c: SyncCtx, tag = c.p.tag): { job: MockJob; snap: MockSnapshot; index: number } {
  const job = findJob(c)
  const index = tag === "latest" ? 0 : job.snapshots.findIndex((x) => x.detail.tag === tag)
  return { job, index, snap: need(job.snapshots[index], "snapshot_unknown", `no snapshot ${tag} in ${job.tenant}/${job.name}`) }
}

function readable(snap: MockSnapshot): MockSnapshot {
  if (snap.unreadable) throw fail(422, "snapshot_damaged", `the file list of ${snap.detail.tag} does not verify: its data is damaged`)
  return snap
}

const brief = ({ tag, manifest, committed, files, bytes, blobs, damaged }: SnapshotDetail): Snapshot => ({ tag, manifest, committed, files, bytes, blobs, damaged })

const order = (a: FileEntry, b: FileEntry) =>
  Number(b.type === "dir") - Number(a.type === "dir") || (a.name < b.name ? -1 : a.name > b.name ? 1 : 0)

function diff(from: FileEntry[], to: FileEntry[]): DiffChange[] {
  const a = new Map(from.map((e) => [e.path, e]))
  const b = new Map(to.map((e) => [e.path, e]))
  const out: DiffChange[] = []
  for (const p of [...new Set([...a.keys(), ...b.keys()])].sort()) {
    const x = a.get(p)
    const y = b.get(p)
    if (!x) out.push({ op: "+", path: p, type: y!.type, detail: y!.size !== undefined ? `${y!.size} bytes` : undefined })
    else if (!y) out.push({ op: "-", path: p, type: x.type, detail: x.size !== undefined ? `${x.size} bytes` : undefined })
    else if (x.type !== "dir" && (x.size !== y.size || x.target !== y.target)) out.push({ op: "~", path: p, type: y.type, detail: `${x.size} to ${y.size} bytes` })
  }
  return out
}

// ---- tasks

type MockTask = MockSync["tasks"][number]

function taskOut(t: MockTask): SyncTask {
  if (t.state === "running") t.doneBytes = Math.min(t.totalBytes, Math.round(((Date.now() - Date.parse(t.started)) / 1000) * (t.rate ?? 0)))
  // eslint-disable-next-line @typescript-eslint/no-unused-vars
  const { rate, ...out } = t
  return out
}

function startTask(c: SyncCtx, snap: MockSnapshot, extra: Pick<SyncTask, "kind"> & Partial<SyncTask>, size: { files: number; dirs: number; symlinks: number; bytes: number }): SyncTask {
  const d = snap.detail
  const t: MockTask = {
    id: crypto.randomUUID().replaceAll("-", "").slice(0, 16),
    state: "running",
    tenant: d.tenant,
    job: d.job,
    tag: d.tag,
    started: iso(Date.now()),
    doneBytes: 0,
    totalBytes: size.bytes,
    problemCount: 0,
    rate: size.bytes / 6,
    ...extra,
  }
  c.sync.tasks.unshift(t)
  c.changed("sync.tasks")
  const tick = setInterval(() => {
    if (t.state !== "running") return clearInterval(tick)
    c.changed("sync.tasks")
    if (Date.now() - Date.parse(t.started) < 6000) return
    clearInterval(tick)
    const bad = t.kind === "verify" && d.damaged
    Object.assign(t, {
      state: bad ? "failed" : "done",
      ended: iso(Date.now()),
      doneBytes: t.totalBytes,
      problemCount: bad ? 1 : 0,
      result: { ...size, blobs: d.blobs, setids: 0, problems: bad ? [{ blob: `sha256:${"4f".repeat(32)}`, reason: "its data does not match its digest" }] : [] },
      ...(bad && { error: "1 blob is damaged" }),
    })
    c.changed("sync.tasks")
    if (bad) c.changed("sync.snapshots")
  }, 1000)
  return taskOut(t)
}

// syncActivity is the tasks as activity items (kinds sync-restore and
// sync-verify).
export function syncActivity(s: MockSync): ActivityItem[] {
  return [...pullActivity(s), ...testActivity(s), ...s.tasks.map((x): ActivityItem => {
    const t = taskOut(x)
    const pct = t.totalBytes ? Math.floor((100 * t.doneBytes) / t.totalBytes) : 0
    return {
      id: `sync-${t.kind}:${t.id}`,
      kind: `sync-${t.kind}`,
      ref: t.id,
      title: `${t.kind === "restore" ? "Restore" : "Verify"} ${t.tenant}/${t.job}@${t.tag}`,
      detail: t.state === "running" ? `${pct}%${t.to ? ` to ${t.to}` : ""}` : t.state === "cancelled" ? "Cancelled" : (t.error ?? "Done"),
      state: t.state === "cancelled" ? "stopped" : t.state,
      started: t.started,
      updated: t.ended ?? t.started,
      link: `/sync/tasks/${t.id}`,
      actions: t.state === "running" ? ["cancel"] : [],
    }
  })]
}

// syncAct is an action on a Sync activity item: a pull's id is its run's.
export function syncAct(s: MockSync, item: string, id: string, action: string, changed: (kind: string) => void) {
  const pull = /^sync-pull:(\d+)$/.exec(item)
  if (item.startsWith("sync-test:")) {
    cancelTest(s, id)
    return changed("sync.tests")
  }
  if (!pull) return cancelTask(s, id)
  const r = s.pull.runs.find((x) => x.id === Number(pull[1]))
  if (r && action === "cancel") cancelRun(s, r)
  if (r && action === "retry") startRun(s, r.tenant, r.job, changed)
  changed("sync.runs")
}

function cancelTask(s: MockSync, id: string) {
  const t = s.tasks.find((x) => x.id === id)
  if (!t || t.state !== "running") return
  taskOut(t)
  Object.assign(t, { state: "cancelled", ended: iso(Date.now()) })
}

const running = (s: MockSync) => s.tasks.filter((t) => t.state === "running")

// ---- downloads

function download(c: SyncCtx): Response {
  const { snap } = findSnapshot(c)
  readable(snap)
  const path = c.url.searchParams.get("path") ?? ""
  const e = path ? need(snap.tree.find((x) => x.path === path), "path_unknown", "no such file in the snapshot") : undefined
  if (e?.type === "symlink") return fail(400, "bad_request", "a symlink has no data to download")
  if (snap.detail.damaged && e?.type === "file") return fail(422, "snapshot_damaged", "the file's data is damaged")
  const file = e?.type === "file"
  const body = file ? `mock contents of a ${e.size}-byte file\n` : "mock tar\n"
  const name = file ? "download" : `${snap.detail.tenant}-${snap.detail.job}-${snap.detail.tag}.tar`
  return new Response(c.req.method === "HEAD" ? null : body, {
    headers: {
      "Content-Type": file ? "application/octet-stream" : "application/x-tar",
      "Content-Disposition": `attachment; filename="${name}"; filename*=UTF-8''${encodeURIComponent(file ? e.name : name)}`,
      "X-Content-Type-Options": "nosniff",
    },
  })
}

// ---- routes

const S = "/v1/sync/tenants/{tenant}/jobs/{job}/snapshots"
const secret = () => `fbx_${crypto.randomUUID().replaceAll("-", "")}`

function setDisabled(c: SyncCtx, disabled: boolean): Response {
  appOut(c.sync, c.p.tenant)
  c.sync.apps.find((a) => a.name === c.p.tenant)!.disabled = disabled
  for (const p of c.sync.pull.schedules.filter((x) => x.tenant === c.p.tenant)) p.state = p.paused ? "paused" : disabled ? "disabled" : p.kind === "none" ? "none" : "waiting"
  c.changed("sync.tenants")
  return json(200, { tenant: appOut(c.sync, c.p.tenant) })
}

const scrubOut = (s: MockSync): Scrub => ({
  running: s.scrub.running,
  last: s.scrub.last,
  bad: s.scrub.bad,
  damaged: s.jobs.flatMap((j) => j.snapshots.filter((x) => x.detail.damaged).map((x) => ({ tenant: j.tenant, job: j.name, tag: x.detail.tag, bad: 1 }))),
})

const table: SyncRoute[] = [
  { method: "GET", pattern: "/v1/sync/tenants", handle: (c) => json(200, { tenants: c.sync.apps.map((a) => appOut(c.sync, a.name)), push: c.sync.push }) },
  {
    method: "POST",
    pattern: "/v1/sync/tenants",
    handle: async (c) => {
      const { name = "" } = await c.body<{ name?: string }>()
      if (!nameRe.test(name)) return fail(400, "name_invalid", `app name "${name}": 1-63 of a-z 0-9 -, first a letter or digit`)
      if (c.sync.apps.some((a) => a.name === name)) return fail(409, "tenant_exists", `there is already an app ${name}`)
      const now = iso(Date.now())
      c.sync.apps.push({ name, created: now, disabled: false, createJobs: true, tokenCreated: now })
      c.sync.apps.sort((a, b) => (a.name < b.name ? -1 : 1))
      c.changed("sync.tenants")
      return json(201, { tenant: appOut(c.sync, name), token: secret(), push: c.sync.push })
    },
  },
  {
    method: "GET",
    pattern: "/v1/sync/tenants/{tenant}",
    handle: (c) =>
      json(200, { tenant: appOut(c.sync, c.p.tenant), jobs: c.sync.jobs.filter((j) => j.tenant === c.p.tenant).map((j) => jobOut(c.sync, j)), push: c.sync.push }),
  },
  {
    method: "DELETE",
    pattern: "/v1/sync/tenants/{tenant}",
    handle: (c) => {
      const tenant = appOut(c.sync, c.p.tenant)
      const asked = c.confirm(`tenant:${tenant.name}:${tenant.created}`, `this removes ${tenant.name}, its jobs, snapshots and data`, { tenant })
      if (asked) return asked
      if (running(c.sync).some((t) => t.tenant === tenant.name)) return fail(409, "in_use", `a restore or verify of ${tenant.name} runs: cancel it first`)
      c.sync.apps = c.sync.apps.filter((a) => a.name !== tenant.name)
      c.sync.jobs = c.sync.jobs.filter((j) => j.tenant !== tenant.name)
      c.changed("sync.tenants")
      return json(200, {})
    },
  },
  {
    method: "POST",
    pattern: "/v1/sync/tenants/{tenant}/token",
    handle: (c) => {
      appOut(c.sync, c.p.tenant)
      c.sync.apps.find((a) => a.name === c.p.tenant)!.tokenCreated = iso(Date.now())
      c.changed("sync.tenants")
      return json(200, { tenant: appOut(c.sync, c.p.tenant), token: secret(), push: c.sync.push })
    },
  },
  { method: "POST", pattern: "/v1/sync/tenants/{tenant}/disable", handle: (c) => setDisabled(c, true) },
  { method: "POST", pattern: "/v1/sync/tenants/{tenant}/enable", handle: (c) => setDisabled(c, false) },
  {
    method: "GET",
    pattern: "/v1/sync/jobs",
    handle: (c) => {
      const only = c.url.searchParams.get("tenant")
      return json(200, { jobs: c.sync.jobs.filter((j) => !only || j.tenant === only).map((j) => jobOut(c.sync, j)) })
    },
  },
  {
    method: "PUT",
    pattern: "/v1/sync/tenants/{tenant}/jobs/{job}/retention",
    handle: async (c) => {
      // A pulled job may have no backup yet.
      const pulled = c.sync.pull.apps.some((a) => a.tenant === c.p.tenant && a.jobs.some((j) => j.job === c.p.job))
      if (pulled && !c.sync.jobs.some((j) => j.tenant === c.p.tenant && j.name === c.p.job))
        c.sync.jobs.push({ tenant: c.p.tenant, name: c.p.job, created: new Date().toISOString(), keepDays: 30, keepLast: 7, snapshots: [] })
      const job = findJob(c)
      const { keepDays = job.keepDays, keepLast = job.keepLast } = await c.body<{ keepDays?: number; keepLast?: number }>()
      if (!(keepDays >= 0 && keepDays <= 36500) || !(keepLast >= 1 && keepLast <= 100000)) return fail(400, "bad_request", "keepDays is 0-36500, keepLast 1-100000")
      const keeps = (x: MockSnapshot, i: number, days: number, last: number) => i < Math.max(last, 1) || Date.now() - Date.parse(x.detail.committed) < days * 86_400_000
      const gone = job.snapshots.filter((x, i) => keeps(x, i, job.keepDays, job.keepLast) && !keeps(x, i, keepDays, keepLast))
      if (gone.length) {
        const end = ({ detail: d }: MockSnapshot) => ({ tag: d.tag, committed: d.committed })
        const removes = { count: gone.length, oldest: end(gone.at(-1)!), newest: end(gone[0]) }
        const asked = c.confirm(`retention:${job.tenant}/${job.name}:${keepDays}:${keepLast}`, `this drops ${gone.length} snapshots at the next prune`, { job: jobOut(c.sync, job), keepDays, keepLast, removes })
        if (asked) return asked
      }
      Object.assign(job, { keepDays, keepLast })
      c.changed("sync.snapshots")
      return json(200, { job: jobOut(c.sync, job) })
    },
  },
  {
    method: "GET",
    pattern: S,
    handle: (c) => {
      const job = findJob(c)
      const limit = num(c, "limit", 100, 1000)
      const after = c.url.searchParams.get("after")
      const start = after ? job.snapshots.findIndex((x) => x.detail.tag === after) + 1 : 0
      if (after && start === 0) return fail(404, "snapshot_unknown", `no snapshot ${after}: it may have been pruned`)
      const page = job.snapshots.slice(start, start + limit)
      return json(200, { snapshots: page.map((x) => brief(x.detail)), ...(start + limit < job.snapshots.length && { next: page.at(-1)!.detail.tag }) })
    },
  },
  {
    method: "GET",
    pattern: `${S}/{tag}`,
    handle: (c) => {
      const { job, snap, index } = findSnapshot(c)
      readable(snap)
      const previous = job.snapshots[index + 1]?.detail.tag
      return json(200, { ...snap.detail, newest: index === 0, ...(previous && { previous }) })
    },
  },
  {
    method: "DELETE",
    pattern: `${S}/{tag}`,
    handle: (c) => {
      const { job, snap, index } = findSnapshot(c)
      const d = snap.detail
      const asked = c.confirm(`snapshot:${d.tenant}/${d.job}@${d.tag}:${d.manifest}`, `this removes the snapshot ${d.tag}`, {
        snapshot: brief(d),
        newest: index === 0,
        only: job.snapshots.length === 1,
      })
      if (asked) return asked
      if (running(c.sync).some((t) => t.tenant === d.tenant && t.job === d.job && t.tag === d.tag)) return fail(409, "in_use", `a restore or verify of ${d.tag} runs: cancel it first`)
      job.snapshots.splice(index, 1)
      c.changed("sync.snapshots")
      return json(200, {})
    },
  },
  {
    method: "GET",
    pattern: `${S}/{tag}/files`,
    handle: (c) => {
      const { snap } = findSnapshot(c)
      readable(snap)
      const path = c.url.searchParams.get("path") ?? ""
      if (path) {
        const at = need(snap.tree.find((e) => e.path === path), "path_unknown", "no such folder in the snapshot")
        if (at.type !== "dir") return fail(400, "bad_request", "path is not a folder")
      }
      const all = snap.tree.filter((e) => e.path === (path ? `${path}/${e.name}` : e.name)).sort(order)
      const offset = num(c, "offset", 0, 1e9)
      return json(200, { path, total: all.length, offset, entries: all.slice(offset, offset + num(c, "limit", 200, 1000)) })
    },
  },
  {
    method: "GET",
    pattern: `${S}/{tag}/diff`,
    handle: (c) => {
      const { job, snap, index } = findSnapshot(c)
      const from = c.url.searchParams.get("from") ?? job.snapshots[index + 1]?.detail.tag
      if (!from) return fail(404, "snapshot_unknown", "there is no snapshot before this one")
      const changes = diff(readable(findSnapshot(c, from).snap).tree, readable(snap).tree)
      const offset = num(c, "offset", 0, 1e9)
      const count = (op: string) => changes.filter((x) => x.op === op).length
      return json(200, {
        from,
        to: snap.detail.tag,
        total: changes.length,
        added: count("+"),
        removed: count("-"),
        changed: count("~"),
        offset,
        changes: changes.slice(offset, offset + num(c, "limit", 200, 1000)),
      })
    },
  },
  {
    method: "POST",
    pattern: `${S}/{tag}/verify`,
    handle: (c) => {
      const { snap } = findSnapshot(c)
      const d = snap.detail
      const same = running(c.sync).find((t) => t.kind === "verify" && t.tenant === d.tenant && t.job === d.job && t.tag === d.tag)
      if (same) return json(202, { task: taskOut(same) })
      if (running(c.sync).length >= 4) return fail(429, "too_many_tasks", "4 restores and verifies already run: wait for one, or cancel it")
      return json(202, { task: startTask(c, snap, { kind: "verify" }, d) })
    },
  },
  {
    method: "POST",
    pattern: `${S}/{tag}/restore`,
    handle: async (c) => {
      const { snap } = findSnapshot(c)
      readable(snap)
      const req = await c.body<{ to?: string; path?: string }>()
      const path = req.path ?? ""
      const to = (req.to ?? "").replace(/^~(?=\/)/, home).replace(/\/+$/, "")
      if (!to.startsWith("/")) return fail(400, "destination_invalid", "the folder must be an absolute path, or start with ~/")
      if (to.startsWith(`${home}/ferrybox/`)) return fail(400, "destination_invalid", "the folder is inside ferrybox's workspace")
      if (to.includes("/missing/")) return fail(400, "destination_invalid", `there is no folder ${to.slice(0, to.lastIndexOf("/"))}`)
      if (c.sync.taken.includes(to)) return fail(409, "destination_exists", `${to} already exists: restore makes a new folder`)
      const picked = path ? snap.tree.filter((e) => e.path === path || e.path.startsWith(path + "/")) : snap.tree
      if (path) need(picked[0], "path_unknown", "no such file or folder in the snapshot")
      const of = (type: string) => picked.filter((e) => e.type === type).length
      const size = { files: of("file"), dirs: of("dir"), symlinks: of("symlink"), bytes: picked.reduce((n, e) => n + (e.size ?? 0), 0) }
      const asked = c.confirm(`restore:${snap.detail.manifest}:${path}:${to}`, `this restores into ${to}`, {
        snapshot: brief(snap.detail),
        to,
        ...(path && { path }),
        ...size,
      })
      if (asked) return asked
      if (running(c.sync).length >= 4) return fail(429, "too_many_tasks", "4 restores and verifies already run: wait for one, or cancel it")
      c.sync.taken.push(to)
      return json(202, { task: startTask(c, snap, { kind: "restore", to, ...(path && { path }) }, size) })
    },
  },
  { method: "GET", pattern: `${S}/{tag}/download`, handle: download },
  { method: "HEAD", pattern: `${S}/{tag}/download`, handle: download },
  { method: "GET", pattern: "/v1/sync/tasks", handle: (c) => json(200, { tasks: c.sync.tasks.map(taskOut) }) },
  {
    method: "GET",
    pattern: "/v1/sync/tasks/{id}",
    handle: (c) => json(200, { task: taskOut(need(c.sync.tasks.find((t) => t.id === c.p.id), "task_unknown", "no such task")) }),
  },
  { method: "GET", pattern: "/v1/sync/scrub", handle: (c) => json(200, scrubOut(c.sync)) },
  {
    method: "POST",
    pattern: "/v1/sync/scrub",
    handle: (c) => {
      const s = c.sync.scrub
      if (!s.running) {
        const run = { id: Number(s.last?.id ?? 0) + 1, started: iso(Date.now()), blobs: 0, bytes: 0, bad: 0 }
        s.running = run
        c.changed("sync.scrub")
        let n = 0
        const tick = setInterval(() => {
          Object.assign(run, { blobs: run.blobs + 190, bytes: run.bytes + 58_000_000, bad: s.bad.length })
          if (++n < 6) return
          clearInterval(tick)
          s.last = { ...run, finished: iso(Date.now()) }
          s.running = undefined
          c.changed("sync.scrub")
        }, 1000)
      }
      return json(202, scrubOut(c.sync))
    },
  },
]

export const syncRoutes: SyncRoute[] = [...table, ...pullRoutes, ...testRoutes, ...draftRoutes].map((r) => ({
  ...r,
  handle: async (c) => {
    try {
      return await r.handle(c)
    } catch (e) {
      if (e instanceof Response) return e
      throw e
    }
  },
}))
