import { describe, expect, test } from "bun:test"

import { backupBefore, byDay, day, draftProblems, draftSummary, exampleBackups, exampleEvents, exampleStorage, filterEvents, fold, forecast, hasProblems, hour, minute, spanWords, type Draft, type TimelineEvent } from "../src/mockup/proposed/model"

const now = new Date(2026, 11, 23, 12).getTime()
const line = (n: number, perDay: number) => Array.from({ length: n }, (_, i) => ({ at: now + i * day, bytes: 1e9 + i * perDay }))

describe("storage", () => {
  test("a week of points is needed, and growth", () => {
    expect(forecast(line(6, 1e9), 10e9).state).toBe("unknown")
    expect(forecast(line(30, 0), 10e9).state).toBe("steady")
    expect(forecast(line(30, -1e9), 10e9).state).toBe("steady")
    const f = forecast(line(40, 1e9), 10e9)
    expect(f.state === "full" && Math.round(f.days)).toBe(10)
  })
  test("the total is the apps' sum", () => {
    const s = exampleStorage(now)
    expect(s.total[s.total.length - 1].bytes).toBe(s.apps.reduce((n, a) => n + a.bytes, 0))
  })
  test("spans in words", () => {
    expect([0.2, 1, 10, 30, 213, 900].map(spanWords)).toEqual(["less than a day", "about 1 day", "about 10 days", "about 4 weeks", "about 7 months", "more than 2 years"])
  })
})

describe("timeline", () => {
  const drop = (id: string, ago: number, object = "a"): TimelineEvent => ({ id, at: now - ago, kind: "tunnel", result: "failed", object, text: "Tunnel dropped" })
  test("repeats fold, other objects and long gaps do not", () => {
    const f = fold([drop("1", 0), drop("2", 10 * minute), drop("3", 20 * minute, "b"), drop("4", 5 * hour, "b")])
    expect(f.map((e) => [e.object, e.times])).toEqual([["a", 2], ["b", 1], ["b", 1]])
  })
  test("the example is newest first; filters and words", () => {
    const events = exampleEvents(now)
    expect(events.every((e, i) => i === 0 || events[i - 1].at >= e.at)).toBe(true)
    expect(filterEvents(events, { kinds: ["backup"], failed: true, query: "" }).map((e) => e.object)).toEqual(["shop-staging/database"])
    expect(filterEvents(events, { kinds: [], failed: false, query: "mail key" }).length).toBe(1)
  })
  test("days", () => {
    expect(byDay([{ at: now }, { at: now - hour }, { at: now - day }, { at: now - 2 * day }], now).map((d) => [d.label, d.events.length])).toEqual([["Today", 2], ["Yesterday", 1], ["Monday 21 December", 1]])
  })
})

describe("a draft", () => {
  const good: Draft = { host: "web-prod", app: "shop", container: "web", sources: [{ id: 1, kind: "folder", what: "/app/uploads" }], every: "day", at: "03:00", keepDays: "30" }
  test("problems", () => {
    expect(hasProblems(draftProblems(good))).toBe(false)
    const p = draftProblems({ ...good, app: "My Shop", at: "25:00", keepDays: "0", container: "", sources: [{ id: 1, kind: "folder", what: "uploads" }, { id: 2, kind: "postgres", what: "" }] })
    expect([!!p.app, !!p.at, !!p.keepDays, !!p.container, Object.keys(p.sources).length]).toEqual([true, true, true, true, 2])
  })
  test("the summary names every source", () => {
    expect(draftSummary({ ...good, sources: [...good.sources, { id: 2, kind: "postgres", what: "shop" }] }).filter((l) => l.label === "Reads").length).toBe(2)
  })
})

test("the backup before a moment skips damaged ones", () => {
  const list = exampleBackups(now)
  expect(backupBefore(list, list[5].at + 1)?.id).toBe("b6")
  expect(backupBefore(list, now - 100 * day)).toBeUndefined()
})
