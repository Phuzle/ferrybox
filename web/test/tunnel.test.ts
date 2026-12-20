// The tunnel log and history's pure parts (T-66): merging log pages, which
// cache keys a change event touches, and the toasts for tunnel changes the
// user caused.

import { describe, expect, test } from "bun:test"

import {
  logStoppedAt,
  mergeLog,
  ssmPluginInstall,
  toolInstall,
  tunnelPollMs,
  type Forward,
  type HistoryEntry,
  type LogLine,
  type TunnelLog,
} from "@/lib/aws-databases"
import { matches, QueryCache } from "@/lib/query"
import { changeInvalidations } from "@/lib/query-events"
import { expectFor, TunnelWatch } from "@/lib/tunnel-watch"

const line = (id: number): LogLine => ({ id, at: new Date(id * 1000).toISOString(), stream: "ferrybox", text: `line ${id}` })
const page = (...ids: number[]): TunnelLog => ({ lines: ids.map(line), next: ids.length ? ids[ids.length - 1] : 0 })

describe("mergeLog", () => {
  test("appends the lines after the last one, once", () => {
    const m = mergeLog(page(1, 2, 3), page(3, 4, 5))
    expect(m.lines.map((l) => l.id)).toEqual([1, 2, 3, 4, 5])
    expect(m.next).toBe(5)
  })

  test("nothing new keeps next", () => {
    expect(mergeLog(page(1, 2), { lines: [], next: 2 })).toEqual(page(1, 2))
  })

  test("keeps the newest", () => {
    const m = mergeLog(page(1, 2, 3), page(4, 5), 3)
    expect(m.lines.map((l) => l.id)).toEqual([3, 4, 5])
    expect(mergeLog(undefined, page(1, 2, 3, 4), 2).lines.map((l) => l.id)).toEqual([3, 4])
  })
})

// A closed tunnel's log stops (T-78): no poll, and the end marker's time.
describe("closed tunnel log", () => {
  test("polled only while on", () => {
    expect(tunnelPollMs(true)).toBe(15_000)
    expect(tunnelPollMs(false)).toBeUndefined()
  })

  const stop = (sec: number): HistoryEntry => ({ id: sec, at: new Date(sec * 1000).toISOString(), event: "stopped", count: 1 })
  test("closed at: the last line, or a later stop", () => {
    const lines = page(1, 2, 3).lines
    expect(logStoppedAt(true, lines, [stop(9)])).toBeUndefined()
    expect(logStoppedAt(false, [], [stop(9)])).toBeUndefined()
    expect(logStoppedAt(false, lines)).toBe(line(3).at)
    expect(logStoppedAt(false, lines, [stop(9)])).toBe(stop(9).at)
    // An older stop (the tunnel ran again after it) is not this one.
    expect(logStoppedAt(false, lines, [stop(1)])).toBe(line(3).at)
  })
})

describe("change events", () => {
  test("a log line refetches only that tunnel's log", () => {
    const m = changeInvalidations({ kind: "forward.log", id: 3 })
    const hit = (k: string) => (typeof m === "function" ? m(k) : (Array.isArray(m) ? m : [m]).some((p) => matches(p, k)))
    expect(hit("/v1/forwards/3/log")).toBeTrue()
    expect(hit("/v1/forwards/3/history")).toBeFalse()
    expect(hit("/v1/forwards/31/log")).toBeFalse()
    expect(hit("/v1/forwards")).toBeFalse()
  })

  test("a history entry refetches its history and the forwards list", () => {
    const m = changeInvalidations({ kind: "forward.history", id: 3 })
    if (typeof m !== "function") throw new Error("want a predicate")
    expect(m("/v1/forwards")).toBeTrue()
    expect(m("/v1/activity")).toBeTrue()
    expect(m("/v1/forwards/3/history")).toBeTrue()
    expect(m("/v1/forwards/3/log")).toBeFalse()
    expect(m("/v1/forwards/30/history")).toBeFalse()
  })

  test("unknown kinds touch nothing", () => {
    expect(changeInvalidations({ kind: "something.else" })).toEqual([])
  })

  test("the log key's own fetcher runs on invalidation", async () => {
    let calls = 0
    const cache = new QueryCache({ fetch: async () => "default" })
    cache.observe("/v1/forwards/3/log", { fetcher: async () => ++calls })
    cache.invalidate(changeInvalidations({ kind: "forward.log", id: 3 }))
    await Promise.resolve()
    expect(calls).toBe(1)
  })
})

