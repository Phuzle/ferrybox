// What ferrybox remembers (T-97): how the hosts answered, which tunnels were
// open, how much the backups hold, and the timeline. A daemon without these
// routes, or on its first day, has nothing: every reader here then says so
// with undefined or null, never with a made-up number.

import { routeMissing } from "@/lib/aws-databases"
import type { Values } from "@/lib/chart"
import { plural } from "@/lib/format"
import { withSearch } from "@/lib/paths"
import { formatBytes } from "@/lib/sync"
import type { Tone } from "@/lib/tone"

export type Range = "24h" | "7d" | "30d"
export const ranges: { id: Range; name: string; words: string }[] = [
  { id: "24h", name: "24h", words: "Last 24 hours" },
  { id: "7d", name: "7d", words: "Last 7 days" },
  { id: "30d", name: "30d", words: "Last 30 days" },
]

export type HostBucket = {
  from: string
  // The worst seen in it; "unknown": the Mac slept, or no check yet.
  state: "up" | "slow" | "down" | "unknown"
  up: number
  slow: number
  down: number
  unknown: number
  latencyMs: number | null
  maxLatencyMs: number | null
}
export type HostHistory = { host: string; since: string | null; upPercent: number | null; latencyMs: number | null; buckets: HostBucket[] }
type Window = { range: Range; bucketSeconds: number; from: string; to: string }
export type HostsHistory = Window & { hosts: HostHistory[] }

export type TunnelSpan = { from: string; to: string | null; ended: string }
export type TunnelPast = { id: number; name: string; drops: number; lastDrop: string | null; spans: TunnelSpan[] }
export type TunnelsHistory = Window & { since: string | null; drops: number; buckets: { from: string; open: number | null; drops: number }[]; tunnels: TunnelPast[] }

export type StoragePoint = { at: string; bytes: number }
export type AppStorage = { app: string; bytes: number; perDay: number | null; change30: number | null; points: StoragePoint[] }
export type Forecast = { state: "unknown" | "steady" | "full"; perDay: number | null; days: number | null; at: string | null }
export type StorageHistory = {
  since: string | null
  now: { bytes: number; freeBytes: number | null; diskBytes: number | null; floorBytes: number }
  points: (StoragePoint & { freeBytes: number | null })[]
  apps: AppStorage[]
  forecast: Forecast
}

export type TimelineEvent = {
  id: number
  at: string
  first: string
  count: number
  kind: string
  object: string
  result: "ok" | "failed" | "info"
  text: string
  detail?: string
  link?: string
}
export type Timeline = { events: TimelineEvent[]; next: string; since: string | null }

// The cache keys. All are under a prefix the change stream invalidates
// (lib/query-events).
export const historyKeys = {
  hosts: (range: Range) => withSearch("/v1/history/hosts", { range }),
  host: (name: string, range: Range) => withSearch(`/v1/history/hosts/${encodeURIComponent(name)}`, { range }),
  tunnels: (range: Range) => withSearch("/v1/history/tunnels", { range }),
  storage: (days = 90) => withSearch("/v1/history/storage", { days: String(days) }),
  timeline: (q: { limit?: number; kind?: string; object?: string; problems?: boolean; q?: string; before?: string } = {}) =>
    withSearch("/v1/timeline", { limit: q.limit ? String(q.limit) : undefined, kind: q.kind, object: q.object, problems: q.problems ? "1" : undefined, q: q.q, before: q.before }),
}

// historyFailed: worth telling. A daemon that has no such route yet is not.
export const historyFailed = (e: unknown): boolean => !!e && !routeMissing(e)

export function median(v: Values): number | undefined {
  const s = v.filter((x): x is number => x !== null).sort((a, b) => a - b)
  return s.length ? s[Math.floor((s.length - 1) / 2)] : undefined
}

export const answerTimes = (h: Pick<HostHistory, "buckets"> | undefined): Values => (h?.buckets ?? []).map((b) => b.latencyMs)

