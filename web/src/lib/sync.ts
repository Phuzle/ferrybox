// Sync (backups) as the dashboard uses it: the types of the daemon's
// /v1/sync routes (internal/sync/api), the calls, the pages' paths, and the
// pure helpers bun test drives. The API's "tenant" is an "app" on screen.
//
// An app's token is in the answer to create and rotate only. Those answers
// go to the dialog's own state and nowhere else: never the query cache, the
// address, a toast or storage.

import { ArchiveIcon, ArchiveRestoreIcon, BoxesIcon, PlusIcon, ShieldCheckIcon } from "lucide-react"

import { ApiError, request } from "@/lib/api"
import type { ActivityList } from "@/lib/activity"
import { registerCommandProvider, type CommandItem } from "@/lib/commands"
import { plural } from "@/lib/format"
import { buildPath, withSearch } from "@/lib/paths"
import { queryCache, type QueryCache } from "@/lib/query"

// ---- types

export type SyncHealth = "ok" | "empty" | "late" | "damaged" | (string & {})

export type SyncApp = {
  name: string
  created: string
  disabled: boolean
  createJobs: boolean
  tokenCreated?: string
  jobs: number
  snapshots: number
  blobs: number
  storedBytes: number
  lastBackup?: string
  health: SyncHealth
  damagedSnapshots: number
}

export type ReceiptKey = { key: string; status: "active" | "retired"; created: string }

// SyncPush is where clients push to, for the snippet.
export type SyncPush = { url: string; receiptKeys: ReceiptKey[] }

export type SyncJob = {
  tenant: string
  name: string
  created: string
  keepDays: number
  keepLast: number
  snapshots: number
  newest?: string
  newestAt?: string
  health: SyncHealth
  damagedSnapshots: number
}

export type SyncApps = { tenants: SyncApp[]; push: SyncPush }
export type SyncAppDetail = { tenant: SyncApp; jobs: SyncJob[]; push: SyncPush }
// SyncToken holds a secret: component state only.
export type SyncToken = { tenant: SyncApp; token: string; push: SyncPush }

export type Snapshot = {
  tag: string
  manifest: string
  committed: string
  files: number
  bytes: number
  blobs: number
  damaged: boolean
}

export type SnapshotList = { snapshots: Snapshot[]; next?: string }

export type SnapshotDetail = Snapshot & {
  tenant: string
  job: string
  newest: boolean
  previous?: string
  created: string
  client: { name: string; version: string }
  labels: Record<string, string>
  sources: { name: string; kind: string }[]
  dirs: number
  symlinks: number
}

export type FileEntry = {
  name: string
  path: string
  type: "dir" | "file" | "symlink"
  mode?: number
  mtime?: string
  size?: number
  files?: number
  bytes?: number
  target?: string
}

export type FileList = { path: string; total: number; offset: number; entries: FileEntry[] }

export type DiffChange = { op: "+" | "-" | "~"; path: string; type: string; detail?: string }

export type SnapshotDiff = {
  from: string
  to: string
  total: number
  added: number
  removed: number
  changed: number
  offset: number
  changes: DiffChange[]
}

export type TaskState = "running" | "done" | "failed" | "cancelled"

export type SyncTask = {
  id: string
  kind: "restore" | "verify"
  state: TaskState
  tenant: string
  job: string
  tag: string
  path?: string
  to?: string
  started: string
  ended?: string
  doneBytes: number
  totalBytes: number
  error?: string
  problemCount: number
  result?: {
    files: number
    dirs: number
    symlinks: number
    bytes: number
    blobs: number
    setids: number
    problems: { path?: string; blob?: string; reason: string; skipped?: number }[]
  }
}

export type ScrubReport = {
  id: number | string
  started: string
  finished?: string
  blobs: number
  bytes: number
  bad: number
  error?: string
}

export type Scrub = {
  running?: ScrubReport
  last?: ScrubReport
  bad: { tenant: string; digest: string; since: string }[]
  damaged: { tenant: string; job: string; tag: string; bad: number }[]
}

