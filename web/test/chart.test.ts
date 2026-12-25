import { describe, expect, test } from "bun:test"

import { linePath, runsOf, steps, thin, timeTicks } from "../src/lib/chart"
import { byTone, worstTone } from "../src/lib/tone"

describe("chart", () => {
  test("a line breaks where nothing was measured", () => {
    expect(runsOf([null, [0, 1], [1, 1], null, [3, 2]])).toEqual([[[0, 1], [1, 1]], [[3, 2]]])
    expect(runsOf([null, null])).toEqual([])
  })
  test("one lone point still shows", () => {
    expect(linePath([[5, 5]], true)).toContain("h2")
  })
  test("thinning keeps a jump and a gap", () => {
    const v = [10, 10, 10, 900, 10, 10, null, null]
    const out = thin(v, 4)
    expect(out).toHaveLength(4)
    expect(Math.max(...out.filter((x) => x !== null))).toBe(900)
    expect(out.at(-1)).toBe(null)
  })
  test("the scale has round steps and covers the values", () => {
    const s = steps(0, 1830)
    expect(s[0]).toBe(0)
    expect(s.at(-1)!).toBeGreaterThan(1829)
    expect(s.length).toBeLessThan(8)
  })
})

describe("tone", () => {
  test("trouble comes first, off last", () => {
    expect((["idle", "ok", "bad", "warn"] as const).toSorted(byTone)).toEqual(["bad", "warn", "ok", "idle"])
    expect(worstTone(["ok", "warn"])).toBe("warn")
    expect(worstTone([])).toBe("idle")
  })
})

test("an hour has its quarters on the scale, a day whole hours", () => {
  const at = (h: number, m: number) => new Date(2026, 11, 26, h, m).getTime()
  expect(timeTicks(at(9, 50), at(10, 50), 8).map((t) => t.label)).toEqual(["10:00", "10:15", "10:30", "10:45"])
  expect(timeTicks(at(0, 0), at(23, 59), 8).map((t) => t.label)).toEqual(["03:00", "06:00", "09:00", "12:00", "15:00", "18:00", "21:00"])
})
