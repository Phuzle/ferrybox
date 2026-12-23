// The figures the screens open with, worked out in one place so that every
// page and every look says the same number.

import { runProblem, type Run } from "@/lib/pulls"

import type { Span } from "./history"
import { forecast } from "./proposed/model"
import { backupApps, backupJobs, ms, servers, signIns, tunnelList, tunnelTone, uptime, type BackupJob, type Tone, type World } from "./world"

export const HOUR = 3_600_000
export const DAY = 24 * HOUR
export type Values = (number | null)[]

const known = (v: Values) => v.filter((x): x is number => x !== null)
export function median(v: Values): number | undefined {
  const s = known(v).sort((a, b) => a - b)
  return s.length ? s[Math.floor((s.length - 1) / 2)] : undefined
}
const mean = (v: number[]) => (v.length ? v.reduce((a, b) => a + b, 0) / v.length : undefined)

/** timesOf is a server's answer times; without a name, the middle one of all servers at each moment. */
export function timesOf(w: World, long: "day" | "week", name?: string): Values {
  const all = w.history.data?.hosts ?? {}
  if (name) return all[name]?.[long] ?? []
  const each = servers(w).map((h) => all[h.name]?.[long] ?? []).filter((v) => v.length)
  return each.length ? each[0].map((_, i) => median(each.map((v) => v[i] ?? null)) ?? null) : []
}

export function fleet(w: World) {
  const list = servers(w)
  const count = (s: string) => list.filter((h) => h.health.state === s).length
  const ups = (from: number, until: number) => mean(list.map((h) => uptime(w.history.data?.hosts[h.name]?.spans, from, until)).filter((x): x is number => x !== undefined))
  const today = ups(w.now - DAY, w.now)
  const week = ups(w.now - 7 * DAY, w.now)
  const day = timesOf(w, "day")
  return {
    all: list.length,
    up: count("up") + count("slow"),
    slow: count("slow"),
    down: count("down"),
    unknown: count("unknown"),
    uptime: week,
    uptimeChange: today !== undefined && week !== undefined ? today - week : undefined,
    answer: median(list.map((h) => h.health.latency_ms ?? null)),
    usual: median(day),
  }
}

export function hostFigures(w: World, name: string) {
  const h = w.history.data?.hosts[name]
  const outages = (h?.spans ?? []).filter((s) => s.state === "down")
  const last = outages.at(-1)
  return {
    uptime: uptime(h?.spans, w.now - 7 * DAY, w.now),
    usual: median(h?.week ?? []),
    fastest: known(h?.week ?? []).length ? Math.min(...known(h!.week)) : undefined,
    slowest: known(h?.week ?? []).length ? Math.max(...known(h!.week)) : undefined,
    outages: outages.length,
    down: outages.reduce((n, s) => n + ((ms(s.to) ?? w.now) - Date.parse(s.from)), 0),
    last,
  }
}

/** cells is a stretch of time cut in n, each with the worst state in it. */
export function cells(spans: Span[] | undefined, from: number, until: number, n: number): { from: number; to: number; tone: Tone }[] {
  const size = (until - from) / n
  return Array.from({ length: n }, (_, i) => {
    const a = from + i * size
    const b = a + size
    const in_ = (spans ?? []).filter((s) => Date.parse(s.from) < b && (ms(s.to) ?? Infinity) > a).map((s) => s.state)
    return { from: a, to: b, tone: in_.includes("down") ? "bad" : in_.includes("slow") ? "warn" : in_.includes("up") ? "ok" : "idle" }
  })
}

/** worstCells is the worst state any server was in, for each slice of the time. */
export function worstCells(w: World, from: number, n: number): { from: number; to: number; tone: Tone }[] {
  const all = servers(w).map((h) => cells(w.history.data?.hosts[h.name]?.spans, from, w.now, n))
  const worst = (i: number): Tone => (["bad", "warn", "ok"] as const).find((t) => all.some((c) => c[i].tone === t)) ?? "idle"
  return (all[0] ?? []).map((c, i) => ({ ...c, tone: worst(i) }))
}

/** perDay counts moments on each of the last n days, as bars. */
export function perDay(at: number[], now: number, n = 7): { id: string; at: number; tone: Tone; value: number }[] {
  const today = new Date(now).setHours(0, 0, 0, 0)
  return Array.from({ length: n }, (_, i) => {
    const from = today - (n - 1 - i) * DAY
    return { id: String(from), at: from, tone: "ok" as Tone, value: at.filter((t) => t >= from && t < from + DAY).length }
  })
}

/** shareUp is how much of the known cells was not down, in %. */
export function shareUp(c: { tone: Tone }[]): number | undefined {
  const known = c.filter((x) => x.tone !== "idle")
  return known.length ? (100 * known.filter((x) => x.tone !== "bad").length) / known.length : undefined
}

export function runStats(w: World, hours: number) {
  const runs = (w.runs.data?.runs ?? []).filter((r) => r.state !== "running" && Date.parse(r.started) > w.now - hours * HOUR)
  const failed = runs.filter((r) => runProblem(r)).length
  return { all: runs.length, failed, good: runs.length - failed }
}

