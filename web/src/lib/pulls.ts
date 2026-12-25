// Backups that ferrybox pulls from servers, as the dashboard uses them:
// connections, pulled apps and jobs, runs and schedules (internal/sync/pull).
//
// What is pulled, and from where, is changed on the daemon's socket only, so
// those forms end in a ferrybox command to copy (the builders below). The
// dashboard itself may run a job, cancel a run and change a schedule.

import { ArchiveIcon, HistoryIcon, PlusIcon, ServerIcon } from "lucide-react"

import { request } from "@/lib/api"
import { registerCommandProvider, type CommandItem } from "@/lib/commands"
import { plural } from "@/lib/format"
import { buildPath, withSearch } from "@/lib/paths"
import { programLine, shellLine } from "@/lib/program"
import { queryCache, type QueryCache } from "@/lib/query"
import { appNameProblem } from "@/lib/sync"

// ---- types

// host "" is this machine.
export type Connection = { name: string; host: string; created: string; apps: number }

export type Runtime = "docker" | "pm2" | "systemd" | "host"
export type DatabaseKind = "postgres" | "mysql" | "mongodb" | "redis"
export type SourceKind = "folder" | "file" | "sqlite" | DatabaseKind

export type PullSource = {
  kind: SourceKind
  name: string
  path?: string
  database?: string
  container?: string
  host?: string
  port?: number
  user?: string
  passwordEnv?: string
  uriEnv?: string
  tool?: string
  oplog?: boolean
}

export type RunState = "running" | "done" | "failed" | "cancelled" | "interrupted"

export type Run = {
  id: number
  tenant: string
  job: string
  trigger: "manual" | "schedule" | (string & {})
  attempt: number
  state: RunState
  // mode "stream": no Node there, so the data is sent in full.
  mode: "client" | "stream" | (string & {})
  started: string
  ended?: string
  tag?: string
  files: number
  bytes: number
  stored: number
  drained: number
  warnings: number
  code?: string
  error?: string
  // waiting: ssh waits for the user's answer.
  waiting?: boolean
}

export type RunLogLine = { id: number; at: string; text: string }
export type RunLog = { run: Run; lines: RunLogLine[] }

export type TimingKind = "hours" | "daily" | "weekly" | "none"
export type Timing = { kind: TimingKind; hours?: number; at?: string; weekday?: string; alertAfter: number }

export type Schedule = Timing & {
  tenant: string
  job: string
  paused: boolean
  state: "waiting" | "queued" | "running" | "retrying" | "paused" | "disabled" | "none"
  next?: string
  retryAt?: string
  attempt?: number
  // alertAfterSeconds is what applies; 0 is never.
  alertAfterSeconds: number
  lastGood?: string
  late: boolean
  lateSince?: string
  failing: boolean
  failingSince?: string
}

export type PullJob = { job: string; sources: PullSource[]; maxBytes: number; created: string; lastRun?: Run; schedule?: Schedule }

export type PullApp = {
  tenant: string
  connection: string
  host: string
  runtime: Runtime
  target?: string
  node?: string
  created: string
  jobs: PullJob[]
}

// ---- the API

const enc = encodeURIComponent
const runURL = (id: number | string) => `/v1/sync/runs/${enc(String(id))}`
const scheduleURL = (app: string, job: string) => `/v1/sync/schedules/${enc(app)}/${enc(job)}`

export const runsPerPage = 50

export const pullKeys = {
  connections: "/v1/sync/connections",
  pulls: "/v1/sync/pulls",
  schedules: "/v1/sync/schedules",
  runs: (q: { app?: string; job?: string; before?: string } = {}) =>
    withSearch("/v1/sync/runs", { tenant: q.app, job: q.job, before: q.before, limit: String(runsPerPage + 1) }),
  log: (id: number | string) => `${runURL(id)}/log`,
}

// runsPage is a page of what pullKeys.runs answers. One more run than the
// page holds is asked for, which says that there are older ones: before is
// the id they come before.
export function runsPage(list: Run[]): { runs: Run[]; before?: string } {
  const runs = list.slice(0, runsPerPage)
  return { runs, before: list.length > runsPerPage ? String(runs[runs.length - 1].id) : undefined }
}

