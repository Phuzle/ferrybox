// Monitoring as the daemon has it (internal/monitor): the servers whose
// figures are collected, and what the pages say about them. Everything a
// server sends is data, and any figure may be missing. No React in here (bun
// test drives this).

import { ApiError, confirmFirst, request } from "@/lib/api"
import type { Mark, Span, Values } from "@/lib/chart"
import { MB, nameList, size } from "@/lib/docker"
import type { HistoryRange } from "@/lib/docker-api"
import { formatUptime, plural, timeAgo } from "@/lib/format"
import { buildPath, withSearch } from "@/lib/paths"
import { errorCode } from "@/lib/sync"
import type { Tone } from "@/lib/tone"
import { visibleText } from "@/lib/untrusted"

export type MonitorState = "off" | "starting" | "ok" | "quiet" | "password" | "stopped" | "outdated" | "left"

// MonitorOther is another ferrybox that monitors the same server: who it logs
// in as, and when it last came. old: a version that shares its rules with
// others of its kind, so it may be several.
export type MonitorOther = { user?: string; seen: string | null; old?: boolean }

export type MonitorDisk = { mount: string; size: number; used: number; per_day?: number | null; full_in_days?: number | null }
export type MonitorNow = {
  at?: string
  cpu?: number
  load?: number
  memory?: number
  memory_total?: number
  swap?: number
  swap_total?: number
  disks?: MonitorDisk[] | null
  read?: number
  write?: number
  net_in?: number
  net_out?: number
}
export type MonitorContainer = { name: string; cpu?: number; memory?: number; limit?: number; kills?: number; running?: boolean }

export type MonitorHost = {
  host: string
  state: MonitorState
  since?: string
  off?: string | null
  heard?: string | null
  os?: string
  cores?: number
  version?: string
  outdated?: boolean
  latest?: string
  encrypted?: boolean
  health?: boolean
  own?: { cpu: number; memory: number; disk: number } | null
  now?: MonitorNow | null
  containers?: MonitorContainer[] | null
  reason?: string
  code?: string
  fix?: string
  others?: MonitorOther[] | null
  job?: boolean
}
export type MonitorList = { hosts: MonitorHost[] }

export type MonitorCheck = {
  can: boolean
  code?: string
  reason?: string
  os?: string
  arch?: string
  root?: "root" | "free" | "password" | "none"
  user?: string
  docker?: boolean
  // What is there already: its version, and the part for health checks.
  installed?: string
  health?: boolean
  others?: MonitorOther[] | null
  // joins: the program there stays as it is, and only takes your rules too.
  joins?: boolean
  size?: number
  files?: { path: string; what: string }[] | null
}

export type JobStep = { id: string; text: string; state: "waiting" | "running" | "done" | "failed" }
export type MonitorJob = {
  id: string
  kind: "on" | "off" | "update"
  steps: JobStep[] | null
  state: "running" | "done" | "failed"
  error?: string
  code?: string
  prompt?: { id: string } | null
}

export type MonitorHistory = { from: string; step: number } & Partial<Record<Series, Values | null>>
type Series = "cpu" | "load" | "memory" | "swap" | "disk" | "read" | "write" | "net_in" | "net_out"

export type MonitorEvent = {
  id: string | number
  kind: string
  at: string
  ended?: string | null
  open?: boolean
  times?: string[] | null
  container?: string
  containers?: string[] | null
  limit?: number
  bytes?: number
  clean?: boolean
}

const base = "/v1/monitor"
const own = (host: string, what = "") => `${base}/${encodeURIComponent(host)}${what}`

export const monitorKeys = {
  list: base,
  // watch: a page shows it, so the figures come every 15 seconds.
  watched: (host: string) => own(host, "?watch=1"),
  check: (host: string) => own(host, "/check"),
  job: (host: string) => own(host, "/job"),
  history: (host: string, range: HistoryRange, container?: string) => withSearch(own(host, "/history"), { range, container }),
  events: (host: string, range: HistoryRange) => own(host, `/events?range=${range}`),
}
export const monitorChanged = [base]

