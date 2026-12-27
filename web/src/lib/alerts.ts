// Alerts as the daemon has them (internal/alerts): of hosts, Docker and
// backups on one page, with the rules and the channels. No React in here (bun
// test drives this).

import { confirmFirst, request } from "@/lib/api"
import { registerCommandProvider, type CommandItem } from "@/lib/commands"
import { clock } from "@/lib/chart"
import type { DockerAlert } from "@/lib/docker-alerts"
import { formatUptime, plural, sentence, timeAgo } from "@/lib/format"
import { hostPath } from "@/lib/hosts"
import { diskFull, monitored, share, timeOf, usagePath, type MonitorHost } from "@/lib/monitor"
import { buildPath, withSearch } from "@/lib/paths"
import { isMac } from "@/lib/platform"
import { queryCache, type QueryCache } from "@/lib/query"
import { byTone, type Tone } from "@/lib/tone"
import { visibleText } from "@/lib/untrusted"
import { BellRingIcon } from "lucide-react"

export const thisMac = isMac ? "This Mac" : "This computer"
// hereWord is the same inside of a sentence.
export const hereWord = isMac ? "this Mac" : "this computer"

export type ChannelKind = "relay" | "slack" | "discord" | "ntfy" | "email" | "webhook" | "desktop"
export type Channel = {
  id: string
  kind: ChannelKind
  name: string
  // to is where it goes, in a few words; never a secret.
  to?: string
  last?: string | null
  failed?: { since?: string; why?: string; fix?: string; lost?: number } | null
  // ends is when its key does.
  ends?: string | null
  // shared: this Relay has no key for each server, so all have the same.
  shared?: boolean
  // no_phone: no phone has the topic yet.
  no_phone?: boolean
  mail?: { server: string; user: string; from: string; to: string } | null
}

export type AlertTold = { channel: string; at?: string | null; error?: string }
export type Alert = {
  id: string
  tone: "bad" | "warn"
  urgent?: boolean
  // where is the host's name; "" is this computer.
  where?: string
  title: string
  body?: string
  at: string
  ended?: string | null
  told?: AlertTold[] | null
  by?: "server" | "mac"
  kind?: string
  host?: string
  container?: string
  metric?: string
  fix?: { label: string; href: string } | null
  snoozed?: { until?: string | null; always?: boolean } | null
  waiting?: boolean
}
export type AlertDetail = Alert & { todo?: string[] | null; chart?: { metric: string; host: string; container?: string } | null }
export type AlertList = { open: Alert[] | null; ended: Alert[] | null; ended_total?: number }

export type Rule = {
  id: string
  kind: string
  by: "server" | "mac"
  value?: number
  minutes?: number
  days?: number
  hosts: "all" | string[]
  channels: string[] | null
  urgent?: boolean
  on: boolean
  last?: { at: string; host?: string } | null
}

export type Alerting = { quiet: { on: boolean; from: string; to: string }; silent: boolean; peers: boolean; sending?: Record<string, "ok" | "waiting" | "old" | "left"> | null }

// ChannelInput is what adds or changes a channel. A secret that is left out
// stays as it is.
export type ChannelInput = { kind: ChannelKind; name: string; url?: string; secret?: string; mail?: { server: string; user: string; from: string; to: string } }
export type TestResult = { mac?: { ok: boolean; error?: string } | null; hosts?: { host: string; ok: boolean; error?: string }[] | null }
export type RelayConnect = { id: string; url?: string; code?: string; state: "waiting" | "done" | "refused" | "expired" | "no_phone"; error?: string }

const base = "/v1/alerts"
const own = (id: string, what = "") => `${base}/${encodeURIComponent(id)}${what}`

export const alertsKeys = {
  list: base,
  more: (before: string) => withSearch(base, { ended_before: before }),
  one: (id: string) => own(id),
  rules: `${base}/rules`,
  channels: `${base}/channels`,
  settings: `${base}/settings`,
  connect: (id: string) => `${base}/channels/relay/connect/${encodeURIComponent(id)}`,
}
// alertsAll are the keys to ask again after something was done.
export const alertsAll = [base, "/v1/docker/alerts"]

