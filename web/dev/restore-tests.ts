// The mock's test restores (T-99's contract). A test started here takes
// about eight seconds and passes; tests: null on MockSync is a daemon that
// has no such routes yet.

import type { ActivityItem } from "../src/lib/activity"
import type { Often, RestoreTest, TestApp, TestDatabase, TestSchedules } from "../src/lib/restore-tests"
import type { MockSnapshot, MockSync } from "./fixtures/sync-data"
import { iso } from "./fixtures/types"
import { fail, json, need, num, type SyncCtx, type SyncRoute } from "./sync-route"

export type MockTests = { tests: RestoreTest[]; often: Record<string, Often> }

const titles = [
  ["restore", "Restore to a private folder"],
  ["files", "Check the files"],
  ["databases", "Open the databases"],
  ["dumps", "Check the dumps' bytes"],
  ["delete", "Delete the copy"],
] as const
export const waiting = () => titles.map(([id, title]) => ({ id, title, result: "", detail: "" }))
const size = (n: number) => (n >= 1e9 ? `${(n / 1e9).toFixed(1)} GB` : `${Math.round(n / 1e6)} MB`)
const n0 = (n: number) => n.toLocaleString("en-US")

export const newTest = (id: number, snap: MockSnapshot, started: number, trigger: string): RestoreTest => {
  const d = snap.detail
  return { id, tenant: d.tenant, job: d.job, tag: d.tag, trigger, state: "running", result: "", summary: "", started: iso(started), files: d.files, bytes: d.bytes, step: 1, steps: waiting(), parts: [], odd: [], problems: [], databases: [], error: "", code: "", progress: { doneBytes: 0, totalBytes: d.bytes, waiting: false } }
}

// ended fills in a finished test; kinds are the parts' kinds by name.
export function ended(t: RestoreTest, snap: MockSnapshot, at: number, databases: TestDatabase[] = [], more: Partial<RestoreTest> = {}): RestoreTest {
  const sources = snap.detail.sources
  const dump = (kind: string) => kind !== "folder" && kind !== "sqlite"
  const parts = sources.map((s) => ({ source: s.name, kind: s.kind, result: dump(s.kind) ? "not_tested" : databases.some((d) => d.source === s.name && d.result === "odd") ? "odd" : "passed", detail: dump(s.kind) ? "Not tested, only checked that the bytes are intact" : "All its files are complete" }))
  const dumps = parts.filter((p) => p.result === "not_tested").length
  const odd = databases.some((d) => d.result === "odd")
  const result = odd ? "odd" : dumps === 0 ? "passed" : dumps === parts.length ? "not_tested" : "partial"
  const tables = databases.reduce((n, d) => n + d.tableCount, 0)
  const rows = databases.reduce((n, d) => n + d.rows, 0)
  const step = (id: string, res: string, detail: string) => ({ id, title: titles.find((x) => x[0] === id)![1], result: res, detail })
  return {
    ...t,
    state: "done",
    result,
    ended: iso(at),
    step: 5,
    progress: null,
    databases,
    parts,
    summary: result === "not_tested" ? "Dumps only: the bytes are intact" : databases.length ? `${n0(t.files)} files, ${tables} tables, ${n0(rows)} rows` : `All ${n0(t.files)} files are complete`,
    steps: [
      step("restore", "ok", `${n0(t.files)} files, ${size(t.bytes)}`),
      step("files", "ok", `All ${n0(t.files)} files are complete`),
      databases.length ? step("databases", odd ? "odd" : "ok", `${databases.length} database, ${tables} tables`) : step("databases", "skipped", "There are none"),
      dumps ? step("dumps", "ok", `${dumps} intact, not loaded`) : step("dumps", "skipped", "There are none"),
      step("delete", "ok", ""),
    ],
    ...more,
  }
}

const inList = (t: RestoreTest): RestoreTest => {
  // eslint-disable-next-line @typescript-eslint/no-unused-vars
  const { databases, ...rest } = t
  return rest
}
const lastOf = (m: MockTests, tenant: string, job?: string) => {
  const t = m.tests.find((x) => x.tenant === tenant && (!job || x.job === job) && x.state !== "running")
  return t ? inList(t) : null
}
const DAY = 86_400_000
function appTests(s: MockSync, m: MockTests, tenant: string): TestApp {
  const often = m.often[tenant] ?? "off"
  const last = lastOf(m, tenant)
  const every = often === "week" ? 7 * DAY : often === "month" ? 30 * DAY : 0
  return {
    tenant,
    often,
    next: every ? iso(Math.max(Date.now(), last ? Date.parse(last.started) + every : 0)) : "",
    due: false,
    last,
    jobs: s.jobs.filter((j) => j.tenant === tenant && j.snapshots.length > 0).map((j) => ({ job: j.name, newest: j.snapshots[0].detail.tag, last: lastOf(m, tenant, j.name) })),
  }
}

const testsOf = (s: MockSync): MockTests => {
  if (s.tests === null) throw json(404, { error: "404 page not found" })
  return (s.tests ??= { tests: [], often: {} })
}
const running = (m: MockTests) => m.tests.find((t) => t.state === "running")