export const monitorApi = {
  // health left out: that part stays as it is there.
  on: (host: string, health?: boolean) => request<MonitorJob>("POST", own(host), { health }),
  // off: the dialog that calls it is the question, so its yes is passed on.
  // forget removes it only here, everyone also takes it from the others.
  off: async (host: string, keep: boolean, how?: "forget" | "everyone"): Promise<MonitorJob> => {
    const path = withSearch(own(host), { history: keep ? "keep" : "remove", ...(how && { [how]: "1" }) })
    const r = await confirmFirst<MonitorJob>("DELETE", path)
    return "done" in r ? r.done : request<MonitorJob>("DELETE", withSearch(path.split("?")[0], { confirm: r.confirm.confirm }, path.split("?")[1]))
  },
  collect: (host: string) => request<MonitorHost>("POST", own(host, "/collect")),
}

export const usagePath = (host: string, more: { range?: HistoryRange; container?: string } = {}) => withSearch(buildPath("/ssh/hosts/:name", { name: host }), { tab: "usage", ...more })

// notMonitored: the daemon knows the route, and nothing of this host.
export const notMonitored = (e: unknown) => e instanceof ApiError && e.status === 404 && !!errorCode(e)

// timeOf is a time the daemon sent, in ms; Go's empty time is none.
export function timeOf(iso: string | null | undefined): number | undefined {
  const t = iso ? Date.parse(iso) : NaN
  return t > 0 ? t : undefined
}

export const monitored = (h: MonitorHost | undefined): h is MonitorHost => !!h && h.state !== "off"

// fresh: the figures are from now.
export const fresh = (h: MonitorHost) => h.state === "ok" || h.state === "outdated" || h.state === "left"

const stateWords: Record<MonitorState, { tone: Tone; word: string }> = {
  off: { tone: "idle", word: "Off" },
  starting: { tone: "ok", word: "Just switched on" },
  ok: { tone: "ok", word: "On" },
  quiet: { tone: "warn", word: "Does not answer" },
  password: { tone: "warn", word: "Waits for your key" },
  stopped: { tone: "bad", word: "The probe has stopped" },
  outdated: { tone: "warn", word: "The probe is too old" },
  left: { tone: "warn", word: "Does not take your rules" },
}

// monitorWords is its state in a word or two.
export const monitorWords = (m: MonitorHost): { tone: Tone; word: string } =>
  m.state === "stopped" && m.code === "missing" ? { tone: "bad", word: "The probe is gone" } : (stateWords[m.state] ?? { tone: "idle", word: "Not known" })

// ---- who else

const ferryboxes = (n: number) => plural(n, "other ferrybox", "other ferryboxes")

// othersCount is "1 other ferrybox"; undefined when there is none.
export const othersCount = (list: MonitorOther[] | null | undefined): string | undefined => (list?.length ? ferryboxes(list.length) : undefined)

// otherText is one of them: who, when it last came (after came), and if it is
// old. What is not known is left out.
export function otherText(o: MonitorOther, now: number, came = ""): string {
  const seen = timeOf(o.seen)
  return [o.user && visibleText(o.user), seen !== undefined && `${came}${timeAgo(o.seen!, now)}`, o.old && "an older version"].filter(Boolean).join(", ")
}

// othersText is all of them in a line; undefined when there is none.
export function othersText(list: MonitorOther[] | null | undefined, now: number): string | undefined {
  const count = othersCount(list)
  if (!list || !count) return undefined
  const old = list.filter((o) => o.old).length
  const more = list.length === 1 ? otherText(list[0], now) : old ? `${old} of them with an older version` : ""
  return `Also monitored by ${count}${more && ` (${more})`}`
}

// ---- how full

export const share = (part: number | undefined, whole: number | undefined): number | undefined => (part === undefined || !whole ? undefined : Math.round((part / whole) * 100))

export const diskFull = (d: MonitorDisk) => share(d.used, d.size) ?? 0

// diskTone is by how full it is, or how soon it will be.
export function diskTone(d: MonitorDisk): Tone {
  const p = diskFull(d)
  const days = d.full_in_days ?? Infinity
  return p >= 90 || days <= 3 ? "bad" : p >= 85 || days <= 14 ? "warn" : "ok"
}

export const mainDisk = (h: MonitorHost): MonitorDisk | undefined => h.now?.disks?.find((d) => d.mount === "/") ?? h.now?.disks?.[0]
export const otherDisks = (h: MonitorHost): MonitorDisk[] => (h.now?.disks ?? []).filter((d) => d !== mainDisk(h))

export const days = (n: number) => (n < 1 ? "less than a day" : `about ${plural(Math.round(n), "day")}`)

