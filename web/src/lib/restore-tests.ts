// Test restores (T-99): ferrybox restores a backup into a private folder,
// opens what it can and keeps the result. Types, calls and words.

import { request } from "@/lib/api"
import { plural } from "@/lib/format"
import { buildPath, withSearch } from "@/lib/paths"
import type { Tone } from "@/lib/tone"

export type TestStep = { id: string; title: string; result: string; detail: string }
export type OddThing = { code: string; database?: string; table?: string; before?: number | null; beforeAt?: string; text: string }
export type TestTable = { name: string; rows: number | null; before: number | null; note?: string }
export type TestDatabase = { path: string; source: string; bytes: number; result: string; check: string; detail: string; tableCount: number; rows: number; beforeAt?: string; tables: TestTable[] }
export type RestoreTest = {
  id: number
  tenant: string
  job: string
  tag: string
  trigger: string
  state: string
  result: string
  summary: string
  started: string
  ended?: string
  files: number
  bytes: number
  step: number
  steps: TestStep[]
  parts: { source: string; kind: string; result: string; detail: string }[]
  odd: OddThing[]
  problems: { path: string; text: string }[]
  // Left out in lists.
  databases?: TestDatabase[]
  error: string
  code: string
  progress: { doneBytes: number; totalBytes: number; waiting: boolean } | null
}
export type Often = "off" | "each" | "week" | "month"
export type TestApp = { tenant: string; often: Often; next: string; due: boolean; last: RestoreTest | null; jobs: { job: string; newest: string; last: RestoreTest | null }[] }
export type TestSchedules = { apps: TestApp[]; running: RestoreTest | null }

export const oftens: { id: Often; name: string }[] = [
  { id: "off", name: "Never" },
  { id: "each", name: "After each backup" },
  { id: "week", name: "Every week" },
  { id: "month", name: "Every month" },
]

const base = "/v1/sync/tests"
export const testKeys = {
  list: (q: { tenant?: string; job?: string; limit?: number; before?: string } = {}) => withSearch(base, { ...q, limit: q.limit ? String(q.limit) : undefined }),
  test: (id: string | number) => `${base}/${encodeURIComponent(id)}`,
  schedules: "/v1/sync/test-schedules",
}
export const testData = [base, testKeys.schedules, "/v1/activity"]

export const testsApi = {
  start: (tenant: string, job: string, tag = "") => request<{ test: RestoreTest }>("POST", base, { tenant, job, tag }),
  cancel: (id: number) => request<{ test: RestoreTest }>("POST", `${testKeys.test(id)}/cancel`),
  setOften: (tenant: string, often: Often) => request<TestApp>("PUT", `${testKeys.schedules}/${encodeURIComponent(tenant)}`, { often }),
}

export const testsPath = "/sync/tests"
export const testPath = (id: number | string) => buildPath("/sync/tests/:id", { id: String(id) })

export const testName = (t: Pick<RestoreTest, "tenant" | "job">) => `${t.tenant}/${t.job}`

const results: Record<string, { tone: Tone; words: string }> = {
  passed: { tone: "ok", words: "Passed" },
  // Never plain "Passed": a part of it was not opened.
  partial: { tone: "ok", words: "Partly tested" },
  odd: { tone: "warn", words: "Look at it" },
  failed: { tone: "bad", words: "Failed" },
  not_tested: { tone: "idle", words: "Not tested" },
}
const states: Record<string, { tone: Tone; words: string }> = {
  running: { tone: "ok", words: "Testing" },
  cancelled: { tone: "idle", words: "Cancelled" },
  interrupted: { tone: "idle", words: "Interrupted" },
  // It says nothing about the backup.
  error: { tone: "warn", words: "Could not test" },
}
export const resultState = (result: string) => results[result] ?? { tone: "idle" as Tone, words: "Not known" }
export const testState = (t: Pick<RestoreTest, "state" | "result">) => (t.state === "done" ? resultState(t.result) : (states[t.state] ?? resultState("")))

// lastTest is the test to show for an app: the worst of its jobs' last
// ones, so a good job does not hide a bad one, or one not tested.
const ranks: Tone[] = ["bad", "warn", "idle", "ok"]
const rank = (t: RestoreTest) => ranks.indexOf(testState(t).tone)
export function lastTest(a: TestApp): RestoreTest | undefined {
  const all = a.jobs.flatMap((j) => j.last ?? [])
  return all.sort((x, y) => rank(x) - rank(y) || y.id - x.id)[0] ?? a.last ?? undefined
}

// testsSummary is how the apps' last tests came out. Only a test that opened
// something says that nothing was found.
export function testsSummary(lasts: RestoreTest[]): { tone: Tone; words: string } {
  const count = (tone: Tone) => lasts.filter((t) => testState(t).tone === tone).length
  if (count("bad")) return { tone: "bad", words: `${plural(count("bad"), "app")} failed` }
  if (count("warn")) return { tone: "warn", words: `Look at ${plural(count("warn"), "app")}` }
  return count("ok") ? { tone: "ok", words: "No test found a problem" } : { tone: "idle", words: "Nothing tested yet" }
}

// oddTable: the test says this table is not as it should be.
export const oddTable = (t: Pick<RestoreTest, "odd">, database: string, table: string) => t.odd.some((o) => o.database === database && o.table === table)

// stepState is a step's word; "" has not begun, and in a test that ended
// never did.
export function stepState(result: string, running = true): { tone: Tone; words: string; spin?: boolean } {
  switch (result) {
    case "ok":
      return { tone: "ok", words: "Done" }
    case "odd":
      return { tone: "warn", words: "Look at it" }
    case "failed":
      return { tone: "bad", words: "Failed" }
    case "skipped":
      return { tone: "idle", words: "Skipped" }
    case "running":
      return { tone: "ok", words: "Running", spin: true }
  }
  return { tone: "idle", words: running ? "Waiting" : "Not done" }
}

export const rowsText = (n: number | null | undefined): string => (n === null || n === undefined ? "Not counted" : n.toLocaleString("en-US"))

// firstTest: no test before this one counted a table of the database (a table
// that is gone was counted, too).
export const firstTest = (d: Pick<TestDatabase, "path" | "beforeAt" | "tables">, odd: OddThing[] = []): boolean =>
  !d.beforeAt && !odd.some((o) => o.database === d.path && o.beforeAt) && d.tables.every((x) => x.before === null)
// beforeText is a table's rows in the test before.
export const beforeText = (x: Pick<TestTable, "rows" | "before">): string => (x.before === null && x.rows !== null ? "No earlier count" : rowsText(x.before))
