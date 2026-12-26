// Projects from a compose file, as the daemon has them (internal/docker,
// compose.go): the shapes of its answers, the calls, and what the pages say
// about them. No React in here (bun test drives this).

import { activityKeys } from "@/lib/activity"
import { ApiError, request } from "@/lib/api"
import { nameList, size } from "@/lib/docker"
import { placeAt, type LogLine, type Port } from "@/lib/docker-api"
import { atPlace, onPlace, placeOf } from "@/lib/docker-place"
import { plural } from "@/lib/format"
import type { Tone } from "@/lib/tone"
import { unlockHeaders } from "@/lib/terminals"

export type TextFile = { name: string; text: string }

/** The body of …/check and …/up. A field it does not know is an error. */
export type ComposeRequest = {
  /** "": the file's own, or a suggested one. */
  name: string
  file: string
  env: string
  files: TextFile[]
  values: Record<string, string>
  /** Null: what COMPOSE_PROFILES in .env says. */
  profiles: string[] | null
  open_ports: boolean
  edit: boolean
}

export type Problem = { file?: string; line?: number; service?: string; text: string; code?: string; port?: number; free_port?: number }
export type Missing = { path: string; for: "env_file" | "file" | "folder" | "build"; services: string[]; can_add: boolean; line?: number; text: string }
export type Variable = { name: string; set: boolean; default?: string; required: boolean; secret: boolean }
export type PlanPort = Port & { range?: string }
export type PlanService = {
  name: string
  image: string
  /** The image is there. */
  here: boolean
  on: boolean
  profiles: string[]
  containers: string[]
  command: string[]
  ports: PlanPort[]
  mounts: { type: "volume" | "folder" | "file" | "tmpfs" | "image"; source: string; target: string; read_only?: boolean }[]
  memory: number
  cpus: number
  restart: string
  /** It does one thing and ends. */
  once: boolean
  health: boolean
  needs: string[]
}

/** What a project will be. Nothing was made for it. */
export type Plan = {
  name: string
  name_from: "asked" | "file" | "suggested"
  ok: boolean
  /** The password first; then it has to be checked again. */
  locked?: boolean
  confirm?: string
  expires?: string
  errors: Problem[]
  refused: Problem[]
  missing: Missing[]
  warnings: Problem[]
  variables: Variable[]
  services: PlanService[]
  profiles: { name: string; on: boolean; services: string[] }[]
  volumes: { name: string; exists: boolean }[]
  networks: string[]
  /** The file opens ports to other computers. */
  asks_open: boolean
}

export type JobImage = { image: string; state: "waiting" | "pulling" | "done" | "failed"; done: number; total: number; layers_done: number; layers: number; error?: string }
export type ServiceState = "waiting" | "starting" | "checking" | "running" | "done" | "failed" | "unknown"
export type JobService = { name: string; image: string; state: ServiceState; containers: string[]; exit: number | null; error?: string; log: LogLine[] }
export type JobKind = "up" | "edit" | "update" | "start" | "remove"
export type ComposeJob = {
  id: string
  kind: JobKind
  project: string
  // unknown: Docker stopped answering in the middle of it. It is not done.
  state: "pulling" | "starting" | "watching" | "removing" | "running" | "trouble" | "failed" | "cancelled" | "removed" | "unknown"
  started: string
  ended: string | null
  cancellable: boolean
  images: JobImage[]
  services: JobService[]
  made: { containers: string[]; volumes: string[]; networks: string[] }
  error?: string
  code?: string
  notes: string[]
  /** Nothing is heard of Docker now; it is asked again. */
  waits?: string
}

type Notes = { made: string; changed: string; profiles: string[]; open_ports: boolean; services: string[]; files: string[] }
/** One that ferrybox started. Containers is -1 while Docker does not answer. */
export type OwnProject = Notes & { name: string; containers: number }
export type OtherProject = { name: string; folder: string; files: string[] }
export type ComposeList = {
  program: { ok: boolean; version?: string; path?: string; why?: string; install?: string }
  projects: OwnProject[]
  others: OtherProject[]
  job?: string
}
/** With its files; hidden is how many lines have a value that is left out. */
export type ProjectFiles = Omit<Notes, "files"> & { name: string; file: string; env: string; files: TextFile[]; hidden: number; folder: string }