const fwd = (over: Partial<Forward>): Forward => ({
  id: 1,
  host: "dev",
  kind: "L",
  bindPort: 15432,
  targetHost: "orders-db.example",
  targetPort: 5432,
  via: "ssm",
  instance: "i-0123456789abcdef0",
  enabled: true,
  created: new Date(0).toISOString(),
  state: "starting",
  retries: 0,
  ...over,
})

describe("tunnel toasts", () => {
  test("one toast when a tunnel the user started connects", () => {
    let now = 100_000
    const w = new TunnelWatch(() => now)
    w.expect(1, "localhost:15432")
    expect(w.settle([fwd({})])).toEqual([])
    now += 2_000
    const t = w.settle([fwd({ state: "connected", since: new Date(now).toISOString() })])
    expect(t).toEqual([
      {
        id: 1,
        kind: "success",
        title: "Tunnel on localhost:15432 connected",
        description: "orders-db.example:5432 through i-0123456789abcdef0 as dev",
      },
    ])
    expect(w.settle([fwd({ state: "connected", since: new Date(now).toISOString() })])).toEqual([])
  })

  test("an old state is not the outcome", () => {
    const now = 100_000
    const w = new TunnelWatch(() => now)
    w.expect(1, "localhost:15432")
    // Still showing the refusal from before the user switched it on.
    expect(w.settle([fwd({ state: "not-allowed", lastErrorAt: new Date(now - 60_000).toISOString() })])).toEqual([])
    const t = w.settle([fwd({ state: "not-allowed", lastError: "aWS did not allow it", lastErrorAt: new Date(now).toISOString() })])
    expect(t[0].kind).toBe("error")
    expect(t[0].title).toBe("AWS did not allow the tunnel on localhost:15432")
  })

  test("a missing session-manager-plugin: the command, once", () => {
    const now = 100_000
    const w = new TunnelWatch(() => now)
    w.expect(1, "localhost:15432")
    expect(w.settle([fwd({ state: "needs-tool", lastErrorAt: new Date(now - 60_000).toISOString() })])).toEqual([])
    const t = w.settle([
      fwd({ state: "needs-tool", needsTool: "session-manager-plugin", install: ssmPluginInstall, lastErrorAt: new Date(now).toISOString() }),
    ])
    expect(t).toEqual([
      {
        id: 1,
        kind: "error",
        title: "Tunnel on localhost:15432 cannot start: session-manager-plugin is not installed",
        description: "Install it with: brew install --cask session-manager-plugin, then press Try again.",
      },
    ])
  })

  test("failures, sign-ins, and giving up", () => {
    let now = 100_000
    const w = new TunnelWatch(() => now)
    w.expect(1, "localhost:15432")
    w.expect(2, "localhost:2")
    w.expect(3, "localhost:3")
    w.expect(4, "localhost:4")
    const t = w.settle([
      fwd({ id: 1, state: "retrying", lastError: "exit status 254: TargetNotConnected", lastErrorAt: new Date(now).toISOString() }),
      fwd({ id: 2, state: "needs-aws-sign-in" }),
      fwd({ id: 3, enabled: false, state: "off" }), // switched off meanwhile: forgotten
    ])
    expect(t.map((x) => [x.id, x.kind])).toEqual([
      [1, "error"],
      [2, "warning"],
    ])
    expect(t[0].description).toBe("Exit status 254: TargetNotConnected. ferrybox keeps trying.")
    // 4 is gone from the list (removed): forgotten too; nothing is left.
    now += expectFor + 1
    expect(w.settle([fwd({ id: 3, state: "connected", since: new Date(now).toISOString() })])).toEqual([])
  })
})

describe("toolInstall", () => {
  test("only in needs-tool", () => {
    expect(toolInstall(fwd({ state: "retrying" }))).toBeUndefined()
    expect(toolInstall(fwd({ state: "needs-tool", needsTool: "x", install: "brew install x" }))).toEqual({ tool: "x", command: "brew install x" })
  })
  test("an older daemon without the fields: the plugin's cask", () => {
    expect(toolInstall(fwd({ state: "needs-tool" }))).toEqual({
      tool: "session-manager-plugin",
      command: "brew install --cask session-manager-plugin",
    })
  })
})