// What a run or a schedule changing makes stale.
export const runData = ["/v1/sync/runs", pullKeys.pulls, pullKeys.schedules, "/v1/activity"]
export const scheduleData = [pullKeys.schedules, pullKeys.pulls, "/v1/sync/tenants", "/v1/sync/jobs"]

export const pullApi = {
  run: (app: string, job: string) => request<Run>("POST", `/v1/sync/pulls/${enc(app)}/jobs/${enc(job)}/run`),
  // cancel answers when the run has ended.
  cancel: (id: number) => request<Run>("POST", `${runURL(id)}/cancel`),
  log: (id: number | string, since?: number) => request<RunLog>("GET", withSearch(pullKeys.log(id), { since: since ? String(since) : undefined })),
  schedules: () => request<{ schedules: Schedule[] }>("GET", pullKeys.schedules),
  setSchedule: (app: string, job: string, t: Timing) => request<Schedule>("PUT", scheduleURL(app, job), t),
  removeSchedule: (app: string, job: string) => request<unknown>("DELETE", scheduleURL(app, job)),
  pause: (app: string, job: string, paused: boolean) => request<Schedule>("POST", `${scheduleURL(app, job)}/${paused ? "pause" : "resume"}`),
}

// timingFrom is the part of a schedule that a save sends.
export const timingFrom = (s: Timing): Timing => ({
  kind: s.kind,
  ...(s.kind === "hours" && { hours: s.hours }),
  ...((s.kind === "daily" || s.kind === "weekly") && { at: s.at }),
  ...(s.kind === "weekly" && { weekday: s.weekday }),
  alertAfter: s.alertAfter,
})

// sameTiming: a and b run and alert alike; undefined is no schedule.
export const sameTiming = (a: Timing | undefined, b: Timing | undefined): boolean =>
  JSON.stringify(a && timingFrom(a)) === JSON.stringify(b && timingFrom(b))

// mergeRunLog adds the lines after old's to it. The run is the newer one.
export function mergeRunLog(old: RunLog | undefined, more: RunLog): RunLog {
  if (!old) return more
  const seen = old.lines.at(-1)?.id ?? 0
  return { run: more.run, lines: [...old.lines, ...more.lines.filter((l) => l.id > seen)] }
}

// ---- pages

export const connectionsPath = "/sync/connections"
export const runsPath = "/sync/runs"
export const connectionPath = (name: string) => buildPath("/sync/connections/:name", { name })
export const runPath = (id: number) => buildPath("/sync/runs/:id", { id: String(id) })
// pullJobPath is a pulled job's page: what it holds, when, and its runs.
export const pullJobPath = (app: string, job: string) => withSearch(runsPath, { app, job })

// activityRunPath is the page of an activity item that is a run
// ("sync-pull:12").
export function activityRunPath(id: string): string | undefined {
  const m = /^sync-pull:(\d+)$/.exec(id)
  return m ? runPath(Number(m[1])) : undefined
}

export const runTitle = (r: Pick<Run, "id" | "tenant" | "job">) => `${r.tenant}/${r.job} #${r.id}`

// knownRunTitle names a run's page from the cache, "Run 12" until loaded.
export function knownRunTitle(id: string, cache: QueryCache = queryCache): string {
  const r = cache.state<RunLog>(pullKeys.log(id)).data?.run
  return r ? runTitle(r) : `Run ${id}`
}

// connectionNameFor suggests a connection's name for a host.
export const connectionNameFor = (host: string) =>
  host
    .toLowerCase()
    .replace(/[^a-z0-9]+/g, "-")
    .slice(0, 63)
    .replace(/^-+|-+$/g, "") || "server"

export const hostName = (host: string) => host || "This Mac"

// ---- words

export const isDatabase = (k: SourceKind): k is DatabaseKind => k === "postgres" || k === "mysql" || k === "mongodb" || k === "redis"

export const sourceKinds: Record<SourceKind, string> = {
  folder: "Folder",
  file: "File",
  sqlite: "SQLite database",
  postgres: "PostgreSQL",
  mysql: "MySQL or MariaDB",
  mongodb: "MongoDB",
  redis: "Redis",
}

