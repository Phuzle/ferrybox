// Docker's alerts as the daemon has them (internal/docker/alerts.go), and
// what the pages say about them. No React in here (bun test drives this).

import { request } from "@/lib/api"
import { clock } from "@/lib/chart"
import { GB, MB, size, type Look } from "@/lib/docker"
import { cleanupPath, colimaPath, containerPath, type Container, type DockerHealth } from "@/lib/docker-api"
import { atPlace, pageAt } from "@/lib/docker-place"
import { formatUptime, plural, sentence, timeAgo } from "@/lib/format"
import { buildPath } from "@/lib/paths"
import { queryCache } from "@/lib/query"
import { byTone, type Tone } from "@/lib/tone"

export type AlertKind = "connection" | "low-memory" | "oom" | "crash-loop" | "health" | "disk" | "logs" | "busy"

/** What ferrybox can do about it. */
export type AlertFix = { do: "limits" | "restart" | "logs" | "cleanup" | "rules" | "repair"; container?: string }

export type DockerAlert = {
  id: number
  kind: AlertKind
  tone: "bad" | "warn"
  /** Told in quiet hours too, if the settings say so. */
  urgent: boolean
  /** Absent when it is about Docker as a whole. */
  container?: string
  title: string
  body: string
  at: string
  ended: string | null
  told: boolean
  snoozed: { until?: string; always?: boolean } | null
  /** Docker does not answer, so nobody knows whether it goes on. */
  waiting?: boolean
  fix: AlertFix | null
}

export type AlertList = { health: DockerHealth; open: DockerAlert[]; ended: DockerAlert[]; ended_total: number; waiting: number }

export type AlertStep = { at: string; text: string; guess?: boolean }
export type AlertChart = { metric: "memory" | "cpu"; container?: string; from: string; step: number; values: (number | null)[]; level?: number }
export type AlertTodo = { text: string; why?: string; fix: AlertFix | null; command?: string }

export type AlertDetail = DockerAlert & {
  chart: AlertChart | null
  steps: AlertStep[]
  facts: { label: string; text: string }[]
  /** Whether the kernel's own log could be read. */
  kernel?: "read" | "unread"
  killed: { at: string; process: string; pid: number; container?: string; memory: number; gone?: boolean }[]
  growing: { container: string; from: number; to: number; since: string; until: string; limit?: number }[]
  possibly: { container: string; at: string; seconds: number; exit: number }[]
  output: { title: string; text: string } | null
  todo: AlertTodo[]
}

export type AlertSettings = {
  kinds: Record<AlertKind, boolean>
  quiet: { on: boolean; from: string; to: string; urgent: boolean }
  muted: { kind: AlertKind; container: string }[]
}

const base = "/v1/docker/alerts"
const own = (id: string | number, what = "") => `${base}/${encodeURIComponent(id)}${what}`

// alertKeys and alertApi are those of one place (lib/docker-place).
export const alertKeys = (at: string) => ({
  list: atPlace(at, base),
  more: (ended: number) => atPlace(at, `${base}?ended=${ended}`),
  one: (id: string | number) => atPlace(at, own(id)),
  settings: atPlace(at, `${base}/settings`),
})

// alertsChanged are the keys to ask again after something was done, of every
// place: only what is on screen is asked now.
export const alertsChanged = [base]

export const alertApi = (at: string) => ({
  snooze: (id: number, how: "1h" | "tomorrow" | "always") => request<DockerAlert>("POST", atPlace(at, own(id, "/snooze")), { for: how }),
  wake: (id: number) => request<DockerAlert>("POST", atPlace(at, own(id, "/wake"))),
  save: (s: AlertSettings) => request<AlertSettings>("PUT", alertKeys(at).settings, s),
})

export const alertsPath = "/docker/alerts"
export const alertPath = (id: number, at = "") => atPlace(at, buildPath("/docker/alerts/:id", { id: String(id) }))

// dockerAlertTitle is what the breadcrumb and the tab say.
export const dockerAlertTitle = (id: string): string => queryCache.state<AlertDetail>(alertKeys(pageAt()).one(id)).data?.title ?? "What happened"

export const alertKinds: { id: AlertKind; title: string; text: string }[] = [
  { id: "connection", title: "Docker can't be reached", text: "This computer lost its connection to Docker." },
  { id: "low-memory", title: "Memory is running low", text: "Docker has little memory left for all containers together." },
  { id: "oom", title: "Something was ended for memory", text: "Docker ran out of memory, or a container hit its own limit." },
  { id: "crash-loop", title: "A container keeps restarting", text: "More than 5 times in 10 minutes." },
  { id: "health", title: "A health check fails", text: "Docker calls the container unhealthy." },
  { id: "disk", title: "Disk space is running low", text: "Less than 10% left for Docker." },
  { id: "logs", title: "A log is large", text: "More than 1 GB." },
  { id: "busy", title: "A container is busy for long", text: "Over 80% of its CPU or memory for 15 minutes." },
]
// kindsAt are the same in the words of a server.
export const kindsAt = (at: string) => (at ? alertKinds.map((k) => (k.id === "connection" ? { ...k, title: `${at} can't be reached`, text: "ferrybox lost its connection to it, or its Docker does not answer." } : k)) : alertKinds)
export const kindTitle = (id: AlertKind) => alertKinds.find((k) => k.id === id)?.title ?? id