/** What a removal takes, to be confirmed. */
export type RemoveQuestion = { confirm: string; expires: string; project: string; containers: string[]; networks: string[]; volumes: { name: string; goes: boolean }[] }

const base = "/v1/docker/compose"

function make(at: string) {
  const to = (path: string) => atPlace(at, base + path)
  const own = (name: string, rest = "") => to(`/projects/${encodeURIComponent(name)}${rest}`)
  const keys = { list: to(""), project: (name: string) => own(name), job: (id: string) => to(`/jobs/${encodeURIComponent(id)}`) }
  const removal = (name: string, volumes: string[], confirm?: string) => {
    const q = new URLSearchParams([...volumes.map((v) => ["volume", v]), ...(confirm ? [["confirm", confirm]] : [])])
    return own(name, q.size ? `?${q}` : "")
  }
  return {
    at,
    keys,
    api: {
      check: (q: ComposeRequest) => request<Plan>("POST", to("/check"), q, { headers: unlockHeaders() }),
      up: (q: ComposeRequest, token: string) => request<ComposeJob>("POST", to(`/up?confirm=${encodeURIComponent(token)}`), q, { headers: unlockHeaders() }),
      // show is with every value: it needs the password.
      project: (name: string, show = false) => request<ProjectFiles>("GET", own(name, show ? "?show=1" : ""), undefined, { headers: unlockHeaders() }),
      update: (name: string) => request<ComposeJob>("POST", own(name, "/update")),
      start: (name: string) => request<ComposeJob>("POST", own(name, "/start")),
      // askRemove changes nothing: the daemon answers with what would go.
      askRemove: async (name: string, volumes: string[]): Promise<RemoveQuestion> => {
        try {
          await request<ComposeJob>("DELETE", removal(name, volumes))
        } catch (e) {
          const body = e instanceof ApiError && e.status === 409 ? (e.body as (RemoveQuestion & { code?: string }) | undefined) : undefined
          if (body?.code === "confirm_needed" && body.confirm) return body
          throw e
        }
        throw new Error("the daemon answered without asking to confirm")
      },
      remove: (name: string, volumes: string[], token: string) => request<ComposeJob>("DELETE", removal(name, volumes, token)),
      cancel: (id: string) => request<ComposeJob>("POST", to(`/jobs/${encodeURIComponent(id)}/cancel`)),
    },
    // changed are the keys to ask again after a project changed there.
    changed: (key: string) => key === keys.list || (key.startsWith(`${base}/projects/`) && placeOf(key) === at) || key === activityKeys.list || placeAt(at).changed(key),
  }
}

// ComposePlace is compose at one place, with its keys and calls. What a
// dialog began there stays there (see Place).
export type ComposePlace = ReturnType<typeof make>
const places = new Map<string, ComposePlace>()
export function composeAt(at: string): ComposePlace {
  let p = places.get(at)
  if (!p) places.set(at, (p = make(at)))
  return p
}

// ownOf are the projects that ferrybox started. One with containers from
// elsewhere is not among them, even when a file of that name is kept here: it
// is only shown.
export function ownOf(list: ComposeList | undefined): Map<string, OwnProject> {
  const others = new Set(list?.others.map((p) => p.name))
  return new Map(list?.projects.filter((p) => !others.has(p.name)).map((p) => [p.name, p]))
}

// ---- the files

// mainFile and envFile are the names of the two files with a place of their
// own; the daemon calls them so too.
export const mainFile = "compose.yaml"
export const envFile = ".env"

// Draft is a project while it is written: files has the two of them too.
export type Draft = { name: string; files: TextFile[]; values: Record<string, string>; profiles: string[] | null; open: boolean }
export const emptyDraft: Draft = { name: "", files: [{ name: mainFile, text: "" }], values: {}, profiles: null, open: false }

export const textOf = (files: TextFile[], name: string) => files.find((f) => f.name === name)?.text ?? ""
export const isEmptyDraft = (d: Draft) => d.files.length === 1 && !d.files[0].text.trim() && !d.name

export const requestOf = (d: Draft, edit?: string): ComposeRequest => ({
  name: edit ?? d.name.trim(),
  file: textOf(d.files, mainFile),
  env: textOf(d.files, envFile),
  files: d.files.filter((f) => f.name !== mainFile && f.name !== envFile),
  // An empty field is no value.
  values: Object.fromEntries(Object.entries(d.values).filter(([, v]) => v)),
  profiles: d.profiles,
  open_ports: d.open,
  edit: !!edit,
})