// The 409 confirm_needed answers: the token, and what would happen.
type Ask<T> = { error: string; confirm: string; expires: string } & T
export type RemoveAppAsk = Ask<{ tenant: SyncApp }>
export type RemoveSnapshotAsk = Ask<{ snapshot: Snapshot; newest: boolean; only: boolean }>
// Lowering retention asks only when snapshots kept now would go.
export type RetentionAsk = Ask<{
  job: SyncJob
  keepDays: number
  keepLast: number
  removes: { count: number; oldest: { tag: string; committed: string }; newest: { tag: string; committed: string } }
}>
export type RestoreAsk = Ask<{
  snapshot: Snapshot
  to: string
  path?: string
  files: number
  dirs: number
  symlinks: number
  bytes: number
}>

// ---- the API

export type SnapshotRef = { app: string; job: string; tag: string }

const enc = encodeURIComponent
const appURL = (app: string) => `/v1/sync/tenants/${enc(app)}`
const snapshotsURL = (app: string, job: string) => `${appURL(app)}/jobs/${enc(job)}/snapshots`
const snapshotURL = (r: SnapshotRef) => `${snapshotsURL(r.app, r.job)}/${enc(r.tag)}`

export const pageSize = 200
export const snapshotsPerPage = 100

export const syncKeys = {
  apps: "/v1/sync/tenants",
  app: appURL,
  jobs: "/v1/sync/jobs",
  snapshots: (app: string, job: string, after?: string, limit = snapshotsPerPage) => withSearch(snapshotsURL(app, job), { limit: String(limit), after }),
  snapshot: snapshotURL,
  files: (r: SnapshotRef, path: string, offset = 0) =>
    withSearch(`${snapshotURL(r)}/files`, { path, offset: offset ? String(offset) : undefined, limit: String(pageSize) }),
  diff: (r: SnapshotRef, from?: string, offset = 0) =>
    withSearch(`${snapshotURL(r)}/diff`, { from, offset: offset ? String(offset) : undefined, limit: String(pageSize) }),
  tasks: "/v1/sync/tasks",
  task: (id: string) => `/v1/sync/tasks/${enc(id)}`,
  scrub: "/v1/sync/scrub",
}

// What an app or snapshot changing makes stale.
export const syncData = [syncKeys.apps, syncKeys.jobs]

// errorCode is the daemon's machine code for a failed call.
export function errorCode(e: unknown): string | undefined {
  return e instanceof ApiError ? (e.body as { code?: string } | undefined)?.code : undefined
}

// ask is the first call of a confirmed action: it changes nothing and
// answers 409 confirm_needed with what would happen.
async function ask<T>(method: string, path: string, body?: unknown): Promise<T> {
  try {
    await request<unknown>(method, path, body)
  } catch (e) {
    if (errorCode(e) === "confirm_needed") return (e as ApiError).body as T
    throw e
  }
  throw new Error("The daemon did not ask to confirm.")
}

const confirmed = (path: string, token: string) => withSearch(path, { confirm: token })

export const syncApi = {
  jobs: () => request<{ jobs: SyncJob[] }>("GET", syncKeys.jobs),
  // addApp and rotateToken answer with the token: keep it in component state.
  addApp: (name: string) => request<SyncToken>("POST", syncKeys.apps, { name }),
  rotateToken: (app: string) => request<SyncToken>("POST", `${appURL(app)}/token`),
  setDisabled: (app: string, disabled: boolean) =>
    request<{ tenant: SyncApp }>("POST", `${appURL(app)}/${disabled ? "disable" : "enable"}`),
  askRemoveApp: (app: string) => ask<RemoveAppAsk>("DELETE", appURL(app)),
  removeApp: (app: string, token: string) => request<unknown>("DELETE", confirmed(appURL(app), token)),
  // setRetention saves it (undefined), or answers what would go when the
  // new values drop snapshots: send the same values with its token then.
  setRetention: async (app: string, job: string, r: { keepDays: number; keepLast: number }, token?: string): Promise<RetentionAsk | undefined> => {
    const url = `${appURL(app)}/jobs/${enc(job)}/retention`
    try {
      await request("PUT", token ? confirmed(url, token) : url, r)
    } catch (e) {
      if (errorCode(e) === "confirm_needed") return (e as ApiError).body as RetentionAsk
      throw e
    }
  },
  verify: (r: SnapshotRef) => request<{ task: SyncTask }>("POST", `${snapshotURL(r)}/verify`),
  askRemoveSnapshot: (r: SnapshotRef) => ask<RemoveSnapshotAsk>("DELETE", snapshotURL(r)),
  removeSnapshot: (r: SnapshotRef, token: string) => request<unknown>("DELETE", confirmed(snapshotURL(r), token)),
  askRestore: (r: SnapshotRef, body: { to: string; path?: string }) => ask<RestoreAsk>("POST", `${snapshotURL(r)}/restore`, body),
  restore: (r: SnapshotRef, body: { to: string; path?: string }, token: string) =>
    request<{ task: SyncTask }>("POST", confirmed(`${snapshotURL(r)}/restore`, token), body),
  cancel: (t: Pick<SyncTask, "id" | "kind">) => request<ActivityList>("POST", `/v1/activity/${enc(`sync-${t.kind}:${t.id}`)}/cancel`),
  scrub: () => request<Scrub>("POST", syncKeys.scrub),
}

