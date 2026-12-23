// The mock's routes for backups pulled from servers (internal/sync/pull):
// what the dashboard may call over HTTP. Changing what is pulled is on the
// daemon's socket only, so those routes are not here (404, as there).

import type { ActivityItem } from "../src/lib/activity"
import { lateProblem, defaultLate, timingProblem, type PullApp, type PullJob, type Schedule, type Timing } from "../src/lib/pulls"
import { run as newRun, schedule, type MockPull, type MockRun, type MockSync } from "./fixtures/sync-data"
import { hour, iso } from "./fixtures/types"
import { fail, json, need, num, type SyncCtx, type SyncRoute } from "./sync-route"

const out = (r: MockRun) => {
  // eslint-disable-next-line @typescript-eslint/no-unused-vars
  const { lines, live, ...run } = r
  return run
}

const lastRun = (p: MockPull, tenant: string, job: string) => p.runs.find((r) => r.tenant === tenant && r.job === job)

function scheduleOut(p: MockPull, s: Schedule): Schedule {
  return lastRun(p, s.tenant, s.job)?.state === "running" ? { ...s, state: "running" } : s
}

const appsOut = (p: MockPull): PullApp[] =>
  p.apps.map((a) => ({
    ...a,
    host: p.connections.find((c) => c.name === a.connection)?.host ?? "",
    jobs: a.jobs.map((j): PullJob => {
      const r = lastRun(p, a.tenant, j.job)
      const s = p.schedules.find((x) => x.tenant === a.tenant && x.job === j.job)
      return { ...j, ...(r && { lastRun: out(r) }), ...(s && { schedule: scheduleOut(p, s) }) }
    }),
  }))

const say = (r: MockRun, text: string) => {
  r.lines.push({ id: (r.lines.at(-1)?.id ?? r.id * 1000) + 1, at: iso(Date.now()), text })
  if (r.lines.length > 500) r.lines.shift()
}

export function cancelRun(_: MockSync, r: MockRun) {
  if (r.state !== "running") return
  Object.assign(r, { state: "cancelled", ended: iso(Date.now()), error: "cancelled", live: false, waiting: undefined })
  say(r, "cancelled")
}

const moving = new Set<MockRun>()

// move writes to a running run once a second; one that is not live ends
// after a few.
function move(s: MockSync, r: MockRun, changed: (kind: string) => void) {
  if (moving.has(r)) return
  moving.add(r)
  let n = 0
  const tick = setInterval(() => {
    if (r.state === "running") {
      n++
      Object.assign(r, { files: r.files + 37, bytes: r.bytes + 11_400_000, stored: r.stored + 2_300_000 })
      say(r, r.live ? `sent uploads/photo-${String(r.lines.length).padStart(4, "0")}.jpg` : (["using node v22.11.0 of the app", "uploads: 1,281 files, 341 MB", "sending 212 new blobs"][n - 1] ?? "sending"))
      if (!r.live && n >= 6) {
        const done = newRun(r.id, r.tenant, r.job, Date.now())
        Object.assign(r, { state: "done", ended: iso(Date.now()), tag: done.tag, files: 1_284, bytes: 402_000_000 })
        say(r, `done: snapshot ${r.tag}, ${r.files} files, ${r.bytes} bytes, ${r.stored} bytes stored`)
        const p = s.pull.schedules.find((x) => x.tenant === r.tenant && x.job === r.job)
        if (p) Object.assign(p, { lastGood: r.ended, late: false, lateSince: undefined, failing: false, failingSince: undefined, retryAt: undefined, attempt: undefined, state: p.paused ? "paused" : p.next ? "waiting" : p.state })
      }
    }
    changed("sync.runs")
    if (r.state === "running") return
    clearInterval(tick)
    moving.delete(r)
    changed("sync.schedules")
  }, 1000)
}

export function startRun(s: MockSync, tenant: string, job: string, changed: (kind: string) => void): MockRun {
  const id = Math.max(0, ...s.pull.runs.map((r) => r.id)) + 1
  const app = s.pull.apps.find((a) => a.tenant === tenant)
  const host = s.pull.connections.find((c) => c.name === app?.connection)?.host || "this machine"
  const r = newRun(id, tenant, job, Date.now(), { state: "running", trigger: "manual", lines: [{ id: id * 1000, at: iso(Date.now()), text: `starting on ${host} (${[app?.runtime, app?.target].filter(Boolean).join(" ")})` }] })
  s.pull.runs.unshift(r)
  move(s, r, changed)
  changed("sync.runs")
  return r
}

