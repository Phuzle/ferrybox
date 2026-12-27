// Colima's virtual machine: starting, stopping and restarting it, and its
// settings. The daemon's answers (internal/docker/colima_control.go), and what
// the pages say about them. No React in here (bun test drives this).

import { runAction } from "@/lib/actions"
import { activityKeys } from "@/lib/activity"
import { confirmFirst, request, type Confirm } from "@/lib/api"
import { nameList } from "@/lib/docker"
import { placeAt } from "@/lib/docker-api"
import { followed } from "@/lib/docker-cleanup"
import { placesKey } from "@/lib/docker-places"
import { sentence } from "@/lib/format"
import { queryCache } from "@/lib/query"

/** Memory and disk in GB. */
export type ColimaSettings = { cpus: number; memory: number; disk: number }
export type ColimaAction = "start" | "stop" | "restart"

/** back is what starts it again: Docker itself, ferrybox, or nothing, as Docker removes it when it stops. */
export type ColimaContainer = { id: string; name: string; project?: string; back: "docker" | "ferrybox" | "gone"; paused?: boolean; needs?: string[] }

/** What stops, to be confirmed: the token is good for exactly this. */
export type ColimaQuestion = Confirm & { profile: string; action: ColimaAction; containers: ColimaContainer[]; from?: ColimaSettings; to?: ColimaSettings }

export type ColimaStep = { id: "looking" | "saving" | "stopping" | "starting" | "containers" | "checking"; state: "waiting" | "running" | "done" | "failed" }
export type ColimaJob = {
  id: string
  profile: string
  action: ColimaAction
  state: "running" | "done" | "trouble" | "failed" | "interrupted"
  steps: ColimaStep[]
  containers: (ColimaContainer & { state: "runs" | "stopped" | "starting" | "failed" | "gone"; why?: string })[]
  from?: ColimaSettings
  to?: ColimaSettings
  backup?: string
  started: string
  ended: string | null
  error?: string
}

export type ColimaProfile = {
  name: string
  running: boolean
  since?: string
  file: string
  settings: ColimaSettings | null
  /** Why they can't be changed here. */
  settings_why?: string
  /** What it was last started with. */
  in_use: ColimaSettings | null
  /** It runs with other settings than the file has. */
  pending: boolean
  /** own: ferrybox's job starts it, else the user's. */
  starter: { own: boolean; label: string; file?: string }
  /** Why it can't be stopped here. */
  kept?: string
  /** What ran before ferrybox stopped it, and does not now. */
  missing: string[]
  job: ColimaJob | null
  /** That job did not go well, and it is not settled since. */
  open: boolean
}

/** GET /v1/docker/colima. A limit of 0 is not known. */
export type ColimaList = { supported: boolean; why?: string; version?: string; limits: ColimaSettings; profiles: ColimaProfile[] }
export type ColimaSaved = { from: ColimaSettings; to: ColimaSettings; backup?: string; restart: boolean }

const base = "/v1/docker/colima"
const of = (profile: string, rest: string) => `${base}/${encodeURIComponent(profile)}/${rest}`
export const colimaKeys = { list: base, job: (id: string) => `${base}/jobs/${encodeURIComponent(id)}` }

type Change = Partial<ColimaSettings>
const body = (settings?: Change) => (settings ? { settings } : {})
export const colimaApi = {
  // ask changes nothing: it answers with exactly what would stop.
  ask: async (profile: string, action: "stop" | "restart", settings?: Change): Promise<ColimaQuestion> => {
    const r = await confirmFirst<unknown>("POST", of(profile, action), body(settings))
    if ("confirm" in r) return r.confirm as ColimaQuestion
    throw new Error("the daemon answered without asking to confirm")
  },
  begin: (profile: string, action: ColimaAction, settings?: Change, token?: string) => request<ColimaJob>("POST", of(profile, action) + (token ? `?confirm=${encodeURIComponent(token)}` : ""), body(settings)),
  save: (profile: string, settings: Change) => request<ColimaSaved>("PUT", of(profile, "settings"), settings),
  forget: (profile: string) => request<unknown>("DELETE", of(profile, "missing")),
}

// colimaChanged are the keys to ask again after something was done to it.
export const colimaChanged = (key: string) => key === colimaKeys.list || key === activityKeys.list || key === placesKey || placeAt("").changed(key)

// ---- words

export const nameOf = (profile: string) => (profile === "default" ? "Colima" : `Colima (${profile})`)
export const processors = (n: number) => (n === 1 ? "1 processor" : `${n} processors`)
export const gb = (n: number) => `${n} GB`
export const sizes = (s: ColimaSettings) => `${processors(s.cpus)}, ${gb(s.memory)} of memory, ${gb(s.disk)} of disk`

// someNames are a few names, or how many there are.
export const someNames = (names: string[]) => (names.length > 4 ? `the ${names.length} containers that ran` : nameList(names))

const verbs: Record<ColimaAction, { now: string; done: string; label: string }> = {
  start: { now: "Starting", done: "runs", label: "Start" },
  stop: { now: "Stopping", done: "is off", label: "Stop" },
  restart: { now: "Restarting", done: "runs again", label: "Restart" },
}
export const verbOf = (a: ColimaAction) => verbs[a]

const steps: Record<ColimaStep["id"], string> = {
  looking: "Look at what runs",
  saving: "Save the settings",
  stopping: "Stop the virtual machine",
  starting: "Start the virtual machine",
  containers: "Start the containers",
  checking: "Check that all is back",
}
export const stepsOf = (j: ColimaJob) => j.steps.map((s) => ({ ...s, text: steps[s.id] ?? s.id }))

export const going = (p: ColimaProfile | undefined): ColimaJob | undefined => (p?.job && !p.job.ended ? p.job : undefined)

