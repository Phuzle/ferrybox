// The mockup's rules: what they are, their sentence, and what they would
// have done in the last 7 days.

import { remember } from "@/docker/alert-store"
import { outage } from "@/docker/alert-stories"
import { ago, containers as allContainers, DAY, HOUR, MIN, type Container } from "@/docker/data"
import type { DockerState } from "@/docker/store"
import { clock } from "@/lib/chart"

export type Kind = "schedule" | "threshold" | "idle" | "tests" | "repair"
export type Days = "every day" | "weekdays" | "weekends"
export type Act = "tell" | "restart" | "stop" | "limit"

export type Settings = {
  target: string // a project, a container, or every one
  days: Days
  stopAt: string
  startAt: string // empty: it stays off
  measure: "memory" | "CPU"
  percent: number
  minutes: number
  act: Act
  hours: number
  lowMemory: boolean
  cooldown: number // minutes
  // Repair.
  restart: boolean
  only: boolean
  from: string
  to: string
}
export type Did = { at: number; text: string }
export type Rule = { id: string; kind: Kind; on: boolean; settings: Settings; log: Did[]; builtIn?: boolean; made?: boolean }

export const every = "every container"
export const defaults: Settings = { target: every, days: "weekdays", stopAt: "22:00", startAt: "06:00", measure: "memory", percent: 80, minutes: 5, act: "tell", hours: 2, lowMemory: true, cooldown: 30, restart: true, only: false, from: "09:00", to: "18:00" }

export const kindNames: Record<Kind, string> = { schedule: "At set times", threshold: "When busy", idle: "When idle", tests: "Test containers", repair: "Automatic repair" }

// hour is "10 pm", or "10:30 pm".
export function hour(time: string): string {
  const [h, m] = time.split(":").map(Number)
  return `${h % 12 || 12}${m ? `:${String(m).padStart(2, "0")}` : ""} ${h < 12 ? "am" : "pm"}`
}
const onDays: Record<Days, string> = { "every day": "every day", weekdays: "on weekdays", weekends: "at weekends" }
export const acts: Record<Act, string> = { tell: "tell me", restart: "restart it", stop: "stop it", limit: "limit it" }

export function sentenceOf(kind: Kind, s: Settings): string {
  switch (kind) {
    case "schedule":
      return `Stop ${s.target} at ${hour(s.stopAt)} ${onDays[s.days]}${s.startAt ? `, start it at ${hour(s.startAt)}` : ""}`
    case "threshold":
      return `When ${s.target === every ? "any container" : s.target} uses ${s.percent}% of its ${s.measure} for ${s.minutes} min, ${acts[s.act]}`
    case "idle":
      return `Stop ${s.target} after ${s.hours} h without activity`
    case "tests":
      return `Stop test containers after ${s.hours} h without activity${s.lowMemory ? ", or when memory is low" : ""}`
    case "repair":
      return "Repair the connection to Docker when it breaks"
  }
}

// targetsOf is what a rule can be about: everything, a project, a container.
export function targetsOf(list: Container[]) {
  return { projects: [...new Set(list.flatMap((c) => (c.project ? [c.project] : [])))].sort(), containers: list.map((c) => c.name).sort() }
}
export const inTarget = (list: Container[], target: string) => list.filter((c) => target === every || c.project === target || c.name === target)

// stops: this rule turns containers off, which a protected one never is.
export const stops = (kind: Kind, s: Settings) => kind === "schedule" || kind === "idle" || kind === "tests" || (kind === "threshold" && (s.act === "stop" || s.act === "restart"))

// What was measured in the last 7 days, made up.
const peaks: { ago: number; name: string; measure: Settings["measure"]; percent: number; minutes: number }[] = [
  { ago: 6 * DAY + 5 * HOUR, name: "shop-api", measure: "CPU", percent: 91, minutes: 12 },
  { ago: 4 * DAY + 12 * MIN, name: "analytics-vector", measure: "memory", percent: 84, minutes: 6 },
  { ago: 3 * DAY + 2 * HOUR, name: "analytics-clickhouse", measure: "CPU", percent: 88, minutes: 22 },
  { ago: 2 * DAY + 7 * HOUR, name: "shop-web", measure: "CPU", percent: 82, minutes: 7 },
  { ago: DAY + 2 * HOUR + 20 * MIN, name: "test-mongo-1", measure: "memory", percent: 93, minutes: 18 },
  { ago: DAY + HOUR, name: "analytics-clickhouse", measure: "CPU", percent: 95, minutes: 9 },
  { ago: 9 * HOUR, name: "shop-api", measure: "memory", percent: 86, minutes: 5 },
]
const idles: { ago: number; name: string; hours: number }[] = [
  { ago: 5 * DAY + 4 * HOUR, name: "analytics-grafana", hours: 9 },
  { ago: 3 * DAY + 11 * HOUR, name: "mailpit", hours: 14 },
  { ago: 2 * DAY, name: "docs-site", hours: 5 },
  { ago: 2 * DAY, name: "docs-search", hours: 5 },
  { ago: DAY + 9 * HOUR, name: "shop-web", hours: 8 },
]
const testIdles = [
  { ago: 4 * DAY + 3 * HOUR, text: "test-mongo-1", hours: 6 },
  { ago: 2 * DAY + 6 * HOUR, text: "test-mongo-1 and test-mongo-2", hours: 3 },
  { ago: 2 * HOUR, text: "test-mongo-1 and test-mongo-2", hours: 2 },
]