// downloadURL is the plain link that saves a file, or a folder (or, with
// no path, the whole snapshot) as a .tar.
export const downloadURL = (r: SnapshotRef, path = "") => withSearch(`${snapshotURL(r)}/download`, { path })

// downloadProblem is what a HEAD of a download's status means; a HEAD's
// answer has no message of its own.
export function downloadProblem(status: number): string {
  switch (status) {
    case 0:
      return "The ferrybox daemon is not answering."
    case 400:
      return "This cannot be downloaded: a symlink has no data of its own."
    case 401:
      return "The dashboard is locked: sign in again."
    case 404:
      return "It is not in the backup any more: the snapshot may have been removed."
    case 422:
      return "Its data is damaged in the backup."
    case 503:
      return "4 downloads already run: try again when one has finished."
  }
  return `The daemon answered ${status}.`
}

// ---- pages

export const appsPath = "/sync/apps"
export const snapshotsPath = "/sync/snapshots"
export const tasksPath = "/sync/tasks"
export const integrityPath = "/sync/integrity"
export const appPath = (app: string) => buildPath("/sync/apps/:app", { app })
// restorePath gets the app's data back, from one of its jobs.
export const restorePath = (app: string, job?: string) => withSearch(buildPath("/sync/apps/:app/restore", { app }), { job })
export const taskPath = (id: string) => buildPath("/sync/tasks/:id", { id })
// jobPath is the job's snapshots.
export const jobPath = (app: string, job: string) => withSearch(snapshotsPath, { app, job })
export const snapshotPath = (r: SnapshotRef, more: { path?: string; view?: string; from?: string } = {}) =>
  withSearch(buildPath("/sync/snapshots/:tag", { tag: r.tag }), { app: r.app, job: r.job, ...more })

// ---- words

// formatBytes is a size in decimal units, as Finder shows them: "12 B",
// "9 kB", "73.4 MB".
export function formatBytes(n: number): string {
  if (n < 1000) return `${n} B`
  const units = ["kB", "MB", "GB", "TB", "PB"]
  let v = n
  let i = -1
  do {
    v /= 1000
    i++
    // 999.5 would round up to "1000".
  } while (i < units.length - 1 && v >= 999.5)
  return `${v < 100 ? v.toFixed(1).replace(/\.0$/, "") : Math.round(v)} ${units[i]}`
}

// modeText is a file's permissions as ls shows them ("rwxr-xr-x"), with
// setuid, setgid and sticky.
export function modeText(mode: number): string {
  const bit = (b: number, c: string) => (mode & b ? c : "-")
  const x = (b: number, s: number, c: string) => (mode & s ? (mode & b ? c : c.toUpperCase()) : bit(b, "x"))
  return (
    bit(0o400, "r") + bit(0o200, "w") + x(0o100, 0o4000, "s") +
    bit(0o040, "r") + bit(0o020, "w") + x(0o010, 0o2000, "s") +
    bit(0o004, "r") + bit(0o002, "w") + x(0o001, 0o1000, "t")
  )
}

const nameRe = /^[a-z0-9][a-z0-9-]{0,62}$/

// appNameProblem says why name cannot be an app's, or undefined.
export function appNameProblem(name: string): string | undefined {
  if (nameRe.test(name)) return undefined
  if (!name) return "Give the app a name."
  if (name.length > 63) return "At most 63 characters."
  if (name.startsWith("-")) return "Start with a letter or a digit."
  return "Only lower case letters, digits and -."
}