export function backupStats(w: World) {
  const jobs = backupJobs(w)
  const on = jobs.filter((j) => j.tone !== "idle")
  const good = on.filter((j) => j.tone === "ok").length
  const next = jobs.filter((j) => j.next && j.next > w.now).sort((a, b) => a.next! - b.next!)[0]
  return { jobs: jobs.length, on: on.length, good, failing: on.filter((j) => j.tone === "bad").length, late: on.filter((j) => j.tone === "warn").length, off: jobs.length - on.length, next, running: jobs.filter((j) => j.running) }
}

/** storage is what the backups take on this Mac. */
export function storage(w: World) {
  const h = w.history.data?.storage
  const apps = backupApps(w)
    .map((a) => ({ name: a.name, bytes: a.app?.storedBytes ?? 0, tone: a.tone }))
    .filter((a) => a.bytes > 0)
    .sort((a, b) => b.bytes - a.bytes)
  const total = apps.reduce((n, a) => n + a.bytes, 0)
  const days = Math.max(0, ...Object.values(h?.apps ?? {}).map((v) => v.length))
  const trend = Array.from({ length: days }, (_, i) => Object.values(h?.apps ?? {}).reduce((n, v) => n + (v[i] ?? 0), 0))
  const grows = forecast(trend.map((bytes, i) => ({ at: i * DAY, bytes })), h?.free ?? 0)
  const month = grows.state === "full" ? grows.perDay * 30 : undefined
  return { apps, total, trend, month, disk: h?.disk, free: h?.free, other: h ? h.disk - h.free - total : undefined }
}

export function tunnelStats(w: World) {
  const all = tunnelList(w)
  const on = all.filter((f) => f.enabled)
  const drops = all.reduce((n, f) => n + (w.history.data?.tunnels[f.id] ?? []).filter((s, i) => i > 0 && s.state === "down" && Date.parse(s.from) > w.now - DAY).length, 0)
  return { all: all.length, on: on.length, open: on.filter((f) => tunnelTone(f) === "ok").length, stuck: on.filter((f) => tunnelTone(f) === "warn" || tunnelTone(f) === "bad").length, off: all.length - on.length, drops }
}

/** openTunnels is how many were open at once, every 15 minutes of the last day. */
export function openTunnels(w: World): number[] {
  const all = tunnelList(w).map((f) => w.history.data?.tunnels[f.id] ?? [])
  return Array.from({ length: 97 }, (_, i) => {
    const at = w.now - DAY + (i * DAY) / 96
    return all.filter((spans) => spans.some((s) => s.state === "up" && Date.parse(s.from) <= at && (ms(s.to) ?? Infinity) > at)).length
  })
}

/** signInLeft is how much of a sign-in's usual 8 hours is left, 0 to 1. */
export const signInLeft = (ends: number | undefined, now: number) => (ends === undefined ? 0 : Math.max(0, Math.min(1, (ends - now) / (8 * HOUR))))
export const signInStats = (w: World) => {
  const all = signIns(w)
  return { all, live: all.filter((s) => s.tone === "ok" || s.tone === "warn").length }
}

export type Bar = { id: string; at: number; tone: Tone; value: number }
/** jobBars is a job's newest n runs, oldest first, as bars: what was new in each. */
export const jobBars = (j: BackupJob, n: number): Bar[] => j.runs.filter((r) => r.state !== "running").slice(0, n).reverse().map(runBar)
const runBar = (r: Run): Bar => ({ id: String(r.id), at: Date.parse(r.started), tone: runProblem(r) ? "bad" : "ok", value: r.stored })

// ---- numbers as they are written

/** figure splits a number from its unit, so that the unit can be small: ["1.8", "s"]. */
export function answerTime(v: number | undefined): [string, string] {
  if (v === undefined) return ["-", ""]
  return v >= 1000 ? [(v / 1000).toFixed(1), "s"] : [String(Math.round(v)), "ms"]
}
export const answerText = (v: number | undefined) => answerTime(v).filter(Boolean).join(" ")
export function size(bytes: number | undefined): [string, string] {
  if (bytes === undefined) return ["-", ""]
  const units = ["B", "kB", "MB", "GB", "TB"]
  let n = bytes
  let i = 0
  while (n >= 999.5 && i < 4) { n /= 1000; i++ }
  return [n >= 100 || i === 0 ? String(Math.round(n)) : n.toFixed(1), units[i]]
}
export const sizeText = (b: number | undefined) => size(b).filter(Boolean).join(" ")
export const pct = (n: number | undefined, digits = 1) => (n === undefined ? "-" : `${n >= 99.95 ? "100" : n.toFixed(digits)}%`)
export const signed = (n: number, unit = "") => `${n > 0 ? "+" : n < 0 ? "-" : ""}${Math.abs(n) < 10 && !Number.isInteger(n) ? Math.abs(n).toFixed(1) : Math.abs(Math.round(n))}${unit}`