const names = (list: string[]) => (list.length < 3 ? list.join(" and ") : `${list.length} containers`)

// together: what stops at the same moment is one run.
const together = (list: typeof idles): Did[] => [...new Set(list.map((i) => i.ago))].map((at) => ({ at: ago(at), text: `Stop ${names(list.filter((i) => i.ago === at).map((i) => i.name))}` }))

// dryRun is what a rule would have done in the last 7 days.
export function dryRun(kind: Kind, s: Settings, list: Container[]): Did[] {
  const known = list.length ? list : allContainers
  const free = inTarget(known, s.target).filter((c) => !c.protected)
  const isIn = (name: string) => (stops(kind, s) ? free : inTarget(known, s.target)).some((c) => c.name === name)
  if (kind === "schedule") {
    if (!free.length || !s.stopAt) return []
    const out: Did[] = []
    for (let back = 7; back >= 0; back--) {
      const d = new Date(ago(back * DAY))
      const weekend = d.getDay() === 0 || d.getDay() === 6
      if ((s.days === "weekdays" && weekend) || (s.days === "weekends" && !weekend)) continue
      const [h, m] = s.stopAt.split(":").map(Number)
      const at = d.setHours(h, m, 0, 0)
      if (at < ago(7 * DAY) || at > ago(0)) continue
      out.push({ at, text: `Stop ${names(free.map((c) => c.name))}${s.startAt ? ` until ${hour(s.startAt)}` : ""}` })
    }
    return out.reverse()
  }
  if (kind === "repair") return s.only && !within(outage.at, s.from, s.to) ? [] : [{ at: outage.at + 30_000, text: s.restart ? "Try the gentle fix, then offer a restart with a countdown" : "Try the gentle fix" }]
  const found: Did[] =
    kind === "threshold"
      ? peaks
          .filter((p) => p.measure === s.measure && p.percent >= s.percent && p.minutes >= s.minutes && isIn(p.name))
          .map((p) => ({ at: ago(p.ago), text: `${{ tell: "Tell you about", restart: "Restart", stop: "Stop", limit: "Limit" }[s.act]} ${p.name}: ${p.percent}% for ${p.minutes} min` }))
      : kind === "idle"
        ? together(idles.filter((i) => i.hours >= s.hours && isIn(i.name)))
        : [...testIdles.filter((t) => t.hours >= s.hours).map((t) => ({ at: ago(t.ago), text: `Stop ${t.text}: no activity` })), ...(s.lowMemory ? [{ at: ago(DAY + 2 * HOUR + 31 * MIN), text: "Stop 3 test containers: memory was low" }] : [])]
  // The cooldown is per container, so two at the same time both count.
  const last = new Map<string, number>()
  return found
    .sort((a, b) => a.at - b.at)
    .filter((d) => {
      const before = last.get(d.text.split(":")[0])
      if (before !== undefined && d.at - before < s.cooldown * MIN) return false
      last.set(d.text.split(":")[0], d.at)
      return true
    })
    .reverse()
}

function within(at: number, from: string, to: string): boolean {
  const d = new Date(at)
  const t = `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`
  return from <= to ? t >= from && t < to : t >= from || t < to
}

const nights: Settings = { ...defaults, target: "shop" }
export const rules = remember<Rule[]>([
  { id: "shop-nights", kind: "schedule", on: true, settings: nights, log: dryRun("schedule", nights, allContainers).map((d) => ({ at: d.at, text: "Stopped shop-web, shop-api and shop-worker" })) },
  { id: "vector-memory", kind: "threshold", on: true, settings: { ...defaults, target: "analytics-vector" }, log: [{ at: ago(4 * DAY + 12 * MIN), text: "Told you: analytics-vector used 84% of its memory for 6 min" }] },
  { id: "docs-idle", kind: "idle", on: true, settings: { ...defaults, target: "docs", hours: 4 }, log: [{ at: ago(2 * DAY), text: "Stopped docs-site and docs-search" }] },
  { id: "tests", kind: "tests", on: false, builtIn: true, settings: { ...defaults }, log: [] },
  { id: "repair", kind: "repair", on: false, builtIn: true, settings: { ...defaults }, log: [] },
])

// Without containers there are only the rules ferrybox comes with, and what
// was made here.
export const rulesFor = (list: Rule[], s: DockerState) => (s.demo === "empty" ? list.filter((r) => r.builtIn || r.made) : list)

export function changeRule(id: string, change: Partial<Rule>) {
  rules.set((list) => list.map((r) => (r.id === id ? { ...r, ...change } : r)))
}

// waits is why no rule about containers does anything now.
export const waits = (s: DockerState) => (s.demo === "stopped" ? "Rules wait while Docker is turned off." : s.demo === "unreachable" || s.demo === "fault" ? "Rules about containers are paused until Docker answers again." : undefined)

export const lastTime = (r: Rule, now: number) => (r.log[0] ? clock(r.log[0].at, now) : undefined)

// "Don't restart": who asked for it, why, and when it ends by itself.
export type Hold = { id: string; who: string; why: string; until: number }
export const holds = remember<Hold[]>([{ id: "h1", who: "Claude Code, session in shop", why: "Running the shop tests against shop-postgres", until: ago(-24 * MIN) }])
export const holdsFor = (list: Hold[], s: DockerState) => (s.demo === "normal" || s.demo === "unreachable" ? list : list.filter((h) => h.who === "You"))
