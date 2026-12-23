/// <reference types="node" />
// The dashboard's client for backup requests, test restores and history
// against a real daemon, as pull-check.ts is for pulled backups.
// TestDashboardFeatures (cmd/ferrybox) starts the daemon and runs this: BASE
// is the management API plus /approve, the person at the terminal. DATA is a
// folder with shop.db (orders, 2 rows) and note.txt. The ssh config has
// up-1, which answers, and down-1, which does not.

import type { DraftState } from "../src/lib/drafts"
import type { HostsHistory, StorageHistory, Timeline, TunnelsHistory } from "../src/lib/history"
import type { Connection, Run } from "../src/lib/pulls"
import type { RestoreTest, TestSchedules } from "../src/lib/restore-tests"

const base = process.env.BASE!
const data = process.env.DATA!
const real = globalThis.fetch
globalThis.fetch = ((u: string, init?: RequestInit) => real(u.startsWith("/") ? base + u : u, init)) as typeof fetch

const { draftIs, draftKeys, draftOf, draftsApi, emptySetup, formOfDraft, hasProblems, setupProblems } = await import("../src/lib/drafts")
const { forecastText, historyKeys, uptime } = await import("../src/lib/history")
const { pullKeys } = await import("../src/lib/pulls")
const { oddTable, testKeys, testState, testsApi } = await import("../src/lib/restore-tests")
const { errorCode } = await import("../src/lib/sync")
const { request } = await import("../src/lib/api")

let failed = 0
const ok = (name: string, good: unknown, got?: unknown) => {
  if (good) return
  failed++
  console.log("FAIL", name, JSON.stringify(got))
}
const get = <T>(key: string) => request<T>("GET", key)
// until asks again until good, for at most 30 s.
const until = async <T>(name: string, ask: () => Promise<T>, good: (v: T) => unknown): Promise<T> => {
  for (const end = Date.now() + 30_000; ; await new Promise((r) => setTimeout(r, 50))) {
    const v = await ask()
    if (good(v)) return v
    if (Date.now() > end) {
      ok(name, false, v)
      return v
    }
  }
}
const answer = async (code: string, yes: boolean) => {
  const r = await fetch("/approve", { method: "POST", body: new URLSearchParams({ code, answer: yes ? "y" : "n" }) })
  return { ok: r.ok, text: await r.text() }
}

// ---- a backup is asked for

const form = { ...emptySetup(), host: "", runtime: "host" as const, app: "shop", sources: [{ kind: "folder" as const, name: "files", what: data }] }
ok("form", !hasProblems(setupProblems(form)), setupProblems(form))
const draft = async () => draftOf(form, (await get<{ connections: Connection[] }>(pullKeys.connections)).connections)

const no = await draftsApi.create(await draft())
ok("waiting", no.state === "waiting" && no.code && no.command?.endsWith(no.code) && draftIs(no, Date.now()) === "waiting", no)
ok("form again", formOfDraft(no.draft).app === "shop" && formOfDraft(no.draft).sources[0].what === data, no.draft)
ok("listed", (await get<{ drafts: DraftState[] }>(draftKeys.list)).drafts[0]?.id === no.id)
ok("said no", (await answer(no.code!, false)).ok && (await get<DraftState>(draftKeys.draft(no.id))).state === "refused")

const gone = await draftsApi.create(await draft())
await draftsApi.remove(gone.id)
const missing = await get(draftKeys.draft(gone.id)).then(
  () => "still there",
  (e) => errorCode(e)
)
ok("taken back", missing === "not_found", missing)
ok("its code is dead", !(await answer(gone.code!, true)).ok)
ok("nothing made", (await get<{ connections: Connection[] }>(pullKeys.connections)).connections.length === 0)

const yes = await draftsApi.create(await draft())
const said = await answer(yes.code!, true)
ok("said yes", said.ok && said.text.includes(data.split("/").at(-1)!), said)
ok("approved", (await get<DraftState>(draftKeys.draft(yes.id))).state === "approved")

// ---- it runs by itself, and is tested

const { runs } = await until("first run", () => get<{ runs: Run[] }>(pullKeys.runs()), (v) => v.runs[0] && v.runs[0].state !== "running")
ok("backed up", runs.length === 1 && runs[0].state === "done" && runs[0].tag, runs)

const ended = async (id: number) => (await until(`test ${id}`, () => get<{ test: RestoreTest }>(testKeys.test(id)), (v) => v.test.state !== "running")).test
const first = await ended((await testsApi.start("shop", "data")).test.id)
const orders = first.databases?.[0]?.tables.find((t) => t.name === "orders")
ok("test passed", testState(first).tone === "ok" && first.steps.every((s) => s.result === "ok" || s.result === "skipped"), first)
ok("rows counted", first.databases?.length === 1 && orders?.rows === 2 && !oddTable(first, first.databases[0].path, "orders"), first.databases)
await testsApi.setOften("shop", "week")
const plan = await get<TestSchedules>(testKeys.schedules)
ok("schedule", plan.apps.length === 1 && plan.apps[0].often === "week" && plan.apps[0].last?.id === first.id && !plan.running, plan)
ok("tests listed", (await get<{ tests: RestoreTest[] }>(testKeys.list({ tenant: "shop" }))).tests[0]?.id === first.id)

// ---- and ferrybox remembers

const line = await until("timeline", () => get<Timeline>(historyKeys.timeline({ object: "shop/data" })), (v) => v.events.some((e) => e.kind === "restore"))
const test = line.events.find((e) => e.kind === "restore")
ok("test in the timeline", test?.text === "Test restore passed" && test.result === "ok" && test.link === `/sync/tests/${first.id}`, line)
ok("backup in the timeline", line.events.some((e) => e.kind === "backup" && e.text === "Backed up" && e.link === `/sync/runs/${runs[0].id}`), line)
ok("no paths", !JSON.stringify(await get<Timeline>(historyKeys.timeline())).includes(data))
ok("no problems", (await get<Timeline>(historyKeys.timeline({ object: "shop/data", problems: true }))).events.length === 0)

const hosts = await until("hosts", () => get<HostsHistory>(historyKeys.hosts("24h")), (v) => v.hosts.length === 2 && v.hosts.every((h) => h.upPercent !== null))
const up = (name: string) => hosts.hosts.find((h) => h.host === name)
ok("host history", up("up-1")?.upPercent === 100 && up("down-1")?.upPercent === 0 && uptime(hosts) === 50, hosts.hosts.map((h) => [h.host, h.upPercent, h.latencyMs]))
const tunnels = await get<TunnelsHistory>(historyKeys.tunnels("24h"))
ok("no tunnels", tunnels.tunnels.length === 0 && Array.isArray(tunnels.buckets), tunnels)
const storage = await get<StorageHistory>(historyKeys.storage())
ok("storage", storage.now.bytes > 0 && storage.apps[0]?.app === "shop" && storage.apps[0].bytes === storage.now.bytes, storage)
ok("no forecast yet", storage.forecast.state === "unknown" && forecastText(storage.forecast).words, storage.forecast)

if (failed) {
  console.log(`${failed} failed`)
  process.exit(1)
}
