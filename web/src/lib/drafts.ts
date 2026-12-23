// A backup set up in the browser (T-98). The page only leaves a draft with
// the daemon; it is approved with a command in a terminal, so no web page
// can decide what ferrybox reads. Types, calls, and the form's checks.

import { request } from "@/lib/api"
import { withSearch } from "@/lib/paths"
import { connectionNameFor, isDatabase, loginProblem, noLogin, sourceProblem, targetProblem, timingProblem, type Connection, type DatabaseLogin, type PullJobForm, type PullSource, type Runtime, type SourceKind, type Timing } from "@/lib/pulls"
import { appNameProblem, wholeNumber } from "@/lib/sync"

export type Draft = {
  connection: { name: string; host: string }
  app: string
  runtime: Runtime
  target: string
  job: string
  sources: PullSource[]
  maxBytes: number
  schedule: Timing
  keepDays: number
  keepLast: number
}
export type DraftState = {
  id: string
  state: "waiting" | "approved" | "refused" | "failed" | "ended" | (string & {})
  created: string
  expires: string
  // Only while it waits.
  code?: string
  command?: string
  error?: string
  draft: Draft
}

const base = "/v1/sync/drafts"
export const draftKeys = { list: base, draft: (id: string) => `${base}/${encodeURIComponent(id)}` }
export const draftsApi = {
  create: (d: Draft) => request<DraftState>("POST", base, d),
  remove: (id: string) => request<unknown>("DELETE", draftKeys.draft(id)),
}

export const newBackupPath = "/sync/new"
export const draftPath = (id: string) => withSearch(newBackupPath, { draft: id })

// draftIs is what a draft is now: one that waits past its time has ended,
// which no event says.
export const draftIs = (d: Pick<DraftState, "state" | "expires">, now: number): string => (d.state === "waiting" && Date.parse(d.expires) <= now ? "ended" : d.state)

// draftNow is that for a page whose draft may be gone: "gone" when nobody can
// say how it ended, as after a restart. It may have been approved.
export const draftNow = (d: Pick<DraftState, "state" | "expires"> | undefined, gone: boolean, now: number): string => (!d || (gone && d.state === "waiting") ? "gone" : draftIs(d, now))

// ---- the form

export type Every = "hours" | "daily" | "weekly"
export type SetupForm = {
  // undefined: not picked yet; "" is this Mac.
  host?: string
  runtime: Runtime
  target: string
  app: string
  job: string
  sources: PullJobForm["sources"]
  login: DatabaseLogin
  every: Every
  at: string
  weekday: string
  keepDays: string
}

export function newSource(kind: SourceKind, taken: string[]): PullJobForm["sources"][number] {
  const first = kind === "folder" ? "files" : kind === "file" ? "file" : isDatabase(kind) ? kind : "db"
  let name = first
  for (let i = 2; taken.includes(name); i++) name = `${first}-${i}`
  return { kind, name, what: "" }
}

export const emptySetup = (): SetupForm => ({ runtime: "docker", target: "", app: "", job: "data", sources: [newSource("folder", [])], login: noLogin, every: "daily", at: "03:00", weekday: "sun", keepDays: "30" })

export const setupTiming = (f: SetupForm): Timing => ({ kind: f.every, ...(f.every === "hours" ? { hours: 6 } : { at: f.at }), ...(f.every === "weekly" && { weekday: f.weekday }), alertAfter: 0 })

export type SetupProblems = Partial<Record<"host" | "target" | "app" | "job" | "login" | "at" | "keepDays", string>> & { sources: (string | undefined)[] }

export function setupProblems(f: SetupForm): SetupProblems {
  const names = f.sources.map((s) => s.name)
  const days = wholeNumber(f.keepDays, 1, 36_500)
  return {
    host: f.host === undefined ? "Pick a host." : undefined,
    target: targetProblem(f.runtime, f.target),
    app: appNameProblem(f.app),
    job: f.job ? appNameProblem(f.job) : "Give the job a name.",
    sources: f.sources.map((s) => sourceProblem(s, names)),
    login: f.sources.some((s) => isDatabase(s.kind)) ? loginProblem(f.login) : undefined,
    at: f.every === "hours" ? undefined : timingProblem(setupTiming(f)),
    keepDays: days === undefined ? "A whole number of days, from 1 to 36500." : undefined,
  }
}
export const hasProblems = ({ sources, ...rest }: SetupProblems) => sources.some(Boolean) || Object.values(rest).some(Boolean)

// connectionFor is the connection of host, or a new one with a free name.
export function connectionFor(host: string, list: Pick<Connection, "name" | "host">[]): { name: string; host: string } {
  const have = list.find((c) => c.host === host)
  if (have) return { name: have.name, host }
  const first = host ? connectionNameFor(host) : "this-mac"
  let name = first
  for (let i = 2; list.some((c) => c.name === name); i++) name = `${first.slice(0, 60)}-${i}`
  return { name, host }
}

export function draftOf(f: SetupForm, connections: Pick<Connection, "name" | "host">[]): Draft {
  const l = f.login
  // In Docker the tools run in the app's own container: the field is hidden,
  // but may hold what was typed before.
  const login = { ...(l.container && f.runtime !== "docker" && { container: l.container }), ...(l.host && { host: l.host }), ...(l.port && { port: Number(l.port) }), ...(l.user && { user: l.user }), ...(l.passwordEnv && { passwordEnv: l.passwordEnv }) }
  return {
    connection: connectionFor(f.host ?? "", connections),
    app: f.app,
    runtime: f.runtime,
    target: f.runtime === "host" ? "" : f.target,
    job: f.job,
    sources: f.sources.map((s): PullSource => (isDatabase(s.kind) ? { kind: s.kind, name: s.name, ...(s.what && s.kind !== "redis" && { database: s.what }), ...login } : { kind: s.kind, name: s.name, path: s.what })),
    maxBytes: 0,
    schedule: setupTiming(f),
    keepDays: wholeNumber(f.keepDays, 1, 36_500) ?? 30,
    keepLast: 7,
  }
}

// formOfDraft fills the form with what was sent, to change it.
export function formOfDraft(d: Draft): SetupForm {
  const db = d.sources.find((s) => isDatabase(s.kind))
  return {
    host: d.connection.host,
    runtime: d.runtime,
    target: d.target,
    app: d.app,
    job: d.job,
    sources: d.sources.map((s) => ({ kind: s.kind, name: s.name, what: (isDatabase(s.kind) ? s.database : s.path) ?? "" })),
    login: db ? { container: db.container ?? "", host: db.host ?? "", port: db.port ? String(db.port) : "", user: db.user ?? "", passwordEnv: db.passwordEnv ?? "" } : noLogin,
    every: d.schedule.kind === "none" ? "daily" : d.schedule.kind,
    at: d.schedule.at ?? "03:00",
    weekday: d.schedule.weekday ?? "sun",
    keepDays: String(d.keepDays),
  }
}