const rule = (id: string) => `${alertsKeys.rules}/${encodeURIComponent(id)}`
const channel = (id: string, what = "") => `${alertsKeys.channels}/${encodeURIComponent(id)}${what}`
// removed passes the yes on that the page has asked for already.
async function removed(path: string) {
  const r = await confirmFirst<void>("DELETE", path)
  if ("confirm" in r) await request<void>("DELETE", `${path}?confirm=${encodeURIComponent(r.confirm.confirm)}`)
}

export const alertsApi = {
  snooze: (id: string, how: { hours: number } | { always: true }) => request<Alert | undefined>("POST", own(id, "/snooze"), how),
  wake: (id: string) => request<unknown>("DELETE", own(id, "/snooze")),
  addRule: (r: Omit<Rule, "id" | "last">) => request<Rule>("POST", alertsKeys.rules, r),
  saveRule: (r: Rule) => request<Rule>("PUT", rule(r.id), r),
  removeRule: (id: string) => removed(rule(id)),
  addChannel: (c: ChannelInput) => request<Channel>("POST", alertsKeys.channels, c),
  saveChannel: (id: string, c: ChannelInput) => request<Channel>("PUT", channel(id), c),
  removeChannel: (id: string) => removed(channel(id)),
  test: (id: string) => request<TestResult>("POST", channel(id, "/test")),
  save: (s: Alerting) => request<Alerting>("PUT", alertsKeys.settings, { quiet: s.quiet, silent: s.silent, peers: s.peers }),
  connect: () => request<RelayConnect>("POST", `${alertsKeys.channels}/relay/connect`),
}

// listOf is a list the daemon sent, by itself or under its name.
export const listOf = <T>(data: unknown, name: string): T[] => ((Array.isArray(data) ? data : (data as Record<string, unknown> | null)?.[name]) as T[] | null | undefined) ?? []

// ---- addresses

export const nowPath = "/alerts/now"
export const earlierPath = "/alerts/earlier"
export const rulesPath = "/alerts/rules"
export const channelsPath = "/alerts/channels"
export const alertPath = (id: string) => buildPath("/alerts/:id", { id })

// dockerId is the page's ID of one of Docker's alerts, and dockerPart what it
// is made of.
export const dockerId = (id: string | number, at = "") => `docker:${at}:${id}`
export function dockerPart(id: string): { at: string; id: string } | undefined {
  const m = /^docker:(.*):([^:]+)$/.exec(id)
  return m ? { at: m[1], id: m[2] } : undefined
}

// alertTitle is what the breadcrumb and the tab say.
export function alertTitle(id: string): string {
  const list = queryCache.state<AlertList>(alertsKeys.list).data
  const a = queryCache.state<Alert>(alertsKeys.one(id)).data ?? [...(list?.open ?? []), ...(list?.ended ?? [])].find((x) => x.id === id)
  if (a) return visibleText(a.title)
  const d = dockerPart(id)
  return (d && queryCache.state<DockerAlert>(withSearch(`/v1/docker/alerts/${encodeURIComponent(d.id)}`, { at: d.at })).data?.title) ?? "What happened"
}

// ---- one alert in words

export const whereOf = (a: Alert) => visibleText(a.where || a.host || thisMac)
export const isHere = (a: Alert) => !a.host && (!a.where || a.where === thisMac || a.where === "This Mac")
// wherePath is the page about where it is; nothing for this computer.
export const wherePath = (a: Alert): string | undefined => (isHere(a) ? undefined : a.by === "server" || a.id.startsWith("probe:") ? usagePath(a.host || a.where!) : hostPath(a.host || a.where!))

