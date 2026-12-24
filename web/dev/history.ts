// The mock's history routes (T-97's contract: .hq/docs/handovers/T-97.md).
// A scenario says what happened when; the buckets are counted from it, as the
// daemon counts them from its checks. A scenario without a history is a
// first day: nothing kept yet.

import type { AppStorage, Forecast, HostHistory, HostsHistory, Range, StorageHistory, Timeline, TimelineEvent, TunnelsHistory } from "../src/lib/history"

const minute = 60_000
const hour = 60 * minute
const day = 24 * hour
const iso = (t: number) => new Date(t).toISOString()

export type MockState = "up" | "slow" | "down" | "unknown"
export type MockSpan = { from: number; to?: number; state: MockState }
export type MockPast = {
  since: number
  // ms is its usual answer time, slowMs the one while it is slow.
  hosts: Record<string, { spans: MockSpan[]; ms: number; slowMs?: number; seed: number }>
  tunnels: { id: number; name: string; spans: { from: number; to?: number; ended?: "dropped" | "stopped" | "lost" }[] }[]
  storage?: { free: number; disk: number; floor: number; apps: { app: string; points: { at: number; bytes: number }[] }[] }
  // Newest first; ids are given here.
  events: (Omit<TimelineEvent, "id" | "at" | "first" | "count"> & { at: number; first?: number; count?: number })[]
}

const windows: Record<Range, { size: number; n: number }> = { "24h": { size: 30 * minute, n: 48 }, "7d": { size: 3 * hour, n: 56 }, "30d": { size: day, n: 30 } }
export const isRange = (r: string): r is Range => r in windows

// uneven is a number from 0 to 1 that is always the same for one i.
export const uneven = (i: number) => Math.abs((Math.sin(i * 12.9898) * 43_758.5453) % 1)

function windowOf(range: Range, now: number) {
  const { size, n } = windows[range]
  return { size, n, from: now - size * n }
}

const checkEvery = 5 * minute
function hostHistory(name: string, h: MockPast["hosts"][string], range: Range, now: number): HostHistory {
  const { size, n, from } = windowOf(range, now)
  let [good, known] = [0, 0]
  const all: number[] = []
  const buckets = Array.from({ length: n }, (_, i) => {
    const count = { up: 0, slow: 0, down: 0, unknown: 0 }
    const times: number[] = []
    for (let at = from + i * size + checkEvery; at <= from + (i + 1) * size; at += checkEvery) {
      const state = h.spans.find((s) => s.from <= at && (s.to === undefined || s.to > at))?.state
      if (!state) continue
      count[state]++
      if (state === "unknown") continue
      known++
      if (state === "down") continue
      good++
      const k = Math.floor((now - at) / checkEvery) + h.seed * 131
      const wave = 0.12 * Math.sin((2 * Math.PI * at) / day + h.seed)
      const jump = uneven(k * 3) > 0.985 ? 0.8 : 0
      const ms = state === "slow" ? (h.slowMs ?? 1840) * (0.86 + 0.14 * uneven(k)) : h.ms * (1 + wave + (uneven(Math.floor(k / 5)) - 0.5) * 0.22 + jump)
      times.push(Math.max(0, Math.round(ms)))
    }
    all.push(...times)
    const state = count.down ? "down" : count.slow ? "slow" : count.up ? "up" : "unknown"
    return { from: iso(from + i * size), state, ...count, latencyMs: times.length ? Math.round(times.reduce((a, b) => a + b, 0) / times.length) : null, maxLatencyMs: times.length ? Math.max(...times) : null } as const
  })
  return { host: name, since: h.spans[0] ? iso(h.spans[0].from) : null, upPercent: known ? Math.floor((1000 * good) / known) / 10 : null, latencyMs: all.length ? Math.round(all.reduce((a, b) => a + b, 0) / all.length) : null, buckets }
}

export function hostsHistory(m: MockPast | undefined, range: Range, now: number, only?: string): HostsHistory {
  const { size, from } = windowOf(range, now)
  const names = only !== undefined ? [only] : Object.keys(m?.hosts ?? {})
  const hosts = names.map((name) => hostHistory(name, m?.hosts[name] ?? { spans: [], ms: 0, seed: 0 }, range, now))
  return { range, bucketSeconds: size / 1000, from: iso(from), to: iso(now), hosts: only !== undefined ? hosts : hosts.filter((h) => h.buckets.some((b) => b.up + b.slow + b.down)) }
}

