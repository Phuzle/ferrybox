/// <reference types="node" />
// The dashboard's client for pulled backups (src/lib/pulls.ts) against a
// real daemon, as sync-check.ts is for the rest of Sync.
// TestDashboardPulls (internal/sync/pull) starts the daemon and runs this:
// BASE is the management API. It has the apps ok, bad and held with one job
// each of the same name: a run of ok works, of bad cannot reach the server,
// of held goes on until it is cancelled.

import type { Connection, PullApp, Run, RunLog, Schedule } from "../src/lib/pulls"

const base = process.env.BASE!
const real = globalThis.fetch
globalThis.fetch = ((u: string, init?: RequestInit) => real(u.startsWith("/") ? base + u : u, init)) as typeof fetch

const { defaultLate, jobFlags, mergeRunLog, pullApi, pullKeys, runProblem } = await import("../src/lib/pulls")
const { errorCode } = await import("../src/lib/sync")
const { request } = await import("../src/lib/api")

let failed = 0
const ok = (name: string, good: unknown, got?: unknown) => {
  if (good) return
  failed++
  console.log("FAIL", name, JSON.stringify(got))
}
const refused = async (code: string, p: Promise<unknown>) => {
  const got = await p.then(
    () => "no error",
    (e) => errorCode(e) ?? String(e)
  )
  ok(code, got === code, got)
}
const get = <T>(key: string) => request<T>("GET", key)
const apps = async () => (await get<{ apps: PullApp[] }>(pullKeys.pulls)).apps
const jobOf = async (app: string) => (await apps()).find((a) => a.tenant === app)!.jobs[0]
const ended = async (id: number) => {
  let log: RunLog | undefined
  for (;;) {
    log = mergeRunLog(log, await pullApi.log(id, log?.lines.at(-1)?.id))
    if (log.run.state !== "running") return log
    await new Promise((r) => setTimeout(r, 20))
  }
}

const { connections } = await get<{ connections: Connection[] }>(pullKeys.connections)
ok("connections", connections.length === 3 && connections.every((c) => c.name && typeof c.host === "string" && c.created && c.apps === 1), connections)
const first = await apps()
ok("apps", first.map((a) => a.tenant).join() === "bad,held,ok" && first.every((a) => a.connection && a.host === "web-1" && a.runtime === "host"), first)
ok("never run", jobFlags(first[0].jobs[0]).join() === "never", first[0].jobs)
ok("no runs", (await get<{ runs: Run[] }>(pullKeys.runs())).runs.length === 0)

// A run that works, one that fails, and one that is cancelled.
const done = await ended((await pullApi.run("ok", "ok")).id)
ok("done", done.run.state === "done" && done.run.tag && done.run.ended && done.run.trigger === "manual" && !runProblem(done.run), done.run)
ok("log", done.lines.length > 0 && done.lines.every((l) => l.id > 0 && Date.parse(l.at) > 0 && typeof l.text === "string"), done.lines)
ok("whole log", (await pullApi.log(done.run.id)).lines.length === done.lines.length, done.lines)
ok("ok", jobFlags(await jobOf("ok")).join() === "ok", await jobOf("ok"))

const bad = await ended((await pullApi.run("bad", "bad")).id)
ok("failed", bad.run.state === "failed" && runProblem(bad.run) === "The server could not be reached" && bad.run.error, bad.run)
ok("failed flag", jobFlags(await jobOf("bad")).join() === "failed", await jobOf("bad"))

const held = await pullApi.run("held", "held")
ok("running", held.state === "running" && jobFlags(await jobOf("held")).join() === "running", held)
await refused("running", pullApi.run("held", "held"))
ok("cancelled", (await pullApi.cancel(held.id)).state === "cancelled")
await refused("not_found", pullApi.cancel(held.id))
await refused("not_found", pullApi.run("ok", "nope"))
await refused("not_found", pullApi.log(999))

const all = (await get<{ runs: Run[] }>(pullKeys.runs())).runs
ok("newest first", all.map((r) => r.id).join() === [held.id, bad.run.id, done.run.id].join(), all)
ok("one job's", (await get<{ runs: Run[] }>(pullKeys.runs({ app: "bad", job: "bad" }))).runs.length === 1)
ok("before", (await get<{ runs: Run[] }>(pullKeys.runs({ before: String(bad.run.id) }))).runs.map((r) => r.id).join() === String(done.run.id))

// Schedules, with the late alert the form says it has by itself.
const daily = await pullApi.setSchedule("ok", "ok", { kind: "daily", at: "03:00", alertAfter: 0 })
ok("daily", daily.state === "waiting" && daily.next && daily.alertAfterSeconds === defaultLate(daily) && !daily.late && !daily.failing, daily)
const hours = await pullApi.setSchedule("ok", "ok", { kind: "hours", hours: 72, alertAfter: 0 })
ok("hours", hours.hours === 72 && hours.alertAfterSeconds === defaultLate(hours), hours)
const weekly = await pullApi.setSchedule("ok", "ok", { kind: "weekly", at: "23:30", weekday: "sun", alertAfter: -1 })
ok("weekly", weekly.weekday === "sun" && weekly.alertAfterSeconds === 0, weekly)
await refused("bad_request", pullApi.setSchedule("ok", "ok", { kind: "hours", hours: 169, alertAfter: 0 }))
ok("paused", (await pullApi.pause("ok", "ok", true)).state === "paused" && jobFlags(await jobOf("ok")).join() === "paused")
ok("resumed", (await pullApi.pause("ok", "ok", false)).state === "waiting")
ok("listed", (await get<{ schedules: Schedule[] }>(pullKeys.schedules)).schedules.map((s) => s.tenant).join() === "ok")
await pullApi.removeSchedule("ok", "ok")
ok("removed", !(await jobOf("ok")).schedule)
await refused("not_found", pullApi.removeSchedule("ok", "ok"))

console.log(failed ? `${failed} failed` : "all passed")
process.exit(failed ? 1 : 0)
