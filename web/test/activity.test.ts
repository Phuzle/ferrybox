// The Activity button's and page's pure parts: grouping and order, the
// count, elapsed times, what an action invalidates, and the poll.

import { describe, expect, test } from "bun:test"

import {
  activityInvalidations,
  activityPollMs,
  busyCount,
  canOpenSignIn,
  elapsed,
  groupActivity,
  itemTime,
  sortActivity,
  stateTone,
  type ActivityItem,
  type ActivityState,
} from "@/lib/activity"
import { matches } from "@/lib/query"

const t0 = Date.parse("2026-12-20T12:00:00Z")
const at = (min: number) => new Date(t0 + min * 60_000).toISOString()

function item(id: string, state: ActivityState, started: number, updated = started): ActivityItem {
  return { id, kind: "forward", ref: id, title: id, state, started: at(started), updated: at(updated), actions: [] }
}

describe("groupActivity", () => {
  test("live jobs by rank then newest started; ended ones newest first", () => {
    const items = [
      item("done-old", "done", 0, 2),
      item("up", "up", -60),
      item("run-old", "running", 1),
      item("failed-new", "failed", 0, 9),
      item("retry", "retrying", 3),
      item("run-new", "running", 5),
      item("wait", "waiting", -5),
      item("stopped", "stopped", 0, 5),
    ]
    const { running, recent } = groupActivity(items)
    expect(running.map((i) => i.id)).toEqual(["wait", "run-new", "run-old", "retry", "up"])
    expect(recent.map((i) => i.id)).toEqual(["failed-new", "stopped", "done-old"])
    // The input is not reordered.
    expect(items[0].id).toBe("done-old")
  })

  test("ties keep a stable order by id", () => {
    expect(sortActivity([item("b", "running", 1), item("a", "running", 1)]).map((i) => i.id)).toEqual(["a", "b"])
  })

  test("an empty list has empty groups", () => {
    expect(groupActivity([])).toEqual({ running: [], recent: [] })
  })
})

describe("busyCount", () => {
  test("counts running, waiting and retrying, not up or ended", () => {
    const list = {
      items: [item("a", "running", 0), item("b", "waiting", 0), item("c", "retrying", 0), item("d", "up", 0), item("e", "failed", 0)],
      running: 3,
    }
    expect(busyCount(list)).toBe(3)
    expect(busyCount(undefined)).toBe(0)
  })
})

describe("elapsed and itemTime", () => {
  test("short durations", () => {
    expect(elapsed(-5)).toBe("0 s")
    expect(elapsed(40_000)).toBe("40 s")
    expect(elapsed(12 * 60_000 + 30_000)).toBe("12 min")
    expect(elapsed(65 * 60_000)).toBe("1 h 5 min")
    expect(elapsed(3 * 3600_000)).toBe("3 h")
    expect(elapsed(72 * 3600_000)).toBe("3 d")
  })

  test("live jobs say how long they have run, ended ones how long ago", () => {
    const now = t0 + 10 * 60_000
    expect(itemTime(item("a", "waiting", 8), now)).toBe("for 2 min")
    expect(itemTime(item("b", "failed", 0, 7), now)).toBe("3 min ago")
    expect(itemTime({ state: "done", started: at(9), updated: new Date(now - 1000).toISOString() }, now)).toBe("just now")
  })
})

describe("actions", () => {
  const keys = (kind: string) => {
    const m = activityInvalidations({ kind })
    return (k: string) => (Array.isArray(m) ? m : [m]).some((p) => typeof p === "string" && matches(p, k))
  }

  test("an action refreshes the list and the job's own pages", () => {
    expect(keys("sso-login")("/v1/activity")).toBeTrue()
    expect(keys("sso-login")("/v1/aws/sso")).toBeTrue()
    expect(keys("sso-login")("/v1/forwards")).toBeTrue()
    expect(keys("forward")("/v1/forwards")).toBeTrue()
    expect(keys("forward")("/v1/aws/sso")).toBeFalse()
    expect(keys("host-check")("/v1/hosts")).toBeTrue()
    expect(keys("aws-check")("/v1/aws/status")).toBeTrue()
    expect(keys("something-new")("/v1/activity")).toBeTrue()
  })

  test("only an SSO sign-in that is still going opens the sign-in dialog", () => {
    expect(canOpenSignIn({ kind: "sso-login", state: "waiting" })).toBeTrue()
    expect(canOpenSignIn({ kind: "sso-login", state: "running" })).toBeTrue()
    expect(canOpenSignIn({ kind: "sso-login", state: "failed" })).toBeFalse()
    expect(canOpenSignIn({ kind: "forward", state: "waiting" })).toBeFalse()
  })

  test("every state has a badge tone", () => {
    for (const s of ["running", "waiting", "retrying", "up", "failed", "done", "stopped"] as ActivityState[]) {
      expect(["ok", "warn", "bad", "idle"]).toContain(stateTone(s))
    }
    expect(stateTone("failed")).toBe("bad")
    expect(stateTone("waiting")).toBe("warn")
  })
})

describe("activityPollMs", () => {
  test("fast while shown or busy, slow otherwise", () => {
    expect(activityPollMs(true, 0)).toBe(2_000)
    expect(activityPollMs(false, 2)).toBe(2_000)
    expect(activityPollMs(false, 0)).toBe(15_000)
  })
})