export const runtimes: Record<Runtime, { label: string; flag: string; target?: string; hint: string; look?: string[] }> = {
  docker: { label: "Docker container", flag: "-docker", target: "Container", hint: "Its name, as docker ps shows it.", look: ["docker", "ps", "--format", "{{.Names}}"] },
  pm2: { label: "pm2 process", flag: "-pm2", target: "Process", hint: "Its name, as pm2 ls shows it.", look: ["pm2", "ls"] },
  systemd: { label: "systemd service", flag: "-systemd", target: "Unit", hint: "Such as shop.service.", look: ["systemctl", "list-units", "--type=service", "--state=running"] },
  host: { label: "Files on the host", flag: "-host", hint: "Nothing has to run there." },
}

export const runsAs = (a: Pick<PullApp, "runtime" | "target">) =>
  a.runtime === "host" ? runtimes.host.label : `${runtimes[a.runtime]?.label ?? a.runtime} ${a.target ?? ""}`.trim()

// sourceWhat is what a source reads: its path, or its database and where
// that runs.
export function sourceWhat(s: PullSource): string {
  if (!isDatabase(s.kind)) return s.path ?? ""
  const server = s.host ? `${s.host}${s.port ? `:${s.port}` : ""}` : s.port ? `port ${s.port}` : ""
  return [
    s.database || (s.kind === "redis" ? "the whole server" : "every database"),
    s.container && `in container ${s.container}`,
    server && `on ${server}`,
    s.user && `as ${s.user}`,
  ]
    .filter(Boolean)
    .join(" ")
}

const problems: Record<string, string> = {
  unreachable: "The host could not be reached",
  auth: "The host refused the login",
  host_key: "The host's key is new or has changed",
  no_runtime: "The Node path does not work there",
  no_container: "The container is not there",
  size_limit: "It went over the job's size limit",
  disk_full: "This Mac's disk is too full",
  config: "The job's setup is wrong",
  client: "The backup client failed there",
  interrupted: "ferrybox stopped during it",
  internal: "Something went wrong in ferrybox",
}

// runProblem says in a few words why a run failed; its error has the rest.
export function runProblem(r: Pick<Run, "state" | "code">): string | undefined {
  if (r.state !== "failed" && r.state !== "interrupted") return undefined
  return problems[r.code ?? ""] ?? "The backup failed"
}

// resting: a paused job, or one of a disabled app, gets no backup. That is
// what the user chose, so it is neither late nor failing.
export const resting = (s: Pick<Schedule, "paused" | "state">) => s.paused || s.state === "paused" || s.state === "disabled"

// trouble is what is wrong with a job's scheduled backups.
export function trouble(s: Pick<Schedule, "paused" | "state" | "late" | "failing"> | undefined): { late: boolean; failing: boolean } {
  return s && !resting(s) ? { late: s.late, failing: s.failing } : { late: false, failing: false }
}

// needsALook: the job's schedule is in trouble, or its last run failed.
// disabled is its app's: a job without a schedule does not say it.
export function needsALook(j: Pick<PullJob, "lastRun" | "schedule">, disabled = false): boolean {
  if (disabled) return false
  if (j.schedule && resting(j.schedule)) return false
  const { late, failing } = trouble(j.schedule)
  return late || failing || (!!j.lastRun && !!runProblem(j.lastRun))
}

// canResume and canPause: a job that ferrybox does not start by itself can
// be paused too (it was, before its times were taken away), and gives no
// late alert until it is resumed.
export const canResume = (s: Schedule | undefined) => !!s?.paused
export const canPause = (s: Schedule | undefined) => !!s && !s.paused && s.kind !== "none"

// pausedAlerts: the paused jobs that app sends itself (the command line
// pauses them). A pulled job has a page with Resume; these do not.
// Nothing until the pulled apps are known.
export const pausedAlerts = (schedules: Schedule[] | undefined, pulls: PullApp[] | undefined, app: string): Schedule[] =>
  pulls && schedules ? schedules.filter((s) => s.tenant === app && s.paused && !pulls.some((a) => a.tenant === app && a.jobs.some((j) => j.job === s.job))) : []

export type JobFlag =
  | "waiting-for-you"
  | "running"
  | "queued"
  | "retrying"
  | "paused"
  | "disabled"
  | "failing"
  | "failed"
  | "cancelled"
  | "late"
  | "never"
  | "ok"

