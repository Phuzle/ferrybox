// Docker's rules as the daemon has them (internal/docker/rules*.go), and what
// the pages work out from them. No React in here (bun test drives this).

import { request } from "@/lib/api"
import type { Container, DockerHealth, Machine } from "@/lib/docker-api"
import { atPlace } from "@/lib/docker-place"
import { buildPath } from "@/lib/paths"

export type RuleKind = "schedule" | "threshold" | "idle" | "tests" | "repair"
/** The kinds one can add: the others are built in. */
export type OwnKind = "schedule" | "threshold" | "idle"
export type Days = "daily" | "weekdays" | "weekends"
export type RuleDo = "tell" | "restart" | "stop" | "limit"

/** What a rule is told. A field that is not for its kind is an error. */
export type RuleSettings = {
  all?: boolean
  project?: string
  container?: string
  days?: Days
  stop_at?: string
  start_at?: string
  of?: "memory" | "cpu"
  percent?: number
  minutes?: number
  do?: RuleDo
  cores?: number
  hours?: number
  low_memory?: boolean
  cooldown?: number
  from?: string
  to?: string
}

export type Did = { at: string; result: "did" | "skipped" | "failed"; text: string }

export type Rule = {
  id: string
  kind: RuleKind
  on: boolean
  built_in: boolean
  /** The rule as a sentence. */
  text: string
  settings: RuleSettings
  /** The last time it did something. */
  last: Did | null
  /** What it stopped and will start again. */
  stopped: string[]
}
export type RuleDetail = Rule & { log: Did[] }
export type RuleList = { health: DockerHealth; rules: Rule[] }

export type RulePreview = {
  text: string
  from: string
  /** false: there is no history at all yet. */
  measured: boolean
  total: number
  runs: { at: string; text: string }[]
  spared: string[]
  note: string
}

const base = "/v1/docker/rules"
// ruleKeys and rulesApi are those of one place (lib/docker-place).
export const ruleKeys = (at: string) => ({ list: atPlace(at, base), rule: (id: string) => atPlace(at, `${base}/${encodeURIComponent(id)}`) })
export const rulesChanged = (key: string) => key.startsWith(base)

export const rulesApi = (at: string) => ({
  read: (id: string) => request<RuleDetail>("GET", ruleKeys(at).rule(id)),
  add: (kind: RuleKind, settings: RuleSettings, on = true) => request<RuleDetail>("POST", ruleKeys(at).list, { kind, settings, on }),
  change: (id: string, change: { on?: boolean; settings?: RuleSettings }) => request<RuleDetail>("PATCH", ruleKeys(at).rule(id), change),
  remove: (id: string) => request<void>("DELETE", ruleKeys(at).rule(id)),
  preview: (kind: RuleKind, settings: RuleSettings, signal?: AbortSignal) => request<RulePreview>("POST", atPlace(at, `${base}/preview`), { kind, settings }, { signal }),
  protect: (name: string, on: boolean) => request<{ name: string; protected: boolean }>("PUT", atPlace(at, `/v1/docker/containers/${encodeURIComponent(name)}/protected`), { protected: on }),
})

export const rulesPath = "/docker/rules"
export const rulePath = (id: string, at = "") => atPlace(at, buildPath("/docker/rules/:id", { id }))

// dockerRuleTitle is what the breadcrumb and the tab say. The rule's own
// sentence is the page's title: it is too long for either.
export const dockerRuleTitle = (id: string): string => (id === "repair" ? "Automatic repair" : id === "tests" ? "Test containers" : "Rule")

// ---- a rule while it is filled in

// Draft has the fields of every kind, so one keeps what was typed when one
// looks at another kind.
export type Draft = Required<Omit<RuleSettings, "all" | "project" | "container">> & { about: string }

export const everything = "all"
export const aboutProject = (name: string) => `project:${name}`
export const aboutContainer = (name: string) => `container:${name}`

const fresh: Draft = { about: everything, days: "weekdays", stop_at: "22:00", start_at: "06:00", of: "memory", percent: 80, minutes: 5, do: "tell", cores: 1, hours: 2, low_memory: false, cooldown: 30, from: "", to: "" }

export function draftOf(s?: RuleSettings): Draft {
  if (!s) return fresh
  const { all, project, container, ...rest } = s
  void all
  return { ...fresh, ...rest, start_at: s.start_at ?? (s.stop_at ? "" : fresh.start_at), about: project ? aboutProject(project) : container ? aboutContainer(container) : everything }
}