export const draftOf = (p: ProjectFiles): Draft => ({
  name: p.name,
  files: [{ name: mainFile, text: p.file }, ...(p.env.trim() ? [{ name: envFile, text: p.env }] : []), ...p.files],
  values: {},
  profiles: p.profiles,
  open: p.open_ports,
})

// withFile puts a file in, over one of that name.
export function withFile(files: TextFile[], f: TextFile): TextFile[] {
  if (files.some((o) => o.name === f.name)) return files.map((o) => (o.name === f.name ? f : o))
  // .env stands beside the compose file.
  return f.name === envFile ? [files[0], f, ...files.slice(1)] : [...files, f]
}

const composeNames = /^(docker-)?compose(\.[\w-]+)*\.ya?ml$/i

// nameFor is what a file from this computer is called here. The first YAML
// file is the compose file; a second one is only when it is named so.
export function nameFor(file: string, files: TextFile[], first: boolean): string {
  if (/^(\.env|env|env\.txt)$/i.test(file)) return envFile
  const free = !textOf(files, mainFile).trim()
  return /\.ya?ml$/i.test(file) && ((free && first) || composeNames.test(file)) ? mainFile : file
}

export const maxText = 200 * 1024
// The daemon's own rule for a name here (compose_check.go, composePath).
const part = /^[A-Za-z0-9_.@+-][A-Za-z0-9_.@+ -]{0,99}$/
export const goodName = (name: string) => name.split("/").length <= 5 && name.split("/").every((p) => part.test(p) && p !== "." && p !== "..")

// takeFiles puts files that were chosen or dropped in. as: the first is this
// one, whatever it is called.
export async function takeFiles(files: TextFile[], list: { name: string; size: number; text: () => Promise<string> }[], as?: string): Promise<{ files: TextFile[]; open?: string; problem?: string }> {
  let out = files
  let open: string | undefined
  // One that is named like a compose file goes before other YAML files.
  const sorted = [...list].sort((a, b) => Number(composeNames.test(b.name)) - Number(composeNames.test(a.name)))
  let first = true
  for (const f of sorted) {
    const name: string = as && first && list.length === 1 ? as : nameFor(f.name, out, first)
    first = first && name !== mainFile
    if (f.size > maxText) return { files: out, open, problem: `${f.name} is too big for this: ${size(maxText)} together is the most.` }
    if (!goodName(name)) return { files: out, open, problem: `${f.name} can't have that name here. Use letters, digits, dots and dashes.` }
    const text = await f.text()
    if (text.includes("\0")) return { files: out, open, problem: `${f.name} is not a text file.` }
    out = withFile(out, { name, text: text.replace(/^\ufeff/, "").replace(/\r\n?/g, "\n") })
    open = open === mainFile ? open : name
  }
  return { files: out, open }
}

// looksCompose says whether what was pasted is a compose file and not an
// image or a command.
export const looksCompose = (text: string) => /^services[ \t]*:/m.test(text) && text.includes("\n")

// ---- what changed

export type DiffLine = { kind: "same" | "gone" | "new"; text: string; was?: number; now?: number }

// diffOf compares two texts line by line.
export function diffOf(was: string, now: string): DiffLine[] {
  const lines = (s: string) => (s ? s.replace(/\n$/, "").split("\n") : [])
  const a = lines(was)
  const b = lines(now)
  let start = 0
  while (start < a.length && start < b.length && a[start] === b[start]) start++
  let end = 0
  while (end < a.length - start && end < b.length - start && a[a.length - 1 - end] === b[b.length - 1 - end]) end++
  const n = a.length - start - end
  const m = b.length - start - end
  const out: DiffLine[] = a.slice(0, start).map((text, i) => ({ kind: "same", text, was: i + 1, now: i + 1 }))
  const gone = (i: number) => out.push({ kind: "gone", text: a[start + i], was: start + i + 1 })
  const add = (j: number) => out.push({ kind: "new", text: b[start + j], now: start + j + 1 })
  if (n * m > 4_000_000) {
    // Two files that have nothing to do with each other.
    for (let i = 0; i < n; i++) gone(i)
    for (let j = 0; j < m; j++) add(j)
  } else {
    // The longest lines in common, from the end.
    const w = m + 1
    const len = new Uint32Array((n + 1) * w)
    for (let i = n - 1; i >= 0; i--) for (let j = m - 1; j >= 0; j--) len[i * w + j] = a[start + i] === b[start + j] ? len[(i + 1) * w + j + 1] + 1 : Math.max(len[(i + 1) * w + j], len[i * w + j + 1])
    let i = 0
    let j = 0
    while (i < n || j < m) {
      if (i < n && j < m && a[start + i] === b[start + j]) {
        out.push({ kind: "same", text: a[start + i], was: start + i + 1, now: start + j + 1 })
        i++
        j++
      } else if (i < n && (j >= m || len[(i + 1) * w + j] >= len[i * w + j + 1])) gone(i++)
      else add(j++)
    }
  }
  for (let k = end; k > 0; k--) out.push({ kind: "same", text: a[a.length - k], was: a.length - k + 1, now: b.length - k + 1 })
  return out
}