export function pullActivity(s: MockSync): ActivityItem[] {
  return s.pull.runs.slice(0, 20).map((r) => ({
    id: `sync-pull:${r.id}`,
    kind: "sync-pull",
    ref: `${r.tenant}/${r.job}`,
    title: `Back up ${r.tenant}/${r.job}`,
    detail:
      r.state === "running"
        ? r.waiting
          ? "Waiting for your answer: ferrybox prompts"
          : `${r.stored >> 20} MiB stored`
        : r.state === "done"
          ? `Snapshot ${r.tag}: ${r.files} files${r.mode === "stream" ? ", sent in full" : ""}`
          : r.state === "cancelled"
            ? "Cancelled"
            : r.error,
    state: r.state === "running" ? (r.waiting ? "waiting" : "running") : r.state === "done" ? "done" : r.state === "cancelled" ? "stopped" : "failed",
    started: r.started,
    updated: r.ended ?? r.started,
    actions: r.state === "running" ? ["cancel"] : r.state === "done" ? [] : ["retry"],
  }))
}

export type PullChange = Partial<Pick<MockPull, "connections" | "apps">> & { job?: { tenant: string } & MockPull["apps"][number]["jobs"][number] }

// pullCLI makes a change the CLI would make.
export function pullCLI(s: MockSync, c: PullChange) {
  const now = iso(Date.now())
  s.pull.connections.push(...(c.connections ?? []))
  for (const a of c.apps ?? []) {
    s.pull.apps = [...s.pull.apps.filter((x) => x.tenant !== a.tenant), a]
    if (!s.apps.some((x) => x.name === a.tenant)) s.apps.push({ name: a.tenant, created: now, disabled: false, createJobs: true })
  }
  if (c.job) {
    const { tenant, ...j } = c.job
    const app = s.pull.apps.find((a) => a.tenant === tenant)
    if (app) app.jobs = [...app.jobs.filter((x) => x.job !== j.job), j]
  }
}

const findRun = (c: SyncCtx) => need(c.sync.pull.runs.find((r) => String(r.id) === c.p.id), "not_found", `run ${c.p.id}: not found`)

function wake(c: SyncCtx) {
  for (const r of c.sync.pull.runs) if (r.live && r.state === "running") move(c.sync, r, c.changed)
}

const hasPull = (c: SyncCtx) => c.sync.pull.apps.some((a) => a.tenant === c.p.tenant && a.jobs.some((j) => j.job === c.p.job))

function setPaused(c: SyncCtx, paused: boolean): Response {
  const s = need(c.sync.pull.schedules.find((x) => x.tenant === c.p.tenant && x.job === c.p.job), "not_found", `schedule of ${c.p.tenant}/${c.p.job}: not found`)
  Object.assign(s, { paused, late: false, failing: false, retryAt: undefined, attempt: undefined, state: paused ? "paused" : s.kind === "none" ? "none" : "waiting", next: paused || s.kind === "none" ? undefined : iso(Date.now() + 9 * hour) })
  c.changed("sync.schedules")
  return json(200, scheduleOut(c.sync.pull, s))
}

const T = "/v1/sync/schedules/{tenant}/{job}"