// jobFlags is a pulled job's state in badges: what it does now, then what
// is wrong; "ok" or "never" only when there is nothing else to say.
export function jobFlags(j: Pick<PullJob, "lastRun" | "schedule">): JobFlag[] {
  const { lastRun: run, schedule: s } = j
  const { late, failing } = trouble(s)
  const out: JobFlag[] = []
  if (run?.state === "running") out.push(run.waiting ? "waiting-for-you" : "running")
  else if (s?.state === "queued" || s?.state === "retrying" || s?.state === "paused" || s?.state === "disabled") out.push(s.state)
  if (failing) out.push("failing")
  else if ((run?.state === "failed" || run?.state === "interrupted") && s?.state !== "retrying") out.push("failed")
  else if (run?.state === "cancelled") out.push("cancelled")
  if (late) out.push("late")
  if (!run && !late) out.push("never")
  if (out.length === 0) out.push("ok")
  return out
}

export const weekdays: Record<string, string> = {
  mon: "Monday",
  tue: "Tuesday",
  wed: "Wednesday",
  thu: "Thursday",
  fri: "Friday",
  sat: "Saturday",
  sun: "Sunday",
}

export function timingText(t: Timing): string {
  switch (t.kind) {
    case "hours":
      return t.hours === 1 ? "Every hour" : `Every ${t.hours} hours`
    case "daily":
      return `Daily at ${t.at}`
    case "weekly":
      return `${weekdays[t.weekday ?? ""] ?? t.weekday}s at ${t.at}`
  }
  return "No schedule"
}

// spanText is a length of time in whole days or hours.
export function spanText(seconds: number): string {
  const h = Math.round(seconds / 3600)
  return h % 24 === 0 && h > 0 ? plural(h / 24, "day") : plural(h, "hour")
}

const gapHours = (t: Timing) => (t.kind === "hours" ? (t.hours ?? 0) : t.kind === "daily" ? 24 : t.kind === "weekly" ? 168 : 0)

// defaultLate is how many seconds without a good backup make a job late
// unless it says otherwise (Timing.lateAfter).
export const defaultLate = (t: Timing) => Math.max(48, gapHours(t) + 24) * 3600

// timingProblem says why the daemon would refuse t, or undefined.
export function timingProblem(t: Timing): string | undefined {
  if (t.kind === "hours" && !(Number.isInteger(t.hours) && t.hours! >= 1 && t.hours! <= 168)) return "A whole number from 1 to 168."
  if ((t.kind === "daily" || t.kind === "weekly") && !/^([01]\d|2[0-3]):[0-5]\d$/.test(t.at ?? "")) return "A time of day, such as 03:00."
  return undefined
}

export function lateProblem(t: Timing): string | undefined {
  if (t.alertAfter <= 0) return undefined
  const min = gapHours(t) + 1
  if (t.kind !== "none" && t.alertAfter < min * 3600) return `At least ${spanText(min * 3600)}, or it would be late between two runs.`
  return t.alertAfter > 366 * 86_400 ? "At most a year." : undefined
}

// until is how long until iso: "in 5 h", or "any moment now" once past.
export function until(iso: string, now = Date.now()): string {
  const s = (Date.parse(iso) - now) / 1000
  if (s < 5) return "any moment now"
  if (s < 90) return `in ${Math.round(s)} s`
  if (s < 90 * 60) return `in ${Math.round(s / 60)} min`
  return s < 48 * 3600 ? `in ${Math.round(s / 3600)} h` : `in ${Math.round(s / 86_400)} d`
}

// tries is how often a scheduled run is tried in all.
export const tries = 5

// nextText is what a schedule does next.
export function nextText(s: Schedule, now = Date.now()): string | undefined {
  switch (s.state) {
    case "queued":
      return "Starts when other backups are done"
    case "retrying":
      return `Try ${s.attempt ?? 2} of ${tries} ${s.retryAt ? until(s.retryAt, now) : "soon"}`
    case "paused":
      return "Paused"
    case "disabled":
      return "The app is disabled"
    case "running":
      return "Running now"
    case "waiting":
      return s.next ? `Next ${until(s.next, now)}` : undefined
  }
  return undefined
}