function start(c: SyncCtx, tenant: string, wanted: string, tag: string, trigger = "manual"): RestoreTest {
  const m = testsOf(c.sync)
  const jobs = c.sync.jobs.filter((j) => j.tenant === tenant && j.snapshots.length > 0)
  if (!wanted && jobs.length > 1) throw fail(400, "bad_request", "say which job to test")
  const job = need(wanted ? jobs.find((j) => j.name === wanted) : jobs[0], "not_found", `${tenant} has no backup to test yet`)
  const snap = need(tag ? job.snapshots.find((x) => x.detail.tag === tag) : job.snapshots[0], "not_found", "that backup is gone")
  const now = running(m)
  if (now) throw json(409, { error: `a test of ${now.tenant}/${now.job} is running: one at a time`, code: "test_running", running: Date.now() - Date.parse(now.started) < 1000 ? null : inList(now) })
  if (snap.unreadable) throw fail(422, "snapshot_damaged", "the backup's file list cannot be read")
  const before = m.tests.find((t) => t.tenant === tenant && t.job === job.name && t.databases?.length)
  const t = newTest((m.tests[0]?.id ?? 0) + 1, snap, Date.now(), trigger)
  t.steps[0].result = "running"
  m.tests.unshift(t)
  c.changed("sync.tests")
  let i = 0
  const tick = setInterval(() => {
    if (t.state !== "running") return clearInterval(tick)
    i++
    if (i < 8) {
      const at = i < 4 ? 0 : i - 3
      t.progress!.doneBytes = Math.min(t.bytes, Math.round((t.bytes * i) / 4))
      t.step = at + 1
      t.steps.forEach((x, k) => (x.result = k < at ? "ok" : k === at ? "running" : ""))
    } else {
      clearInterval(tick)
      const good = before?.databases?.map((d) => ({ ...d, result: "passed", tables: d.tables.map((x) => ({ ...x, rows: x.rows ? x.rows : x.before, before: x.before ?? x.rows })) }))
      Object.assign(t, ended(t, snap, Date.now(), good))
    }
    c.changed("sync.tests")
  }, 1000)
  return t
}

const body = async <T,>(c: SyncCtx) => (await c.body<T>()) ?? ({} as T)

function cancel(t: RestoreTest) {
  Object.assign(t, { state: "cancelled", ended: iso(Date.now()), progress: null, summary: "Cancelled" })
  t.steps.forEach((s) => s.result === "running" && (s.result = "skipped"))
}

export const testRoutes: SyncRoute[] = [
  {
    method: "GET",
    pattern: "/v1/sync/tests",
    handle: (c) => {
      const q = c.url.searchParams
      const [limit, before] = [num(c, "limit", 50, 200), num(c, "before", 0, 1e9)]
      const all = testsOf(c.sync).tests.filter((t) => (!q.get("tenant") || t.tenant === q.get("tenant")) && (!q.get("job") || t.job === q.get("job")) && (!before || t.id < before))
      const page = all.slice(0, limit)
      return json(200, { tests: page.map(inList), next: all.length > limit ? page[page.length - 1].id : 0 })
    },
  },
  { method: "GET", pattern: "/v1/sync/tests/{id}", handle: (c) => json(200, { test: need(testsOf(c.sync).tests.find((t) => String(t.id) === c.p.id), "not_found", "no such test") }) },
  {
    method: "POST",
    pattern: "/v1/sync/tests",
    handle: async (c) => {
      const b = await body<{ tenant: string; job: string; tag: string }>(c)
      return json(202, { test: start(c, b.tenant, b.job, b.tag) })
    },
  },
  {
    method: "POST",
    pattern: "/v1/sync/tests/{id}/cancel",
    handle: (c) => {
      const t = need(testsOf(c.sync).tests.find((x) => String(x.id) === c.p.id), "not_found", "no such test")
      if (t.state !== "running") return fail(409, "not_running", "this test has ended")
      cancel(t)
      c.changed("sync.tests")
      return json(200, { test: t })
    },
  },
  {
    method: "GET",
    pattern: "/v1/sync/test-schedules",
    handle: (c) => {
      const m = testsOf(c.sync)
      const now = running(m)
      return json(200, { apps: c.sync.apps.map((a) => appTests(c.sync, m, a.name)).sort((a, b) => a.tenant.localeCompare(b.tenant)), running: now ? inList(now) : null } satisfies TestSchedules)
    },
  },
  {
    method: "PUT",
    pattern: "/v1/sync/test-schedules/{tenant}",
    handle: async (c) => {
      const m = testsOf(c.sync)
      const app = need(c.sync.apps.find((a) => a.name === c.p.tenant), "not_found", "no such app")
      const { often } = await body<{ often: Often }>(c)
      if (!["off", "each", "week", "month"].includes(often)) return fail(400, "bad_request", "often: want off, each, week or month")
      m.often[app.name] = often
      const out = appTests(c.sync, m, app.name)
      if (often !== "off" && !out.last && out.jobs.length && !running(m)) start(c, app.name, out.jobs[0].job, "", "schedule")
      c.changed("sync.tests")
      return json(200, out)
    },
  },
]

export const testActivity = (s: MockSync): ActivityItem[] =>
  (s.tests?.tests ?? []).slice(0, 5).map((t) => ({
    id: `sync-test:${t.id}`,
    kind: "sync-test",
    ref: String(t.id),
    title: `Test restore ${t.tenant}/${t.job}`,
    detail: t.state === "running" ? `Step ${t.step} of 5` : t.summary || t.error,
    state: t.state === "running" ? "running" : t.state === "done" ? (t.result === "failed" ? "failed" : "done") : t.state === "error" ? "failed" : "stopped",
    started: t.started,
    updated: t.ended ?? t.started,
    link: `/sync/tests/${t.id}`,
    actions: t.state === "running" ? ["cancel"] : [],
  }))

export function cancelTest(s: MockSync, id: string) {
  const t = s.tests?.tests.find((x) => String(x.id) === id)
  if (t?.state === "running") cancel(t)
}