export const pullRoutes: SyncRoute[] = [
  {
    method: "GET",
    pattern: "/v1/sync/connections",
    handle: ({ sync: { pull: p } }) => json(200, { connections: p.connections.map((x) => ({ ...x, apps: p.apps.filter((a) => a.connection === x.name).length })) }),
  },
  {
    method: "GET",
    pattern: "/v1/sync/pulls",
    handle: (c) => {
      wake(c)
      return json(200, { apps: appsOut(c.sync.pull) })
    },
  },
  {
    method: "POST",
    pattern: "/v1/sync/pulls/{tenant}/jobs/{job}/run",
    handle: (c) => {
      if (!hasPull(c)) return fail(404, "not_found", `pull job ${c.p.tenant}/${c.p.job}: not found`)
      if (c.sync.apps.find((a) => a.name === c.p.tenant)?.disabled) return fail(400, "bad_request", `app ${c.p.tenant} is disabled`)
      if (lastRun(c.sync.pull, c.p.tenant, c.p.job)?.state === "running") return fail(409, "running", "a backup of this job is running already")
      return json(202, out(startRun(c.sync, c.p.tenant, c.p.job, c.changed)))
    },
  },
  {
    method: "GET",
    pattern: "/v1/sync/runs",
    handle: (c) => {
      wake(c)
      const q = c.url.searchParams
      const before = num(c, "before", 0, 2 ** 52)
      const list = c.sync.pull.runs.filter((r) => (!q.get("tenant") || r.tenant === q.get("tenant")) && (!q.get("job") || r.job === q.get("job")) && (!before || r.id < before))
      return json(200, { runs: list.slice(0, num(c, "limit", 50, 500)).map(out) })
    },
  },
  { method: "GET", pattern: "/v1/sync/runs/{id}", handle: (c) => json(200, out(findRun(c))) },
  {
    method: "GET",
    pattern: "/v1/sync/runs/{id}/log",
    handle: (c) => {
      wake(c)
      const r = findRun(c)
      const since = num(c, "since", 0, 2 ** 52)
      return json(200, { run: out(r), lines: r.lines.filter((l) => l.id > since) })
    },
  },
  {
    method: "POST",
    pattern: "/v1/sync/runs/{id}/cancel",
    handle: (c) => {
      const r = findRun(c)
      if (r.state !== "running") return fail(404, "not_found", `no backup with id ${r.id} is running: not found`)
      cancelRun(c.sync, r)
      c.changed("sync.runs")
      return json(200, out(r))
    },
  },
  { method: "GET", pattern: "/v1/sync/schedules", handle: ({ sync: { pull: p } }) => json(200, { schedules: p.schedules.map((s) => scheduleOut(p, s)) }) },
  {
    method: "PUT",
    pattern: T,
    handle: async (c) => {
      const t = await c.body<Timing>()
      const pushed = c.sync.jobs.some((j) => j.tenant === c.p.tenant && j.name === c.p.job)
      if (!hasPull(c) && !pushed) return fail(404, "not_found", `job ${c.p.tenant}/${c.p.job}: not found`)
      const wrong = timingProblem(t) ?? lateProblem(t) ?? (t.kind === "none" && t.alertAfter <= 0 ? "without a schedule, say after how long the job is late" : undefined)
      if (wrong) return fail(400, "bad_request", wrong)
      if (!hasPull(c) && t.kind !== "none") return fail(400, "bad_request", `${c.p.tenant}/${c.p.job} is sent by its app, so ferrybox cannot start it`)
      const p = c.sync.pull
      const old = p.schedules.find((x) => x.tenant === c.p.tenant && x.job === c.p.job)
      const next: Schedule = {
        ...schedule(c.p.tenant, c.p.job, { at: undefined }),
        ...t,
        paused: old?.paused ?? false,
        state: old?.paused ? "paused" : t.kind === "none" ? "none" : "waiting",
        alertAfterSeconds: t.alertAfter > 0 ? t.alertAfter : t.alertAfter < 0 ? 0 : defaultLate(t),
        lastGood: old?.lastGood,
        ...(t.kind !== "none" && !old?.paused && { next: iso(Date.now() + 5 * hour) }),
      }
      p.schedules = [...p.schedules.filter((x) => x !== old), next]
      c.changed("sync.schedules")
      return json(200, scheduleOut(p, next))
    },
  },
  {
    method: "DELETE",
    pattern: T,
    handle: (c) => {
      const p = c.sync.pull
      const s = need(p.schedules.find((x) => x.tenant === c.p.tenant && x.job === c.p.job), "not_found", `schedule of ${c.p.tenant}/${c.p.job}: not found`)
      p.schedules = p.schedules.filter((x) => x !== s)
      c.changed("sync.schedules")
      return json(200, {})
    },
  },
  { method: "POST", pattern: `${T}/pause`, handle: (c) => setPaused(c, true) },
  { method: "POST", pattern: `${T}/resume`, handle: (c) => setPaused(c, false) },
]