const diskName = (d: MonitorDisk) => (d.mount === "/" ? "Disk" : `Disk ${visibleText(d.mount)}`)

// diskTitle is what is wrong with it: how full, or how soon.
export function diskTitle(d: MonitorDisk): string {
  const soon = d.full_in_days ?? Infinity
  return diskFull(d) < 90 && soon <= 14 ? `${diskName(d)} full in ${days(soon)}` : `${diskName(d)} ${diskFull(d)}% full`
}

export function diskText(d: MonitorDisk): string {
  const free = d.size - d.used
  const left = free > 0 ? `${size(free)} left` : "Nothing left"
  if (!d.per_day || d.per_day <= 0) return `${left}.`
  const soon = diskFull(d) >= 90 && d.full_in_days ? ` Full in ${days(d.full_in_days)}.` : ""
  return `${left}, and it gains ${size(d.per_day)} a day.${soon}`
}

export const rate = (n: number) => (n >= MB ? `${(n / MB).toFixed(n >= 10 * MB ? 0 : 1)} MB/s` : `${Math.max(0, Math.round(n / 1024))} KB/s`)

// usesOf are the three figures of the hosts list; undefined where nobody
// measured.
export function usesOf(h: MonitorHost): { name: string; value?: number; tone: Tone }[] {
  const n = h.now ?? {}
  const cpu = n.cpu === undefined ? undefined : Math.round(n.cpu)
  const memory = share(n.memory, n.memory_total)
  const fullest = [...(n.disks ?? [])].sort((a, b) => diskFull(b) - diskFull(a))[0] as MonitorDisk | undefined
  const disk = fullest && diskFull(fullest)
  return [
    { name: "CPU", value: cpu, tone: (cpu ?? 0) >= 90 ? "bad" : "ok" },
    { name: "Memory", value: memory, tone: (memory ?? 0) >= 92 ? "bad" : "ok" },
    // Only how full it is: how soon it will be is on its page.
    { name: "Disk", value: disk, tone: (disk ?? 0) >= 90 ? "bad" : (disk ?? 0) >= 85 ? "warn" : "ok" },
  ]
}

// ---- charts

export type Metric = "cpu" | "load" | "memory" | "swap" | "disk" | "io" | "net"

const parts: Record<Metric, [Series, Series?]> = { cpu: ["cpu"], load: ["load"], memory: ["memory"], swap: ["swap"], disk: ["disk"], io: ["read", "write"], net: ["net_in", "net_out"] }

export type Drawn = { from: number; to: number; values: Values; second?: Values }

// seriesOf is one metric of a history; empty when there is none.
export function seriesOf(h: MonitorHistory | undefined, metric: Metric): Drawn {
  const [a, b] = parts[metric]
  const values = h?.[a] ?? []
  const from = timeOf(h?.from) ?? 0
  return { from, to: from + Math.max(1, values.length - 1) * (h?.step || 1) * 1000, values, second: b && (h?.[b] ?? undefined) }
}

// ---- what happened

export type Moment = { id: string; tone: Tone; title: string; text?: string; at: number; all: number[]; on: Metric[] | "all"; span?: Span; container?: string }

const short = 2 * 60_000