// wholeNumber reads a retention field: the number when it is whole and in
// range, else undefined.
export function wholeNumber(s: string, min: number, max: number): number | undefined {
  const t = s.trim()
  if (!/^\d{1,9}$/.test(t)) return undefined
  const n = Number(t)
  return n >= min && n <= max ? n : undefined
}

// newJob is a job without a backup yet: how long it will keep them can be
// changed already. The numbers are the daemon's.
export const newJob = (tenant: string, name: string): SyncJob => ({ tenant, name, created: "", keepDays: 30, keepLast: 7, snapshots: 0, health: "empty", damagedSnapshots: 0 })

export function retentionText(j: Pick<SyncJob, "keepDays" | "keepLast">): string {
  const last = j.keepLast === 1 ? "the newest" : `the newest ${j.keepLast}`
  return j.keepDays === 0 ? `Keeps ${last}` : `Keeps ${plural(j.keepDays, "day")}, and always ${last}`
}

const two = (n: number) => String(n).padStart(2, "0")

// restoreFolder is the restore dialog's first suggestion: a new folder in
// Downloads named for the app, the job and the backup's day.
export function restoreFolder(r: SnapshotRef, committed?: string): string {
  const d = committed ? new Date(committed) : undefined
  const day = d && !Number.isNaN(d.getTime()) ? `${d.getFullYear()}${two(d.getMonth() + 1)}${two(d.getDate())}` : r.tag
  return `~/Downloads/${r.app}-${r.job}-${day}`
}

// nextFolder is another name for a folder that exists: "x" is "x-2", "x-2"
// is "x-3". A number that is not ours (a date) is kept: "x-20261222" is
// "x-20261222-2".
export function nextFolder(path: string): string {
  const p = path.replace(/\/+$/, "")
  const m = /^(.*)-(\d{1,3})$/.exec(p)
  return m && Number(m[2]) >= 2 ? `${m[1]}-${Number(m[2]) + 1}` : `${p}-2`
}

export type PathCrumb = { name: string; path: string }

// pathCrumbs are the folders on the way to path, top first.
export function pathCrumbs(path: string): PathCrumb[] {
  if (!path) return []
  const parts = path.split("/")
  return parts.map((name, i) => ({ name, path: parts.slice(0, i + 1).join("/") }))
}

// pageRange is "201-400 of 1,234" for a page of a list.
export function pageRange(offset: number, shown: number, total: number): string {
  const n = (x: number) => x.toLocaleString("en-US")
  return shown === 0 ? `0 of ${n(total)}` : `${n(offset + 1)}-${n(offset + shown)} of ${n(total)}`
}

// offsetParam reads ?offset=: a whole number of pages, else 0.
export function offsetParam(s: string | undefined): number {
  const n = s && /^\d{1,9}$/.test(s) ? Number(s) : 0
  return n - (n % pageSize)
}

// taskPercent is how far a task is, 0 to 100; a running one never says 100.
export function taskPercent(t: Pick<SyncTask, "state" | "doneBytes" | "totalBytes">): number {
  if (t.state === "done") return 100
  if (t.totalBytes <= 0) return 0
  const p = Math.floor((100 * t.doneBytes) / t.totalBytes)
  return Math.max(0, Math.min(t.state === "running" ? 99 : 100, p))
}

export const taskTitle = (t: Pick<SyncTask, "kind" | "tenant" | "job">) =>
  `${t.kind === "restore" ? "Restore" : "Check"} ${t.tenant}/${t.job}`

export const taskOf = (t: SyncTask, r: SnapshotRef) => t.tenant === r.app && t.job === r.job && t.tag === r.tag

// appCounts is how many apps are in each health, for Home's line. A
// disabled app takes no backups, so it is not counted as healthy; nor is
// one of failing, the apps with a job whose scheduled backups fail.
export function appCounts(apps: SyncApp[], failing: ReadonlySet<string> = new Set()) {
  const n = { healthy: 0, damaged: 0, failing: 0, late: 0, empty: 0, disabled: 0, other: 0 }
  for (const a of apps) {
    if (a.health === "damaged") n.damaged++
    else if (a.disabled) n.disabled++
    else if (failing.has(a.name)) n.failing++
    else if (a.health === "late") n.late++
    else if (a.health === "ok") n.healthy++
    else if (a.health === "empty") n.empty++
    else n.other++
  }
  return n
}