// allAnswerTimes is the middle host's answer time in each bucket.
export function allAnswerTimes(h: HostsHistory | undefined): Values {
  const first = h?.hosts[0]
  return first ? first.buckets.map((_, i) => median(h.hosts.map((x) => x.buckets[i]?.latencyMs ?? null)) ?? null) : []
}

// gapWords says what a gap in the answer times is: a host that was asked and
// did not answer, or time in which nobody asked. at is the place in the
// chart, 0 to 1.
export function gapWords(hosts: Pick<HostHistory, "buckets">[], at: number): string {
  const down = hosts.some((h) => h.buckets[Math.round(at * (h.buckets.length - 1))]?.state === "down")
  return down ? "No answer" : "Not known"
}

// uptime is the share of the known checks of all hosts that answered, in %.
export function uptime(h: HostsHistory | undefined): number | undefined {
  let good = 0
  let known = 0
  for (const b of (h?.hosts ?? []).flatMap((x) => x.buckets)) {
    good += b.up + b.slow
    known += b.up + b.slow + b.down
  }
  return known ? (100 * good) / known : undefined
}

export type Cell = { from: number; tone: Tone }
const bucketTone: Record<HostBucket["state"], Tone> = { up: "ok", slow: "warn", down: "bad", unknown: "idle" }
export const hostCells = (h: Pick<HostHistory, "buckets"> | undefined): Cell[] => (h?.buckets ?? []).map((b) => ({ from: Date.parse(b.from), tone: bucketTone[b.state] ?? "idle" }))

// worstCells joins neighbours until there are at most n, each as bad as the
// worst of any host in it.
export function worstCells(rows: Cell[][], n: number): Cell[] {
  const long = Math.max(0, ...rows.map((r) => r.length))
  const k = Math.max(1, Math.ceil(long / n))
  const out: Cell[] = []
  for (let i = 0; i < long; i += k) {
    const part = rows.flatMap((r) => r.slice(i, i + k))
    out.push({ from: part[0].from, tone: (["bad", "warn", "ok"] as const).find((t) => part.some((c) => c.tone === t)) ?? "idle" })
  }
  return out
}

// percent never rounds an outage away: 99.97 is "99.9%", only 100 is "100%".
export const percent = (n: number | null | undefined): string => (n === null || n === undefined ? "-" : n >= 100 ? "100%" : `${(Math.floor(n * 10) / 10).toFixed(1)}%`)

// answerParts: 0 is an answer too, one that took less than a millisecond;
// "-" is only for none.
export function answerParts(ms: number | null | undefined): [string, string] {
  if (ms === null || ms === undefined) return ["-", ""]
  if (ms < 1) return ["under 1", "ms"]
  return ms >= 1000 ? [(ms / 1000).toFixed(1), "s"] : [String(Math.round(ms)), "ms"]
}
export const answerText = (ms: number | null | undefined): string => answerParts(ms).filter(Boolean).join(" ")
// answerTick is an answer time on a chart's scale.
export const answerTick = (ms: number): string => (ms < 1 ? String(Number(ms.toFixed(1))) : answerText(ms).replace(/ ms$/, ""))

// spanWords is a length of time in round words: "25 min", "3 h 5 min", "5 d".
export function spanWords(ms: number): string {
  const m = Math.max(1, Math.round(ms / 60_000))
  if (m < 60) return `${m} min`
  const h = Math.floor(m / 60)
  if (h < 10 && m % 60 >= 5) return `${h} h ${m % 60} min`
  return h < 48 ? `${h} h` : `${Math.round(h / 24)} d`
}

// ---- the timeline