// hunksOf are the changes with a few lines around each.
export function hunksOf(diff: DiffLine[], around = 2): DiffLine[][] {
  const near = diff.map(() => false)
  diff.forEach((l, i) => {
    if (l.kind !== "same") for (let k = Math.max(0, i - around); k <= Math.min(diff.length - 1, i + around); k++) near[k] = true
  })
  const out: DiffLine[][] = []
  diff.forEach((l, i) => {
    if (!near[i]) return
    if (i === 0 || !near[i - 1]) out.push([])
    out[out.length - 1].push(l)
  })
  return out
}

// changesOf are the files that differ, each with its hunks.
export function changesOf(was: TextFile[], now: TextFile[]): { name: string; kind: "changed" | "added" | "removed"; hunks: DiffLine[][] }[] {
  const names = [...new Set([...now, ...was].map((f) => f.name))]
  return names.flatMap((name) => {
    const a = was.find((f) => f.name === name)
    const b = now.find((f) => f.name === name)
    if (a && b && a.text === b.text) return []
    const hunks = hunksOf(diffOf(a?.text ?? "", b?.text ?? ""))
    // Only the end of the last line, or an empty file.
    if (a && b && !hunks.length) return []
    return [{ name, kind: !a ? ("added" as const) : !b ? ("removed" as const) : ("changed" as const), hunks }]
  })
}

// What the daemon writes instead of a value that looks secret.
const hiddenValue = "•••"

// withShown puts the hidden values into a text that may have been changed
// since: a line that is still as it was shown gets its value. shown and full
// are the same file without and with them.
export function withShown(text: string, shown: string, full: string): string {
  if (text === shown) return full
  const s = shown.split("\n")
  const f = full.split("\n")
  const fits = (line: string | undefined, real: string) => line === undefined || line === real || (line.includes(hiddenValue) && real.startsWith(line.slice(0, line.indexOf(hiddenValue))))
  const by = new Map<string, string[]>()
  let at = 0
  s.forEach((line, i) => {
    const from = at++
    if (line === f[from]) return
    // A value can go over several lines: until the next one that is known.
    while (at < f.length && !fits(s[i + 1], f[at])) at++
    by.set(line, [...(by.get(line) ?? []), f.slice(from, at).join("\n")])
  })
  return text
    .split("\n")
    .map((l) => by.get(l)?.shift() ?? l)
    .join("\n")
}

// ---- the plan

export const portWords = (p: PlanPort) => `${p.range || p.host || "a free port"} → ${p.container}${p.protocol && p.protocol !== "tcp" ? `/${p.protocol}` : ""}`

// sameThings: a plan makes what another one does, so a yes to one is a yes to
// the other.
export const sameThings = (a: Plan, b: Plan) => {
  const of = (p: Plan) => JSON.stringify([p.name, p.services, p.volumes, p.networks, p.warnings, p.refused, p.errors, p.missing])
  return a.ok && b.ok && of(a) === of(b)
}

// toFill are the variables that want a field: those without a value, and
// those that were filled in here.
export const toFill = (p: Plan, values: Record<string, string>) => p.variables.filter((v) => !v.set || values[v.name] !== undefined)