// ---- the client snippet

export const tokenPlaceholder = "<the app's token>"

// clientEnv is the client's settings as an env file. The receipt keys are
// the active ones: a client trusts only these.
export function clientEnv(app: string, push: SyncPush, token = tokenPlaceholder): string {
  const keys = push.receiptKeys.filter((k) => k.status === "active").map((k) => k.key)
  return [
    `FERRYBOX_URL=${push.url}`,
    `FERRYBOX_TENANT=${app}`,
    `FERRYBOX_TOKEN=${token}`,
    ...(keys.length ? [`FERRYBOX_RECEIPT_KEYS=${keys.join(",")}`] : []),
  ].join("\n")
}

export const clientCommand = "ferrybox-client backup --job nightly --folder files=/srv/app/files"

export const clientCode = `import { Ferry } from "@phuzle/ferrybox"

const ferry = new Ferry({
  url: process.env.FERRYBOX_URL,
  tenant: process.env.FERRYBOX_TENANT,
  token: process.env.FERRYBOX_TOKEN,
  receiptKeys: process.env.FERRYBOX_RECEIPT_KEYS?.split(","),
})

await ferry.backup({
  job: "nightly",
  sources: [
    { kind: "folder", name: "files", path: "/srv/app/files" },
    { kind: "sqlite", name: "db", path: "/srv/app/data.db" },
  ],
})`

// ---- the command box

// syncCommands are the apps and jobs the cache knows, and Sync's actions.
export function syncCommands(cache: QueryCache): CommandItem[] {
  const items: CommandItem[] = [
    { id: "act:new-app", group: "Actions", label: "Add an app to back up", icon: PlusIcon, keywords: ["new app", "tenant", "backup", "sync", "token"], href: `${appsPath}?new=app` },
    { id: "act:check-backups", group: "Actions", label: "Check stored backups", icon: ShieldCheckIcon, keywords: ["scrub", "verify", "integrity", "sync"], href: integrityPath },
  ]
  for (const { data } of cache.data<SyncApps>((k) => k === syncKeys.apps)) {
    for (const a of data.tenants)
      items.push({
        id: `sync-app:${a.name}`,
        group: "Backups",
        label: a.name,
        hint: a.disabled ? "disabled" : plural(a.snapshots, "snapshot"),
        keywords: ["app", "tenant", "backup"],
        icon: BoxesIcon,
        href: appPath(a.name),
      })
    for (const a of data.tenants)
      if (a.snapshots > 0)
        items.push({ id: `restore:${a.name}`, group: "Actions", label: `Restore ${a.name}`, icon: ArchiveRestoreIcon, keywords: ["get back", "recover", "backup"], href: restorePath(a.name) })
  }
  // Jobs, from the jobs list and any app's page, each once.
  const jobs = new Map<string, SyncJob>()
  const known = [
    ...cache.data<{ jobs: SyncJob[] }>((k) => k === syncKeys.jobs),
    ...cache.data<SyncAppDetail>((k) => /^\/v1\/sync\/tenants\/[^/?]+$/.test(k)),
  ]
  for (const { data } of known) for (const j of data.jobs) jobs.set(`${j.tenant}/${j.name}`, j)
  for (const [id, j] of jobs)
    items.push({
      id: `sync-job:${id}`,
      group: "Backup jobs",
      label: id,
      hint: plural(j.snapshots, "snapshot"),
      keywords: ["job", "snapshots", "backup"],
      icon: ArchiveIcon,
      href: jobPath(j.tenant, j.name),
    })
  return items
}

registerCommandProvider("sync", syncCommands)

// forgetApp drops a removed app's rows from the cached list at once, so no
// page shows it while the list is asked for again.
export function forgetApp(app: string, cache: QueryCache = queryCache) {
  if (!cache.state<SyncApps>(syncKeys.apps).data) return
  cache.set<SyncApps>(syncKeys.apps, (old) => ({ ...old!, tenants: old!.tenants.filter((t) => t.name !== app) }))
}
