import { expect, test } from "bun:test"

import { busy } from "../dev/fixtures/busy"
import { changeInvalidations } from "../src/lib/query-events"
import { beforeText, firstTest, lastTest, oddTable, rowsText, testsSummary, testState, type RestoreTest, type TestApp } from "../src/lib/restore-tests"

const t = (id: number, state: string, result = ""): RestoreTest => ({ id, tenant: "photos", job: `j${id}`, tag: "t", trigger: "manual", state, result, summary: "", started: "2026-12-23T18:00:00Z", files: 0, bytes: 0, step: 5, steps: [], parts: [], odd: [], problems: [], error: "", code: "", progress: null })

test("only a full pass says Passed", () => {
  const words = (state: string, result = "") => testState(t(1, state, result))
  expect(words("done", "passed")).toEqual({ tone: "ok", words: "Passed" })
  for (const r of ["partial", "odd", "failed", "not_tested", "", "new_one"]) expect(words("done", r).words).not.toContain("Passed")
  expect(words("done", "failed").tone).toBe("bad")
  expect(words("done", "not_tested").tone).toBe("idle")
  // It could not be carried out: that is not a bad backup.
  expect(words("error").tone).toBe("warn")
  expect(words("interrupted").tone).toBe("idle")
})

test("a good job does not hide a bad one", () => {
  const app = (...jobs: (RestoreTest | null)[]): TestApp => ({ tenant: "photos", often: "off", next: "", due: false, last: null, jobs: jobs.map((last, i) => ({ job: `j${i}`, newest: "t", last })) })
  expect(lastTest(app(t(9, "done", "passed"), t(3, "done", "failed"), null))?.id).toBe(3)
  expect(lastTest(app(t(3, "done", "passed"), t(9, "done", "passed")))?.id).toBe(9)
  expect(lastTest(app(t(9, "done", "passed"), t(3, "done", "not_tested")))?.id).toBe(3)
  expect(lastTest(app(null))).toBe(undefined)
})

test("a count that is not known is never 0", () => {
  expect(rowsText(null)).toBe("Not counted")
  expect(rowsText(0)).toBe("0")
  expect(rowsText(48210)).toBe("48,210")
})

test("a first test has nothing to compare with, which is not a table that was not counted", () => {
  const x = (rows: number | null, before: number | null) => ({ name: "t", rows, before })
  expect(firstTest({ path: "a.db", beforeAt: "", tables: [x(12, null), x(null, null)] })).toBe(true)
  expect(firstTest({ path: "a.db", tables: [x(12, null)] })).toBe(true)
  expect(firstTest({ path: "a.db", beforeAt: "2026-12-22T18:00:41Z", tables: [x(12, null)] })).toBe(false)
  expect(firstTest({ path: "a.db", beforeAt: "", tables: [x(12, 0)] })).toBe(false)
  expect(firstTest({ path: "a.db", beforeAt: "", tables: [x(12, null)] }, [{ code: "table_gone", database: "a.db", table: "old", beforeAt: "2026-12-22T18:00:41Z", text: "old is gone" }])).toBe(false)
  expect(beforeText(x(12, null))).toBe("No earlier count")
  expect(beforeText(x(null, null))).toBe("Not counted")
  expect(beforeText(x(12, 0))).toBe("0")
})

test("the example marks the emptied table and asks again on a change", () => {
  const odd = busy(Date.parse("2026-12-23T12:00:00Z")).sync!.tests!.tests.find((x) => x.result === "odd")!
  expect(oddTable(odd, "library/albums.sqlite", "shares")).toBe(true)
  expect(oddTable(odd, "library/albums.sqlite", "photos")).toBe(false)
  expect(changeInvalidations({ kind: "sync.tests" })).toContain("/v1/sync/test-schedules")
})

test("no problem was found only where something was tested", () => {
  expect(testsSummary([]).tone).toBe("idle")
  expect(testsSummary([t(1, "done", "not_tested"), t(2, "cancelled"), t(3, "interrupted")])).toEqual({ tone: "idle", words: "Nothing tested yet" })
  expect(testsSummary([t(1, "done", "not_tested"), t(2, "done", "passed")])).toEqual({ tone: "ok", words: "No test found a problem" })
  expect(testsSummary([t(1, "error"), t(2, "done", "passed")])).toEqual({ tone: "warn", words: "Look at 1 app" })
  expect(testsSummary([t(1, "error"), t(2, "done", "failed")])).toEqual({ tone: "bad", words: "1 app failed" })
})