// eventKinds are the kinds the timeline can be narrowed to.
export const eventKinds = [
  { id: "backup", name: "Backups" },
  { id: "restore", name: "Restores" },
  { id: "tunnel", name: "Tunnels" },
  { id: "host", name: "Hosts" },
  { id: "sign-in", name: "Sign-ins" },
  { id: "key", name: "Keys" },
  { id: "docker", name: "Docker" },
  { id: "change", name: "Changes" },
]

const resultTone: Record<string, Tone> = { ok: "ok", failed: "bad", info: "idle" }
export const eventTone = (result: string): Tone => resultTone[result] ?? "idle"

// eventWhen is the time of an event, or for a repeated one from its first
// to its last; the first has its day when that is another one.
export function eventWhen(e: Pick<TimelineEvent, "at" | "first" | "count">): string {
  const time = (d: Date) => d.toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" })
  const last = new Date(e.at)
  if (e.count < 2) return time(last)
  const first = new Date(e.first)
  const day = first.toDateString() === last.toDateString() ? "" : `${first.toLocaleDateString("en-US", { month: "short", day: "numeric" })}, `
  return `${day}${time(first)} to ${time(last)}`
}

// timelineDays groups events, newest first, by the day they happened here.
export function timelineDays(events: TimelineEvent[], now: number): { label: string; events: TimelineEvent[] }[] {
  const today = new Date(now)
  const yesterday = new Date(now)
  yesterday.setDate(yesterday.getDate() - 1)
  const out: { label: string; events: TimelineEvent[] }[] = []
  for (const e of events) {
    const d = new Date(e.at)
    const label =
      d.toDateString() === today.toDateString()
        ? "Today"
        : d.toDateString() === yesterday.toDateString()
          ? "Yesterday"
          : d.toLocaleDateString("en-US", { weekday: "long", month: "long", day: "numeric", ...(d.getFullYear() !== today.getFullYear() && { year: "numeric" }) })
    if (out.at(-1)?.label === label) out.at(-1)!.events.push(e)
    else out.push({ label, events: [e] })
  }
  return out
}

// ---- storage

export const signedBytes = (n: number): string => (Math.abs(n) < 1 ? "No change" : `${n > 0 ? "+" : "-"}${formatBytes(Math.abs(Math.round(n)))}`)

// storageDays puts the daily points on their days: a day without one (the
// Mac was off) is a gap, not a line drawn across.
export function storageDays(points: StoragePoint[]): { from: number; to: number; values: Values } {
  const DAY = 86_400_000
  if (points.length === 0) return { from: 0, to: 0, values: [] }
  const from = Date.parse(points[0].at)
  // By the calendar here: the time of day it was kept at varies.
  const day = (t: number) => new Date(t).setHours(0, 0, 0, 0)
  const at = (p: StoragePoint) => Math.round((day(Date.parse(p.at)) - day(from)) / DAY)
  const values: Values = Array.from({ length: at(points[points.length - 1]) + 1 }, () => null)
  for (const p of points) values[at(p)] = p.bytes
  return { from, to: from + (values.length - 1) * DAY, values }
}

// forecastText is when backups stop, in words: that is some time before the
// disk is full.
export function forecastText(f: Forecast): { tone: Tone; words: string; date?: string } {
  if (f.state === "steady") return { tone: "ok", words: "Not growing" }
  if (f.state !== "full" || f.days === null) return { tone: "idle", words: "Not enough data yet to say how long the space lasts" }
  if (f.days >= 3650) return { tone: "ok", words: "Room for more than 10 years" }
  const d = Math.floor(f.days)
  const left = d < 1 ? "less than a day" : d < 60 ? plural(d, "day") : d < 730 ? plural(Math.floor(d / 30.4), "month") : plural(Math.floor(d / 365), "year")
  return {
    tone: d < 14 ? "bad" : d < 60 ? "warn" : "ok",
    words: `Backups stop in ${left}`,
    ...(f.at && { date: new Date(f.at).toLocaleDateString("en-US", { month: "long", day: "numeric", year: "numeric" }) }),
  }
}
