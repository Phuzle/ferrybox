import { expect, test } from "bun:test"

import { busy, many } from "../dev/fixtures/busy"
import { hostsHistory, storageHistory, timeline, tunnelsHistory } from "../dev/history"
import { appOut } from "../dev/sync"
import { allAnswerTimes, answerParts, answerText, answerTick, eventWhen, forecastText, gapWords, hostCells, percent, signedBytes, spanWords, storageDays, timelineDays, uptime, worstCells, type HostBucket, type TimelineEvent } from "../src/lib/history"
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

test("0 ms is an answer, and only none is a dash", () => {
  expect(answerParts(0)).toEqual(["under 1", "ms"])
  expect(answerText(0)).toBe("under 1 ms")
  expect(answerText(1)).toBe("1 ms")
  expect(answerText(undefined)).toBe("-")
  expect([0, 0.5, 20, 1500].map(answerTick)).toEqual(["0", "0.5", "20", "1.5 s"])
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
  expect(changeInvalidations({ kind: "monitor" })).toEqual(["/v1/monitor", "/v1/activity"])
  expect(changeInvalidations({ kind: "alerts" })).toEqual(["/v1/alerts"])
})

test("the timeline is by day, and a repeat says from when to when", () => {
  const at = (d: number, h: number) => new Date(2026, 11, d, h).toISOString()
  const e = (d: number, h: number, more: Partial<TimelineEvent> = {}): TimelineEvent => ({ id: d * 100 + h, at: at(d, h), first: at(d, h), count: 1, kind: "host", object: "web-prod", result: "ok", text: "Host is back up", ...more })
  expect(timelineDays([e(23, 9), e(23, 1), e(22, 23), e(20, 8)], now).map((d) => [d.label, d.events.length])).toEqual([["Today", 2], ["Yesterday", 1], ["Sunday, December 20", 1]])
  expect(eventWhen(e(23, 9))).toBe("09:00")
  expect(eventWhen(e(23, 9, { count: 3, first: at(23, 7) }))).toBe("07:00 to 09:00")
  expect(eventWhen(e(23, 1, { count: 3, first: at(22, 23) }))).toBe("Dec 22, 23:00 to 01:00")
})

test("a day without a size is a gap", () => {
  const p = (d: number, bytes: number) => ({ at: new Date(2026, 11, d, 8).toISOString(), bytes })
  expect(storageDays([p(1, 5), p(2, 6), p(5, 9)]).values).toEqual([5, 6, null, null, 9])
  expect(storageDays([]).values).toEqual([])
})

test("when backups stop, in words", () => {
  const f = { state: "full" as const, perDay: 1e9, at: "2027-04-21T12:00:00Z" }
  expect(forecastText({ ...f, days: 119.6 })).toEqual({ tone: "ok", words: "Backups stop in 3 months", date: "April 21, 2027" })
  expect(forecastText({ ...f, days: 30 }).tone).toBe("warn")
  expect(forecastText({ ...f, days: 0.4 }).words).toBe("Backups stop in less than a day")
  expect(forecastText({ ...f, days: 3650 }).words).toBe("Room for more than 10 years")
  expect(forecastText({ state: "unknown", perDay: null, days: null, at: null })).toEqual({ tone: "idle", words: "Not enough data yet to say how long the space lasts" })
  expect([signedBytes(2e6), signedBytes(-3e9), signedBytes(0)]).toEqual(["+2 MB", "-3 GB", "No change"])
})

test("a gap in the answers says whether the host was asked", () => {
  const h = { buckets: [bucket("down"), bucket("unknown"), bucket("up")] }
  expect([0, 0.5, 1].map((at) => gapWords([h], at))).toEqual(["No answer", "Not known", "Not known"])
  expect(gapWords([{ buckets: [bucket("unknown"), bucket("unknown")] }, { buckets: [bucket("down"), bucket("unknown")] }], 0)).toBe("No answer")
  expect(gapWords([], 0)).toBe("Not known")
})

test("sizes kept at another time of day stay on their days", () => {
  const p = (d: number, hour: number, bytes: number) => ({ at: new Date(2026, 11, d, hour).toISOString(), bytes })
  expect(storageDays([p(1, 9, 5), p(2, 22, 6), p(3, 8, 7)]).values).toEqual([5, 6, 7])
})