export function tunnelsHistory(m: MockPast | undefined, range: Range, now: number): TunnelsHistory {
  const { size, n, from } = windowOf(range, now)
  const list = m?.tunnels ?? []
  const dropsIn = (a: number, b: number, spans: MockPast["tunnels"][number]["spans"]) => spans.filter((s) => s.ended === "dropped" && s.to! >= a && s.to! < b).length
  const buckets = Array.from({ length: n }, (_, i) => {
    const [a, b] = [from + i * size, from + (i + 1) * size]
    const open = list.filter((t) => t.spans.some((s) => s.from < b && (s.to ?? Infinity) > a)).length
    return { from: iso(a), open: m && b > m.since ? open : null, drops: list.reduce((k, t) => k + dropsIn(a, b, t.spans), 0) }
  })
  const tunnels = list.map((t) => {
    const drops = t.spans.filter((s) => s.ended === "dropped" && s.to! >= from)
    return { id: t.id, name: t.name, drops: drops.length, lastDrop: drops.length ? iso(Math.max(...drops.map((s) => s.to!))) : null, spans: t.spans.filter((s) => (s.to ?? now) >= from).sort((a, b) => b.from - a.from).map((s) => ({ from: iso(s.from), to: s.to === undefined ? null : iso(s.to), ended: s.ended ?? "" })) }
  })
  return { range, bucketSeconds: size / 1000, from: iso(from), to: iso(now), since: m ? iso(m.since) : null, drops: tunnels.reduce((k, t) => k + t.drops, 0), buckets, tunnels }
}

// growth is bytes a day over the last 30 points, by least squares; null with
// less than a week of them.
function growth(points: { at: number; bytes: number }[]): number | null {
  if (points.length < 7 || points[points.length - 1].at - points[0].at < 6 * day) return null
  const last = points.slice(-30)
  const x = last.map((p) => (p.at - last[0].at) / day)
  const mx = x.reduce((a, b) => a + b, 0) / x.length
  const my = last.reduce((a, p) => a + p.bytes, 0) / last.length
  return last.reduce((a, p, i) => a + (x[i] - mx) * (p.bytes - my), 0) / x.reduce((a, v) => a + (v - mx) ** 2, 0)
}

export function storageHistory(m: MockPast | undefined, days: number, now: number, stored: { app: string; bytes: number }[] = []): StorageHistory {
  const s = m?.storage
  const none: Forecast = { state: "unknown", perDay: null, days: null, at: null }
  if (!s) return { since: null, now: { bytes: stored.reduce((n, a) => n + a.bytes, 0), freeBytes: 308e9, diskBytes: 494e9, floorBytes: 5 * 1024 ** 3 }, points: [], apps: stored.map((a) => ({ ...a, perDay: null, change30: null, points: [] })), forecast: none }
  const last = (p: { bytes: number }[]) => p[p.length - 1]?.bytes ?? 0
  const apps = s.apps
    .map((a): AppStorage => {
      const old = a.points.find((p) => Math.abs(now - p.at - 30 * day) < day)
      return { app: a.app, bytes: last(a.points), perDay: growth(a.points), change30: old ? last(a.points) - old.bytes : null, points: a.points.filter((p) => p.at > now - days * day).map((p) => ({ at: iso(p.at), bytes: p.bytes })) }
    })
    .sort((a, b) => b.bytes - a.bytes)
  const total = apps.reduce((n, a) => n + a.bytes, 0)
  const at = [...new Set(s.apps.flatMap((a) => a.points.map((p) => p.at)))].sort((a, b) => a - b)
  const points = at.filter((t) => t > now - days * day).map((t) => {
    const bytes = s.apps.reduce((n, a) => n + (a.points.find((p) => p.at === t)?.bytes ?? 0), 0)
    return { at: iso(t), bytes, freeBytes: s.free + total - bytes }
  })
  const known = apps.map((a) => a.perDay).filter((p): p is number => p !== null)
  const perDay = known.reduce((a, b) => a + b, 0)
  const left = Math.max(0, s.free - s.floor) / perDay
  const forecast: Forecast = !known.length ? none : perDay < 1e6 ? { ...none, state: "steady", perDay } : { state: "full", perDay, days: Math.round(left * 10) / 10, at: iso(now + left * day) }
  return { since: at.length ? iso(at[0]) : null, now: { bytes: total, freeBytes: s.free, diskBytes: s.disk, floorBytes: s.floor }, points, apps, forecast }
}

export function timeline(m: MockPast | undefined, q: URLSearchParams): Timeline {
  const kinds = q.getAll("kind").flatMap((k) => k.split(",")).filter(Boolean)
  const words = (q.get("q") ?? "").toLowerCase().split(/\s+/).filter(Boolean)
  const all = [...(m?.events ?? [])].sort((a, b) => b.at - a.at).map((e, i, l): TimelineEvent => ({ ...e, id: l.length - i, at: iso(e.at), first: iso(e.first ?? e.at), count: e.count ?? 1 }))
  const list = all.filter(
    (e) =>
      (!kinds.length || kinds.includes(e.kind)) &&
      (!q.get("object") || q.get("object") === e.object) &&
      (!q.get("problems") || e.result === "failed") &&
      words.every((w) => `${e.object} ${e.text} ${e.detail ?? ""}`.toLowerCase().includes(w))
  )
  const before = Number(q.get("before")?.split("-")[1] ?? Infinity)
  const rest = list.filter((e) => e.id < before)
  const events = rest.slice(0, Number(q.get("limit") ?? 50))
  const end = events[events.length - 1]
  return { events, next: rest.length > events.length && end ? `${Date.parse(end.at)}-${end.id}` : "", since: m ? iso(m.since) : null }
}