// sizeText is a limit in the units -max-size takes: "50 GiB".
export function sizeText(n: number): string {
  for (const [unit, shift] of [["T", 4], ["G", 3], ["M", 2]] as const) {
    const u = 1024 ** shift
    if (n >= u && n % u === 0) return `${n / u} ${unit}iB`
  }
  return `${(n / 1024 ** 3).toFixed(1)} GiB`
}

// defaultMaxBytes is how much new data a run may store unless its job says
// otherwise.
export const defaultMaxBytes = 50 * 1024 ** 3

// parseSize reads "500M", "200G" or "1T" (powers of 1024); "" is the
// default.
export function parseSize(s: string): number {
  const m = /^(\d+)([MGT])$/i.exec(s.trim())
  return m ? Number(m[1]) * 1024 ** { M: 2, G: 3, T: 4 }[m[2].toUpperCase() as "M"] : defaultMaxBytes
}

// sizeFlag writes a limit as -max-size takes it: "" for the default.
export function sizeFlag(n: number): string {
  if (n === defaultMaxBytes) return ""
  for (const [unit, shift] of [["T", 4], ["G", 3], ["M", 2]] as const) if (n % 1024 ** shift === 0) return `${n / 1024 ** shift}${unit}`
  return `${Math.ceil(n / 1024 ** 2)}M`
}

// ---- commands to copy

const sync = (...words: string[]) => programLine(shellLine(["sync", ...words]))

export type PullAppForm = { app: string; connection: string; runtime: Runtime; target: string; node: string }

// DatabaseLogin is how the dump tools log in: for all databases of a job.
export type DatabaseLogin = { container: string; host: string; port: string; user: string; passwordEnv: string }
export const noLogin: DatabaseLogin = { container: "", host: "", port: "", user: "", passwordEnv: "" }

// OwnOptions are what one database has of its own (after -for on the command
// line). The form does not show them, and keeps them.
export type OwnOptions = Partial<DatabaseLogin> & Pick<PullSource, "uriEnv" | "tool" | "oplog">

export type PullJobForm = { app: string; job: string; sources: { kind: SourceKind; name: string; what: string; own?: OwnOptions }[]; login: DatabaseLogin; maxSize: string }

export const newSource = (kind: SourceKind, taken: string[]): PullJobForm["sources"][number] => {
  const base = kind === "folder" ? "files" : kind === "file" ? "file" : isDatabase(kind) ? kind : "db"
  let name = base
  for (let i = 2; taken.includes(name); i++) name = `${base}-${i}`
  return { kind, name, what: "" }
}

// withKind changes the kind of source i. It starts afresh: nothing of the old
// one stays, least of all its own login, which the form does not show.
export function withKind(sources: PullJobForm["sources"], i: number, kind: SourceKind): PullJobForm["sources"] {
  const taken = sources.filter((_, k) => k !== i).map((s) => s.name)
  return sources.map((s, k) => (k === i ? newSource(kind, taken) : s))
}

function loginFlags(l: Partial<DatabaseLogin>): string[] {
  const out: string[] = []
  // The port without leading zeros: older command lines read 05432 as octal.
  for (const [flag, v] of [["-container", l.container], ["-host", l.host], ["-port", l.port && String(Number(l.port))], ["-user", l.user], ["-password-env", l.passwordEnv]] as const) if (v) out.push(flag, v)
  return out
}