// profileOf is the machine that a page is about.
export const profileOf = (l: ColimaList | undefined, name = "default"): ColimaProfile | undefined => (l?.supported ? l.profiles.find((p) => p.name === name) : undefined)

export type Group = { back: ColimaContainer["back"]; title: string; list: ColimaContainer[] }

// groupsOf sorts what stops by how it comes back. After a stop, all of it
// waits for the next start.
export function groupsOf(q: ColimaQuestion): Group[] {
  const title: Record<ColimaContainer["back"], string> =
    q.action === "stop"
      ? { gone: "Removed when it stops (--rm)", ferrybox: "Run again when you start Colima here", docker: "Run again whenever Colima starts" }
      : { gone: "Removed when it stops (--rm)", ferrybox: "ferrybox starts these again", docker: "Start again by themselves" }
  return (["gone", "ferrybox", "docker"] as const).flatMap((back) => {
    const list = q.containers.filter((c) => c.back === back)
    return list.length ? [{ back, title: title[back], list }] : []
  })
}

export const stopsText = (n: number) => (n === 0 ? "No container runs now." : n === 1 ? "1 container stops." : `${n} containers stop.`)

export type After = { title: string; text: string; whys: { name: string; why: string }[]; start?: string; old?: Change }

// troubleAfter is what the pages still say about the last job, until it is
// settled or put away.
export function troubleAfter(p: ColimaProfile): After | undefined {
  const j = p.job
  if (!j?.ended || !p.open) return undefined
  const n = p.missing.length
  const title =
    j.state === "failed" ? `Could not ${j.action} ${nameOf(p.name)}`
    : j.state === "interrupted" ? `ferrybox ended while it was ${verbs[j.action].now.toLowerCase()} ${nameOf(p.name)}`
    : n ? `${n === 1 ? "1 container" : `${n} containers`} did not come back`
    : `${nameOf(p.name)} runs, but not with the new settings`
  const whys = j.containers.flatMap((c) => (p.missing.includes(c.name) && c.why ? [{ name: c.name, why: c.why }] : []))
  // With a reason for each, the list says it all.
  const listed = j.state === "trouble" && !j.to && whys.length === n
  const text = [!listed && sentence(j.error ?? ""), !p.running && j.state === "failed" && n > 0 && `Once it starts, ferrybox also starts ${someNames(p.missing)}.`].filter(Boolean).join(" ")
  // It did not start with new settings. The old ones worked; but a disk does
  // not become smaller.
  const { from, to } = j
  const old: Change = !p.running && j.state === "failed" && from && to ? { ...(from.cpus !== to.cpus && { cpus: from.cpus }), ...(from.memory !== to.memory && { memory: from.memory }) } : {}
  return { title, text, whys, start: !p.running ? `Start ${nameOf(p.name)}` : n ? (n === 1 ? "Start it" : "Start them") : undefined, old: Object.keys(old).length ? old : undefined }
}

// ---- the settings form

export type Form = Record<keyof ColimaSettings, string>
export const formOf = (s: ColimaSettings): Form => ({ cpus: String(s.cpus), memory: String(s.memory), disk: String(s.disk) })

// leastDisk: what the machine has. A larger one that it did not get yet can
// be taken back.
const leastDisk = (p: ColimaProfile) => p.in_use?.disk ?? p.settings?.disk ?? 1

export const rangeOf = (p: ColimaProfile, limits: ColimaSettings): Record<keyof ColimaSettings, string> => ({
  cpus: limits.cpus ? `1 to ${limits.cpus}` : "At least 1",
  memory: limits.memory ? `1 to ${limits.memory} GB. The rest is for this computer` : "At least 1 GB",
  disk: `${leastDisk(p)} GB or more. It can only become larger`,
})

// readForm is what changes, and which fields can't be so.
export function readForm(f: Form, p: ColimaProfile, limits: ColimaSettings): { change: Change; bad: (keyof ColimaSettings)[] } {
  const change: Change = {}
  const bad: (keyof ColimaSettings)[] = []
  const least = { cpus: 1, memory: 1, disk: leastDisk(p) }
  for (const k of ["cpus", "memory", "disk"] as const) {
    const n = f[k].trim() ? Number(f[k]) : NaN
    if (n === p.settings?.[k]) continue // also one that ferrybox would not choose
    if (!Number.isInteger(n) || n < least[k] || (limits[k] > 0 && n > limits[k])) bad.push(k)
    else change[k] = n
  }
  return { change, bad }
}

// ---- doing it

// runColima begins a job, and says how it ended wherever the user is by then.
// It answers with the error when it could not even begin.
export async function runColima(profile: string, action: ColimaAction, o: { settings?: Change; token?: string; started?: () => void } = {}): Promise<unknown> {
  const what = nameOf(profile)
  const could = `Could not ${action} ${what}`
  const r = await runAction(() => colimaApi.begin(profile, action, o.settings, o.token), { error: could, invalidate: colimaChanged, quiet: !!o.token })
  if (!r.ok) return r.error
  o.started?.()
  const end = await followed(r.value.id, () => queryCache.fetch<ColimaJob>(colimaKeys.job(r.value.id))).catch((e: Error): Pick<ColimaJob, "state" | "error" | "to"> => ({ state: "interrupted", error: e.message }))
  await runAction(
    async () => {
      if (end.state !== "done") throw new Error(end.error ?? "It is not known why.")
    },
    { success: { title: `${what} ${verbs[action].done}`, description: end.to && sizes(end.to) }, error: end.state === "trouble" ? `${what} ${verbs[action].done}, but not all is as before` : could, invalidate: colimaChanged }
  )
  return undefined
}