const week = 7 * 86_400_000
// withKills counts how often a container hit its memory limit, where the
// daemon does not say: each alert about it is one time at least.
export function withKills(all: Container[], list: AlertList | undefined, now = Date.now()): Container[] {
  const hits = [...(list?.open ?? []), ...(list?.ended ?? [])].filter((a) => a.kind === "oom" && a.container && now - Date.parse(a.at) < week)
  if (!hits.length) return all
  return all.map((c) => {
    const n = hits.filter((a) => a.container === c.name).length
    return c.mem_kills === undefined && n ? { ...c, mem_kills: n } : c
  })
}

// stateOf is an alert's state: what is broken without being urgent has its
// own word.
export function stateOf(a: DockerAlert): { tone: Tone; word: string } {
  if (a.ended) return { tone: "idle", word: "Over" }
  if (a.waiting) return { tone: "idle", word: "Not known" }
  return { tone: a.tone, word: a.urgent ? "Urgent" : a.tone === "bad" ? "Broken" : "Needs a look" }
}

export const lasted = (a: DockerAlert) => (a.ended ? formatUptime((Date.parse(a.ended) - Date.parse(a.at)) / 1000) : "")

// whenText is when it was, for the line under its title.
export const whenText = (a: DockerAlert, now = Date.now()) => sentence(a.ended ? `${clock(Date.parse(a.at), now)}, for ${lasted(a)}` : `started ${timeAgo(a.at, now)}`)

export function snoozeText(a: DockerAlert, now = Date.now()): string {
  if (a.snoozed?.always) return a.container ? `Never told for ${a.container}` : "Never told"
  return a.snoozed?.until ? `Until ${clock(Date.parse(a.snoozed.until), now)}` : ""
}

export const wakeWord = (a: DockerAlert) => (a.snoozed?.always ? "Tell again" : "End the snooze")

// quietText is the quiet hours in one line, when there are some.
export const quietText = (s: AlertSettings | undefined) => (s?.quiet.on ? `Quiet from ${s.quiet.from} to ${s.quiet.to}${s.quiet.urgent ? ", except for urgent ones" : ""}.` : undefined)

// What the overview sees by itself, and the kinds of alerts that say it too.
const sameAs: Record<string, AlertKind[]> = {
  restarting: ["crash-loop"],
  unhealthy: ["health"],
  memory: ["busy", "oom"],
  kills: ["oom"],
  log: ["logs"],
  disk: ["disk"],
}

// withAlerts puts the open alerts in place of what the overview sees by
// itself, so that nothing is said twice. What is snoozed is left out in both.
// That Docker can't be reached stands above the page already.
export function withAlerts(looks: Look[], open: DockerAlert[] | undefined, at = ""): Look[] {
  const alerts = (open ?? []).filter((a) => a.kind !== "connection" && !a.waiting)
  const said = (l: Look) => {
    const at = l.id.indexOf(":")
    const what = at < 0 ? l.id : l.id.slice(0, at)
    const name = at < 0 ? undefined : l.id.slice(at + 1)
    return alerts.some((a) => a.container === name && sameAs[what]?.includes(a.kind))
  }
  return [
    ...alerts.filter((a) => !a.snoozed).map((a): Look => ({ id: `alert:${a.id}`, tone: a.tone, title: a.title, body: a.body, href: alertPath(a.id, at) })),
    ...looks.filter((l) => !said(l)),
  ].sort((a, b) => byTone(a.tone, b.tone))
}

// fixLink is where a fix is, for those that are on another page.
export function fixLink(f: AlertFix, at = ""): { label: string; href: string } | undefined {
  switch (f.do) {
    case "logs":
      return f.container ? { label: "See the log", href: containerPath(f.container, at, "logs") } : undefined
    case "cleanup":
      return { label: "See what can go", href: atPlace(at, cleanupPath) }
    case "rules":
      return { label: "See the rules", href: atPlace(at, "/docker/rules") }
    case "repair":
      // The line at the top of every page connects to a server again.
      return at ? undefined : { label: "See Colima", href: colimaPath }
    default:
      return undefined
  }
}

// growthText is how fast a container grew.
export function growthText(g: AlertDetail["growing"][number]): { amount: string; time: string; limit: string } {
  return {
    amount: `${size(g.from)} to ${size(g.to)}`,
    time: `in ${formatUptime((Date.parse(g.until) - Date.parse(g.since)) / 1000)}`,
    limit: g.limit ? `Its limit is ${size(g.limit)}` : "It has no limit",
  }
}

export const possiblyText = (p: AlertDetail["possibly"][number]) => `ended ${p.seconds < 1 ? "at the same moment" : `${plural(p.seconds, "second")} later`} with exit code ${p.exit}`

// chartOf is what a chart draws, in the unit that gives its scale round steps.
export function chartOf(c: AlertChart) {
  const most = Math.max(c.level ?? 0, ...c.values.map((v) => v ?? 0))
  const [unit, by] = c.metric === "cpu" ? (["%", 1] as const) : most >= GB ? (["GB", GB] as const) : (["MB", MB] as const)
  const from = Date.parse(c.from)
  const what = c.metric === "cpu" ? "CPU" : "Memory"
  return {
    title: c.container ? `${what} of ${c.container}` : `${what} in use`,
    values: c.values.map((v) => (v === null ? null : v / by)),
    from,
    to: from + Math.max(1, c.values.length - 1) * c.step * 1000,
    format: (v: number) => (c.metric === "cpu" ? `${Math.round(v)}%` : size(v * by)),
    tick: (v: number) => (c.metric === "cpu" ? `${v}%` : `${Number(v.toFixed(2))} ${unit}`),
    level: c.level ? { value: c.level / by, label: c.container ? "Its limit" : "All there is" } : undefined,
  }
}