export const pullCommands = {
  addConnection: (name: string, host: string) => (host ? sync("connections", "add", name, host) : sync("connections", "add", name, "-here")),
  removeConnection: (name: string) => sync("connections", "rm", name),
  setApp: (f: PullAppForm) =>
    sync("apps", "add", f.app, "-on", f.connection, runtimes[f.runtime].flag, ...(f.runtime === "host" ? [] : [f.target]), ...(f.node ? ["-node", f.node] : [])),
  removeApp: (app: string) => sync("apps", "rm", app),
  setJob: (f: PullJobForm) => {
    const words = ["jobs", "add", `${f.app}/${f.job}`]
    for (const s of f.sources) words.push(`-${s.kind}`, s.kind === "redis" || !s.what ? s.name : `${s.name}=${s.what}`)
    if (f.sources.some((s) => isDatabase(s.kind))) words.push(...loginFlags(f.login))
    for (const { name, own } of f.sources) {
      if (!own) continue
      const flags = [...loginFlags(own), ...(own.uriEnv ? ["-uri-env", own.uriEnv] : []), ...(own.tool ? ["-tool", own.tool] : []), ...(own.oplog ? ["-oplog"] : [])]
      if (flags.length) words.push("-for", name, ...flags)
    }
    const size = sizeFlag(parseSize(f.maxSize))
    if (size) words.push("-max-size", size)
    return sync(...words)
  },
  removeJob: (app: string, job: string) => sync("jobs", "rm", `${app}/${job}`),
  check: (app: string) => sync("check", app),
  setSchedule: (app: string, job: string, t: Timing) => {
    const when = t.kind === "hours" ? ["-every", `${t.hours}h`] : t.kind === "daily" ? ["-daily", t.at!] : t.kind === "weekly" ? ["-weekly", `${t.weekday}@${t.at}`] : []
    const late = t.alertAfter < 0 ? ["-alert-after", "off"] : t.alertAfter > 0 ? ["-alert-after", `${Math.round(t.alertAfter / 3600)}h`] : []
    return sync("schedule", "set", `${app}/${job}`, ...when, ...late)
  },
  prompts: () => programLine("prompts"),
  // look lists what runs on a host, in the user's own terminal.
  look: (host: string, runtime: Runtime) => {
    const words = runtimes[runtime].look
    if (!words) return undefined
    // ssh joins its words with spaces for the shell there, so they are
    // quoted for that one first.
    return host ? shellLine(["ssh", host, shellLine(words)]) : shellLine(words)
  },
}

// ---- what the forms check, as the daemon does

// eslint-disable-next-line no-control-regex
const control = /[\x00-\x1f\x7f]/

export function connectionNameProblem(name: string, taken: string[] = []): string | undefined {
  if (!name) return "Give it a name."
  const p = appNameProblem(name)
  if (p) return p
  return taken.includes(name) ? `There is already a connection ${name}.` : undefined
}

export function pathProblem(p: string): string | undefined {
  if (!p) return "Give its path on the host."
  if (!p.startsWith("/") && !p.startsWith("~/")) return "A full path: start it with / or ~/."
  return p.length > 4096 || control.test(p) ? "It is too long, or has a control character." : undefined
}

const targets: Record<Exclude<Runtime, "host">, RegExp> = {
  docker: /^[A-Za-z0-9][A-Za-z0-9_.-]{0,254}$/,
  pm2: /^[A-Za-z0-9_][A-Za-z0-9_.@:-]{0,99}$/,
  systemd: /^[A-Za-z0-9_][A-Za-z0-9_.@:\\-]{0,254}$/,
}

export function targetProblem(runtime: Runtime, target: string): string | undefined {
  if (runtime === "host") return undefined
  if (!target) return "Give its name."
  return targets[runtime].test(target) ? undefined : "Letters, digits, _ . and - only, starting with a letter or digit."
}

// plainProblem: the plain name of a database, host or user. A
// connection string or password must not end up in a command.
function plainProblem(what: string, v: string): string | undefined {
  if (control.test(v)) return `The ${what} has a control character.`
  if (v.includes("://") || /\bpassword\s*=/i.test(v)) return `The ${what} looks like a connection string: give the plain name.`
  return v.startsWith("-") ? `The ${what} cannot start with a dash.` : undefined
}

// A login such as "backup:s3cret@tcp(10.0.0.5:3306)" has a password in it.
// A host may have a ":" (IPv6), a user neither.
function serverProblem(l: DatabaseLogin): string | undefined {
  if (l.host.includes("@")) return "The host has an @: give the plain name, without a user or password."
  if (/[:@]/.test(l.user)) return "The user has a : or an @: give the plain name, without a password or host."
  return undefined
}