export function stateOf(a: Alert): { tone: Tone; word: string } {
  if (a.ended) return { tone: "idle", word: "Over" }
  if (a.waiting) return { tone: "idle", word: "Not known" }
  return { tone: a.tone, word: a.urgent ? "Urgent" : a.tone === "bad" ? "Broken" : "Needs a look" }
}

// lasted is how long it was; nothing for what has no length.
export function lasted(a: Alert): string {
  const s = ((timeOf(a.ended) ?? 0) - (timeOf(a.at) ?? 0)) / 1000
  return a.ended && s >= 1 ? formatUptime(s) : ""
}

export function whenText(a: Alert, now = Date.now()): string {
  if (!a.ended) return `Started ${timeAgo(a.at, now)}`
  const long = lasted(a)
  return `${sentence(clock(Date.parse(a.at), now))}${long && `, for ${long}`}`
}

export function snoozeText(a: Alert, now = Date.now()): string {
  if (a.snoozed?.always) return "Never told"
  const until = timeOf(a.snoozed?.until)
  return until ? `Until ${clock(until, now)}` : a.snoozed ? "Snoozed" : ""
}

// untilMorning is the hours to 08:00 tomorrow, for the snooze; at night, to
// the morning that comes.
export function untilMorning(now = new Date()): number {
  const to = new Date(now)
  if (now.getHours() >= 5) to.setDate(to.getDate() + 1)
  to.setHours(8, 0, 0, 0)
  return (to.getTime() - now.getTime()) / 3_600_000
}

export const loud = (l: AlertList | undefined): Alert[] => (l?.open ?? []).filter((a) => !a.snoozed).sort((a, b) => Number(!!a.waiting) - Number(!!b.waiting) || Number(!!b.urgent) - Number(!!a.urgent) || byTone(a.tone, b.tone) || Date.parse(b.at) - Date.parse(a.at))
// alertCount is the badge: what needs a look and can be looked at.
export const alertCount = (l: AlertList | undefined) => loud(l).filter((a) => !a.waiting).length

// ---- rules in words

export type RuleKind = { kind: string; by: "server" | "mac"; name: string; fresh: Pick<Rule, "value" | "minutes" | "days"> }
export const ruleKinds: RuleKind[] = [
  { kind: "disk", by: "server", name: "A disk is filling up", fresh: { value: 85, minutes: 10 } },
  { kind: "disk_soon", by: "server", name: "A disk will be full soon", fresh: { days: 14 } },
  { kind: "memory", by: "server", name: "Memory is low", fresh: { value: 92, minutes: 10 } },
  { kind: "cpu", by: "server", name: "The CPU is busy for long", fresh: { value: 90, minutes: 30 } },
  { kind: "oom", by: "server", name: "Something is ended for lack of memory", fresh: {} },
  { kind: "restart", by: "server", name: "The server restarts", fresh: {} },
  { kind: "container", by: "server", name: "A container is gone or keeps restarting", fresh: { value: 3, minutes: 10 } },
  { kind: "health", by: "server", name: "A container's health check fails", fresh: {} },
  { kind: "down", by: "mac", name: "A host does not answer", fresh: { minutes: 5 } },
  { kind: "backup", by: "mac", name: "A backup fails or is late", fresh: {} },
  { kind: "docker", by: "mac", name: "Docker or a container needs a look", fresh: {} },
]
export const newRule = (channels: string[]): Rule => ({ id: "", kind: "disk", by: "server", ...ruleKinds[0].fresh, hosts: "all", channels, urgent: false, on: true })

export function ruleText(r: Rule): string {
  const long = r.minutes ? ` for ${r.minutes} min` : ""
  switch (r.kind) {
    case "disk":
      return `Disk over ${r.value}%${long}`
    case "disk_soon":
      return `Disk will be full within ${plural(r.days ?? 0, "day")}`
    case "memory":
      return `Memory over ${r.value}%${long}`
    case "cpu":
      return `CPU over ${r.value}%${long}`
    case "oom":
      return "Something is ended for lack of memory"
    case "restart":
      return "The server restarted"
    case "container":
      return r.value ? `A container is gone, or restarts ${r.value} times in ${r.minutes} min` : `A container is gone${long}`
    case "down":
      return `A host does not answer${long}`
    case "backup":
      return "A backup fails or is late"
    case "health":
      return "A container's health check fails"
    case "peer":
      return `Another server does not answer${long}`
    default:
      return ruleKinds.find((k) => k.kind === r.kind)?.name ?? visibleText(r.kind)
  }
}