// settingsOf is what the daemon takes for a rule of this kind.
export function settingsOf(kind: RuleKind, d: Draft): RuleSettings {
  const cut = d.about.indexOf(":")
  const about: RuleSettings = cut < 0 ? { all: true } : { [d.about.slice(0, cut)]: d.about.slice(cut + 1) }
  const { cooldown } = d
  switch (kind) {
    case "schedule":
      return { ...about, days: d.days, stop_at: d.stop_at, ...(d.start_at && { start_at: d.start_at }) }
    case "threshold":
      return { ...about, of: d.of, percent: d.percent, minutes: d.minutes, do: d.do, ...(d.do === "limit" && { cores: d.cores }), cooldown }
    case "idle":
      return { ...about, hours: d.hours, cooldown }
    case "tests":
      return { hours: d.hours, ...(d.low_memory && { low_memory: true }), cooldown }
    case "repair":
      return d.from && d.to ? { from: d.from, to: d.to } : {}
  }
}

const inOrder = (s: RuleSettings) => JSON.stringify(Object.entries(s).filter(([, v]) => v !== "" && v !== false && v !== undefined).sort(([a], [b]) => a.localeCompare(b)))
export const sameSettings = (a: RuleSettings, b: RuleSettings) => inOrder(a) === inOrder(b)

// Only the CPU can be limited: less memory than it uses would end it.
export const withOf = (d: Draft, of: Draft["of"]): Partial<Draft> => ({ of, ...(of === "memory" && d.do === "limit" && { do: "tell" as const }) })

// wrong is why a rule cannot be saved as it is filled in.
export function wrong(kind: RuleKind, d: Draft, machine?: Machine): string | undefined {
  if (kind === "schedule" && d.start_at === d.stop_at) return "It can't stop and start at the same time."
  if (kind === "threshold" && d.do === "limit" && machine && d.cores >= machine.cpus) return `Docker's machine has ${machine.cpus} cores, so a limit has to be less.`
  if (kind === "repair" && d.from && d.from === d.to) return "These are the same time."
  return undefined
}

// ---- which containers

// isAbout: is c one of those the rule is about, protected or not?
export function isAbout(kind: RuleKind, s: RuleSettings, c: Container): boolean {
  if (kind === "repair") return false
  if (kind === "tests") return !!c.temporary
  return !!s.all || (!!s.project && c.project === s.project) || (!!s.container && c.name === s.container)
}

// touches: it stops, restarts or limits, which a protected one never is.
export const touches = (kind: RuleKind, s: RuleSettings) => kind !== "repair" && s.do !== "tell"

export type Spared = { names: string[]; all: boolean }

// sparedBy is what the rule leaves alone. all: nothing is left for it to do.
export function sparedBy(kind: RuleKind, s: RuleSettings, containers: Container[]): Spared {
  if (!touches(kind, s)) return { names: [], all: false }
  const about = containers.filter((c) => isAbout(kind, s, c))
  const names = about.filter((c) => c.protected).map((c) => c.name)
  return { names, all: kind !== "tests" && names.length > 0 && names.length === about.length }
}

// targetsOf is what a rule can be about.
export const targetsOf = (list: Container[]) => ({ projects: [...new Set(list.flatMap((c) => (c.project ? [c.project] : [])))].sort(), containers: list.map((c) => c.name).sort() })

// waiting is why no rule about containers does anything now.
export function waiting(health: DockerHealth | undefined): string | undefined {
  switch (health) {
    case "stopped":
      return "Rules about containers wait while Docker is turned off."
    case "unreachable":
    case "no_permission":
    case "fault":
      return "Rules about containers wait until Docker answers again."
    default:
      return undefined
  }
}

const week = 7 * 86_400_000
// ranText is how often a rule would have done something, in a sentence.
export function ranText(p: RulePreview, clock: (at: string) => string, now = Date.now()): string {
  if (!p.measured) return "ferrybox has not measured anything yet, so it can't say what this would have done."
  // An hour less is still the 7 days.
  const span = now - Date.parse(p.from) > week - 3_600_000 ? "In the last 7 days" : `Since ${clock(p.from)}, when ferrybox began to measure,`
  return p.total === 0 ? `${span} this would not have run.` : `${span} this would have run ${p.total === 1 ? "once" : `${p.total} times`}.`
}