export function sourceProblem(s: PullJobForm["sources"][number], names: string[] = []): string | undefined {
  if (!/^[a-z0-9][a-z0-9._-]{0,62}$/.test(s.name)) return "The name is lower case letters, digits, . _ and -, starting with a letter or digit."
  if (names.filter((n) => n === s.name).length > 1) return `Two sources are named ${s.name}.`
  if (!isDatabase(s.kind)) return pathProblem(s.what)
  if (s.kind === "redis") return undefined
  if (!s.what) return s.kind === "mongodb" ? undefined : "Name the database."
  return s.what.includes("/") ? "The database's name cannot have a /." : plainProblem("database", s.what)
}

export function loginProblem(l: DatabaseLogin): string | undefined {
  if (l.container && !targets.docker.test(l.container)) return "That is not a container's name."
  const p = plainProblem("host", l.host) ?? plainProblem("user", l.user) ?? serverProblem(l)
  if (p) return p
  if (l.port && !(/^\d{1,5}$/.test(l.port) && Number(l.port) >= 1 && Number(l.port) <= 65_535)) return "The port is a number from 1 to 65535."
  if (l.passwordEnv && !/^[A-Za-z_][A-Za-z0-9_]*$/.test(l.passwordEnv)) return "Give the name of an environment variable, never the password itself."
  return undefined
}

export function sizeProblem(s: string): string | undefined {
  return !s.trim() || /^[1-9]\d{0,5}[MGT]$/i.test(s.trim()) ? undefined : "A size such as 500M, 200G or 1T."
}

// formOf reads a job into the form. A login that all its databases share is
// the form's; else each database keeps its own.
export function formOf(app: string, j: PullJob): PullJobForm {
  const dbs = j.sources.filter((s) => isDatabase(s.kind))
  const login = (s: PullSource): DatabaseLogin => ({
    container: s.container ?? "",
    host: s.host ?? "",
    port: s.port ? String(s.port) : "",
    user: s.user ?? "",
    passwordEnv: s.passwordEnv ?? "",
  })
  const first = dbs[0] ? login(dbs[0]) : noLogin
  const shared = dbs.every((s) => JSON.stringify(login(s)) === JSON.stringify(first))
  const own = (s: PullSource): { own?: OwnOptions } => {
    if (!isDatabase(s.kind)) return {}
    const o: OwnOptions = shared ? {} : Object.fromEntries(Object.entries(login(s)).filter(([, v]) => v))
    if (s.uriEnv) o.uriEnv = s.uriEnv
    if (s.tool) o.tool = s.tool
    if (s.oplog) o.oplog = true
    return Object.keys(o).length ? { own: o } : {}
  }
  return {
    app,
    job: j.job,
    sources: j.sources.map((s) => ({ kind: s.kind, name: s.name, what: (isDatabase(s.kind) ? s.database : s.path) ?? "", ...own(s) })),
    login: shared ? first : noLogin,
    maxSize: sizeFlag(j.maxBytes),
  }
}

// ---- the command box

export function pullCommandItems(cache: QueryCache): CommandItem[] {
  const items: CommandItem[] = [
    {
      id: "act:new-connection",
      group: "Actions",
      label: "Add a connection to back up from",
      icon: PlusIcon,
      keywords: ["server", "host", "pull", "backup", "sync"],
      href: `${connectionsPath}?new=connection`,
    },
    { id: "act:backup-runs", group: "Actions", label: "Show backup runs", icon: HistoryIcon, keywords: ["pull", "log", "sync"], href: runsPath },
  ]
  for (const { data } of cache.data<{ connections: Connection[] }>((k) => k === pullKeys.connections))
    for (const c of data.connections)
      items.push({
        id: `sync-connection:${c.name}`,
        group: "Connections",
        label: c.name,
        hint: hostName(c.host),
        keywords: ["connection", "server", "backup"],
        icon: ServerIcon,
        href: connectionPath(c.name),
      })
  for (const { data } of cache.data<{ apps: PullApp[] }>((k) => k === pullKeys.pulls))
    for (const a of data.apps)
      for (const j of a.jobs)
        items.push({
          id: `sync-pull:${a.tenant}/${j.job}`,
          group: "Pulled jobs",
          label: `${a.tenant}/${j.job}`,
          hint: "runs",
          keywords: ["runs", "schedule", "run now", "backup"],
          icon: ArchiveIcon,
          href: pullJobPath(a.tenant, j.job),
        })
  return items
}

registerCommandProvider("pulls", pullCommandItems)
