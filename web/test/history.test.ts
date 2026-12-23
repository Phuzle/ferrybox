import { expect, test } from "bun:test"

import { busy, many } from "../dev/fixtures/busy"
import { hostsHistory, storageHistory, timeline, tunnelsHistory } from "../dev/history"
import { appOut } from "../dev/sync"
import { allAnswerTimes, answerText, hostCells, percent, spanWords, uptime, worstCells, type HostBucket } from "../src/lib/history"
import { changeInvalidations } from "../src/lib/query-events"

const now = new Date(2026, 11, 23, 12).getTime()
const bucket = (state: HostBucket["state"], n: Partial<HostBucket> = {}): HostBucket => ({ from: "2026-12-23T00:00:00Z", state, up: 0, slow: 0, down: 0, unknown: 0, latencyMs: null, maxLatencyMs: null, ...n })

test("a first day has no figure at all", () => {
  const h = hostsHistory(undefined, "24h", now)
  expect(uptime(h)).toBe(undefined)
  expect(allAnswerTimes(h)).toEqual([])
  expect(percent(undefined)).toBe("-")
  expect(answerText(null)).toBe("-")
  expect(storageHistory(undefined, 90, now).forecast.state).toBe("unknown")
  expect(timeline(undefined, new URLSearchParams()).events).toEqual([])
})

test("uptime counts only known checks, and never rounds an outage away", () => {
  const w = { range: "24h", bucketSeconds: 1800, from: "", to: "" } as const
  const hosts = [{ host: "a", since: null, upPercent: null, latencyMs: null, buckets: [bucket("down", { up: 2999, down: 1 }), bucket("unknown")] }]
  expect(percent(uptime({ ...w, hosts }))).toBe("99.9%")
  expect(percent(100)).toBe("100%")
  expect(percent(99.99)).toBe("99.9%")
})

test("asleep is not down", () => {
  const cells = hostCells({ buckets: [bucket("unknown"), bucket("up", { up: 6 }), bucket("down", { down: 1 }), bucket("slow", { slow: 1 })] })
  expect(cells.map((c) => c.tone)).toEqual(["idle", "ok", "bad", "warn"])
  expect(worstCells([cells], 2).map((c) => c.tone)).toEqual(["ok", "bad"])
  expect(worstCells([], 10)).toEqual([])
})

test("lengths of time", () => {
  expect(spanWords(20_000)).toBe("1 min")
  expect(spanWords(3 * 3_600_000 + 5 * 60_000)).toBe("3 h 5 min")
  expect(spanWords(5 * 86_400_000)).toBe("5 d")
})

test("the example data says the same everywhere", () => {
  const f = busy(now)
  const s = storageHistory(f.past, 90, now)
  expect(s.apps.length).toBe(f.sync!.apps.length)
  for (const a of f.sync!.apps) {
    const said = appOut(f.sync!, a.name).storedBytes
    expect(Math.abs(s.apps.find((x) => x.app === a.name)!.bytes - said) / said).toBeLessThan(0.001)
  }
  expect(s.forecast.state).toBe("full")
  // A host that is down now is down in its newest bucket.
  const h = hostsHistory(many(now).past, "24h", now)
  for (const x of many(now).hosts.hosts) if (x.health.state === "down") expect(h.hosts.find((y) => y.host === x.name)!.buckets.at(-1)!.state).toBe("down")
  expect(tunnelsHistory(f.past, "24h", now).tunnels.find((t) => t.name === "orders-db")!.drops).toBe(6)
})

test("the timeline goes on where the last page ended", () => {
  const f = busy(now)
  const one = timeline(f.past, new URLSearchParams("limit=10"))
  const two = timeline(f.past, new URLSearchParams({ limit: "10", before: one.next }))
  expect(one.events.length).toBe(10)
  expect(two.events[0].id).toBe(one.events[9].id - 1)
  expect(timeline(f.past, new URLSearchParams("problems=1&limit=200")).events.every((e) => e.result === "failed")).toBe(true)
})

test("a change of the history asks for it again", () => {
  expect(changeInvalidations({ kind: "history.hosts" })).toEqual(["/v1/history/hosts"])
  expect(changeInvalidations({ kind: "timeline" })).toEqual(["/v1/timeline"])
})