export function hostsText(r: Rule): string {
  if (r.kind === "backup") return "all backups"
  if (r.hosts === "all") return r.kind === "docker" ? "all places with Docker" : "all hosts"
  const names = r.hosts.map((h) => visibleText(h || thisMac))
  return names.length === 0 ? "no host" : names.length > 2 ? `${names.length} hosts` : names.join(" and ")
}

const counted: Record<string, true> = { disk: true, disk_soon: true, memory: true, cpu: true }
// matches are the servers such a rule would tell about by the figures of now;
// undefined for a rule that is not about figures.
export function matches(r: Rule, hosts: MonitorHost[] | undefined): string[] | undefined {
  if (!hosts || !counted[r.kind]) return undefined
  const over = r.value ?? 0
  return hosts
    .filter((h) => monitored(h) && (r.hosts === "all" || r.hosts.includes(h.host)))
    .flatMap((h) => {
      const name = visibleText(h.host)
      const p = (x: number | undefined) => (x !== undefined && x > over ? [`${name} (${x}%)`] : [])
      switch (r.kind) {
        case "disk":
          return p(Math.max(0, ...(h.now?.disks ?? []).map(diskFull)))
        case "disk_soon": {
          const soon = Math.min(Infinity, ...(h.now?.disks ?? []).map((d) => d.full_in_days ?? Infinity))
          return soon <= (r.days ?? 0) ? [`${name} (${plural(Math.max(1, Math.round(soon)), "day")})`] : []
        }
        case "memory":
          return p(share(h.now?.memory, h.now?.memory_total))
        default:
          return p(h.now?.cpu === undefined ? undefined : Math.round(h.now.cpu))
      }
    })
}

// ---- channels

export const channelName = (list: Channel[] | undefined, id: string) => visibleText(list?.find((c) => c.id === id)?.name || (id === "desktop" ? thisMac : id))
// aside from this computer's own notifications.
export const realChannels = (list: Channel[] | undefined) => (list ?? []).filter((c) => c.kind !== "desktop")

const day = 86_400_000
// keyEnds is what to say of a key that ends, from 14 days before.
export function keyEnds(c: Channel, now = Date.now()): { tone: Tone; text: string } | undefined {
  const at = timeOf(c.ends)
  if (at === undefined || at - now > 14 * day) return undefined
  return at <= now ? { tone: "bad", text: "Its key has ended, so nothing arrives any more." } : { tone: "warn", text: `Its key ends ${at - now < day ? "today or tomorrow" : `in ${plural(Math.round((at - now) / day), "day")}`}.` }
}

// quietText is the quiet hours on their button.
export const quietText = (s: Alerting | undefined) => (s?.quiet.on ? `Quiet ${s.quiet.from} to ${s.quiet.to}` : "Quiet hours")

// behind are the servers that do not have the newest rules yet.
export const behind = (s: Alerting | undefined, how: "waiting" | "old" | "left") => Object.entries(s?.sending ?? {}).filter(([, v]) => v === how).map(([h]) => h).sort()

// ---- the command box

export function alertCommands(cache: QueryCache): CommandItem[] {
  return loud(cache.state<AlertList>(alertsKeys.list).data).map((a) => ({ id: `alert:${a.id}`, group: "Alerts", label: visibleText(a.title), hint: whereOf(a), keywords: ["alert", "problem"], icon: BellRingIcon, href: alertPath(a.id) }))
}
registerCommandProvider("alerts", alertCommands)