// momentOf is one event in words; undefined for one this dashboard does not
// know, or that says nothing.
export function momentOf(e: MonitorEvent, now: number): Moment | undefined {
  const at = timeOf(e.at)
  if (at === undefined) return undefined
  const ended = timeOf(e.ended)
  const all = (e.times ?? []).flatMap((t) => timeOf(t) ?? [])
  const times = all.length > 1 ? all : [at]
  const long = (ended ?? now) - at
  const lasted = formatUptime(long / 1000)
  const name = e.container ? visibleText(e.container) : ""
  const often = times.length > 1 ? ` ${times.length} times` : ""
  const about = { id: `${e.kind}:${e.id}`, at: Math.max(...times), all: times }
  const span = (kind: Span["kind"], text: string): Span => ({ from: at, to: ended ?? now, kind, text })
  switch (e.kind) {
    case "boot":
      return long > short && ended !== undefined
        ? { ...about, all: [], on: "all", tone: "warn", title: `The server was off for ${lasted}`, text: e.clean ? "It was shut down. Nobody measured in that time." : "It was not shut down in order: it crashed, or lost its power.", span: span("hole", "Turned off") }
        : { ...about, on: "all", tone: e.clean === false ? "warn" : "idle", title: "The server restarted", text: e.clean === false ? "It was not shut down in order: it crashed, or lost its power." : undefined }
    case "start":
      return { ...about, on: [], tone: "idle", title: `The probe started again${often}`, text: "The server itself went on running." }
    case "oom":
      return {
        ...about,
        on: ["memory", "swap"],
        tone: "bad",
        title: `${name || "A program"} was ended for lack of memory${often}`,
        text: e.limit ? `It reached its own limit of ${size(e.limit)}.` : "The server had no memory left.",
        container: e.container,
      }
    case "new":
      return { ...about, on: ["cpu", "load"], tone: "idle", title: `${name || "A container"} is new${often && ","}${often}` }
    case "gone":
      return { ...about, on: ["cpu", "load"], tone: "idle", title: `${name || "A container"} was removed${often}` }
    case "replaced": {
      const names = (e.containers?.length ? e.containers : [e.container ?? ""]).filter(Boolean).map(visibleText)
      return { ...about, on: ["cpu", "load"], tone: "idle", title: `${names.length > 4 ? plural(names.length, "container") : nameList(names) || "Containers"} ${names.length === 1 ? "was" : "were"} replaced${often}`, text: names.length > 1 ? "New containers with the same names, as after a release." : "A new container with the same name, as after a release." }
    }
    case "unhealthy":
      return { ...about, on: [], tone: "warn", title: `The health check of ${name || "a container"} failed${often}`, text: ended !== undefined ? `For ${lasted}.` : undefined, container: e.container }
    case "healthy":
      return { ...about, on: [], tone: "ok", title: `${name || "A container"} is healthy again`, container: e.container }
    case "clock":
      return { ...about, on: [], tone: "idle", title: `The server's clock jumped${often}`, text: "ferrybox puts the times right." }
    case "disk_freed":
      return { ...about, on: ["disk"], tone: "ok", title: e.bytes ? `${size(e.bytes)} were freed on the disk` : "Space was freed on the disk" }
    case "silent":
      return ended === undefined
        ? { ...about, all: [], on: "all", tone: "warn", title: "The server does not answer", text: "What it measures meanwhile comes when it answers again.", span: span("hole", "Not collected yet") }
        : { ...about, all: [], on: "all", tone: "warn", title: `The server did not answer for ${lasted}`, span: span("hole", "No answer") }
    case "later":
      return { ...about, all: [], on: "all", tone: "idle", title: `Out of reach for ${lasted}, nothing lost`, text: "The probe went on measuring. ferrybox collected it when the server answered again.", span: span("later", "Collected later") }
    case "stopped":
      return { ...about, all: [], on: "all", tone: ended === undefined ? "bad" : "warn", title: ended === undefined ? "The probe stopped" : `The probe did not run for ${lasted}`, text: "The server itself went on running. Nobody measured there.", span: span("hole", "Not measured") }
    default:
      return undefined
  }
}

export const momentsOf = (events: MonitorEvent[] | null | undefined, now: number): Moment[] => (events ?? []).flatMap((e) => momentOf(e, now) ?? []).sort((a, b) => b.at - a.at)

export const marksOf = (list: Moment[], metric: Metric): Mark[] => list.filter((m) => m.on === "all" || m.on.includes(metric)).flatMap((m) => m.all.map((at) => ({ at, tone: m.tone, text: m.container ? `${visibleText(m.container)} was ended for memory` : m.title })))
export const spansOf = (list: Moment[]): Span[] => list.flatMap((m) => m.span ?? [])

// ---- why it cannot run there

export type CannotRun = { title: string; text: string; command?: string }

// cannotRun is what a look at a server found in the way. The daemon's own
// reason stands in it.
export const cannotRun: Record<string, string> = {
  no_systemd: "ferrybox uses systemd to start the program and to hold it to its limits, and does not install it without them.",
  os: "It runs on Ubuntu 22.04 and newer, Debian 12 and newer, and others with systemd.",
  arch: "The program is made for Intel, AMD and ARM processors with 64 bits.",
  old_kernel: "A newer version of the system there would do.",
  no_root: "Installing it needs root once. Log in as a user who may use sudo, then try again.",
  no_probe: "This is a build of ferrybox without the program. A released version has it.",
  same: "One server needs it only once.",
}