// withPort is the file with another port on a line, or none when that line
// does not have it (it can come from a ${VARIABLE}).
export function withPort(text: string, p: Problem): string | undefined {
  if (!p.line || !p.port || !p.free_port || p.file) return undefined
  const lines = text.split("\n")
  const line = lines[p.line - 1] ?? ""
  // The last one is the container's: "80:80" is not "80:81".
  const at = new RegExp(`(?<!\\d)${p.port}(?=:\\d)|(?<=published:\\s*["']?)${p.port}(?!\\d)`)
  if (!at.test(line)) return undefined
  lines[p.line - 1] = line.replace(at, String(p.free_port))
  return lines.join("\n")
}

export function planWords(p: Plan): string {
  const on = p.services.filter((s) => s.on)
  const n = on.reduce((all, s) => all + s.containers.length, 0)
  const pull = new Set(on.filter((s) => !s.here).map((s) => s.image)).size
  return [plural(n, "container"), p.volumes.length > 0 && plural(p.volumes.length, "volume"), pull > 0 ? `${plural(pull, "image")} to download` : "no download"].filter(Boolean).join(", ")
}

// ---- a job

export const jobOver = (j: ComposeJob | undefined) => !!j?.ended

export const serviceWords: Record<ServiceState, { word: string; tone: Tone }> = {
  waiting: { word: "Waiting", tone: "idle" },
  starting: { word: "Starting", tone: "idle" },
  checking: { word: "Checking its health", tone: "idle" },
  running: { word: "Running", tone: "ok" },
  done: { word: "Done", tone: "ok" },
  failed: { word: "Failed", tone: "bad" },
  unknown: { word: "Not known", tone: "warn" },
}

const verbs: Record<JobKind, string> = { up: "Starting", edit: "Changing", update: "Updating", start: "Starting", remove: "Removing" }

// at is the place, which a server has said in the title.
export function jobTitle(j: ComposeJob, at = ""): string {
  const it = j.project + onPlace(at)
  switch (j.state) {
    case "running":
      return `${it} is running`
    case "removed":
      return `${it} is removed`
    case "cancelled":
      return "Cancelled"
    case "trouble":
      return `Not all of ${it} works`
    case "failed":
      return { up: `${it} could not be started`, start: `${it} could not be started`, edit: `${it} was not changed`, update: `${it} was not updated`, remove: `${it} could not be removed` }[j.kind]
    case "unknown":
      return j.kind === "remove" ? `It is not known what of ${it} is gone` : `It is not known how ${it} is`
  }
  return `${verbs[j.kind]} ${it}`
}

// jobText is the line under the title.
export function jobText(j: ComposeJob): string {
  if (j.waits) return j.waits
  const list = j.services
  const ready = list.filter((s) => s.state === "running" || s.state === "done").length
  switch (j.state) {
    case "pulling":
      return "Downloading images. Nothing is started before they are all here."
    case "starting":
      return `${ready} of ${list.length} ready`
    case "watching":
      return "All are started. Waiting to see that they stay up."
    case "removing":
      return "Stopping its containers and removing them"
    case "unknown":
      return j.error ?? ""
    case "failed":
      // Some of it may be gone.
      if (j.kind === "remove") return j.error ?? ""
      return `${j.error ?? ""} ${madeCount(j) ? "" : j.kind === "up" ? "Nothing was made." : "What was there before still is."}`.trim()
    case "trouble": {
      const bad = list.filter((s) => s.state === "failed").map((s) => s.name)
      return bad.length && !j.code ? `${nameList(bad)} failed.` : (j.error ?? "")
    }
    case "cancelled":
      return madeCount(j) ? "What was made by then is still there." : j.kind === "up" ? "Nothing was made." : "What was there before still is."
    case "running":
      return list.length === 1 ? "Its container is up." : `All ${list.length} services are up.`
  }
  return ""
}

export const madeCount = (j: ComposeJob) => j.made.containers.length + j.made.volumes.length + j.made.networks.length

export function madeWords(j: ComposeJob): string {
  const n = (list: string[], one: string) => (list.length ? plural(list.length, one) : "")
  return [n(j.made.containers, "container"), n(j.made.volumes, "volume"), n(j.made.networks, "network")].filter(Boolean).join(", ")
}

export function imageWords(i: JobImage): string {
  if (i.state === "failed") return i.error ?? "Failed"
  if (i.state === "done") return i.total ? size(i.total) : "There already"
  if (i.total) return `${size(i.done)} of ${size(i.total)}`
  return i.state === "pulling" ? "Looking for it" : "Waiting"
}
