// Server setup (M4b, internal/serversetup): turning a new server into a ready
// one. A look (read-only), a choice of steps, a plan the user reads, and a
// run that is followed. Types mirror .hq/docs/server-setup.md. No React
// here, so bun test can drive it.

import { ServerCogIcon } from "lucide-react"

import {
  ApiError,
  request,
  type HostStatus,
  type HostsResponse,
} from "@/lib/api"
import type { Forward } from "@/lib/aws-databases"
import { registerCommandProvider, type CommandItem } from "@/lib/commands"
import { sentence } from "@/lib/format"
import { isLoopback } from "@/lib/forwards"
import { hostsKeys } from "@/lib/hosts"
import type { KeyDetail } from "@/lib/keys-api"
import { buildPath, withSearch } from "@/lib/paths"
import { programLine, shellLine } from "@/lib/program"
import type { QueryCache } from "@/lib/query"
import { errorCode } from "@/lib/sync"
import type { Tone } from "@/lib/tone"

// ---- types

export type PluginInput = {
  id: string
  label: string
  kind: "text" | "host" | "email" | "select" | "bool" | (string & {})
  required?: boolean
  default?: string
  options?: string[] | null
  help?: string
}
export type Port = { port: number; proto: string; why?: string }
export type Plugin = {
  id: string
  name: string
  version: string
  summary: string
  os: string[]
  needs?: string[] | null
  conflicts?: string[] | null
  ports?: Port[] | null
  inputs?: PluginInput[] | null
  trusts?: string
  notes?: string[] | null
  base: boolean
  // optional: nobody has to have it (swap, the host name, every addon).
  optional: boolean
  // guarded: the server puts it back unless a new login works.
  guarded: boolean
  hash: string
  files: { name: string; text: string }[]
}

export type Look = {
  at: string
  os: {
    id: string
    version: string
    name: string
    supported: boolean
    why?: string
  }
  arch: string
  user: string
  root: boolean
  sudo: "none" | "password" | "free"
  new: boolean
  reasons?: string[] | null
  ssh: {
    ports: number[]
    // "": ferrybox could not read sshd's settings.
    root_login: "yes" | "prohibit-password" | "no" | "" | (string & {})
    password_login: boolean
  }
  firewall:
    "none" | "ufw" | "firewalld" | "nftables" | "unknown" | (string & {})
  docker: boolean
  swap_mb: number
  // 0 or absent: not known (a look by an older ferrybox).
  memory_mb?: number
  disk_free_mb?: number
  hostname: string
  timezone: string
  reboot_needed: boolean
  applied?: { id: string; version: string; at: string }[] | null
  steps?: Record<string, "done" | "todo" | "unknown"> | null
  // blocked is why an addon does not fit on this server, by its id.
  blocked?: Record<string, string> | null
}

export type PlanRequest = {
  steps: { id: string; inputs: Record<string, string> }[]
  key?: string
}
export type After = {
  host_entry: "changed" | "shown" | (string & {})
  lines?: string
}
export type PlanStep = {
  id: string
  name: string
  version: string
  state: "done" | "todo"
  guarded: boolean
  summary: string
  ports?: Port[] | null
  trusts?: string
  notes?: string[] | null
}
export type Plan = {
  hash: string
  host: string
  steps: PlanStep[]
  guard_seconds: number
  after?: After
  warnings?: string[] | null
  problems?: string[] | null
}

export type RunState =
  "running" | "done" | "failed" | "cancelled" | "unknown" | "interrupted"
export type StepState =
  "waiting" | "running" | "done" | "skipped" | "failed" | "put_back" | "unknown"
export type RunStep = {
  id: string
  name: string
  state: StepState
  guarded: boolean
  started?: string
  ended?: string
  detail?: string
  facts?: Record<string, string> | null
}
// stopping: a stop was asked for, and the step under way still ends.
export type SetupRun = {
  id: string
  host: string
  state: RunState
  // guard_seconds is the plan's.
  guard_seconds: number
  stopping: boolean
  started: string
  ended?: string
  error?: string
  steps: RunStep[]
  after?: After
}

export type HostSetup = { look: Look | null; runs: SetupRun[] | null }
export type StepLog = { text: string; next: number; done: boolean }

// ---- calls

const ref = (s: string) => encodeURIComponent(s)

export const setupKeys = {
  plugins: "/v1/plugins",
  host: (name: string) => `/v1/hosts/${ref(name)}/setup`,
  runs: "/v1/setup-runs",
  run: (id: string) => `/v1/setup-runs/${ref(id)}`,
  log: (id: string, step: string) =>
    `/v1/setup-runs/${ref(id)}/log?step=${ref(step)}`,
}

export const setupApi = {
  look: (host: string) => request<Look>("POST", `${setupKeys.host(host)}/look`),
  plan: (host: string, r: PlanRequest) =>
    request<Plan>("POST", `${setupKeys.host(host)}/plan`, r),
  // password is the dashboard's: only a start that was confirmed carries it,
  // in the body, and nothing here keeps it.
  start: (host: string, r: PlanRequest, confirm?: string, password?: string) =>
    request<SetupRun>(
      "POST",
      withSearch(`${setupKeys.host(host)}/runs`, { confirm }),
      confirm ? { ...r, password } : r
    ),
  log: (id: string, step: string, after: number) =>
    request<StepLog>("GET", `${setupKeys.log(id, step)}&after=${after}`),
  resume: (id: string) =>
    request<SetupRun>("POST", `${setupKeys.run(id)}/resume`),
  cancel: (id: string) =>
    request<SetupRun>("POST", `${setupKeys.run(id)}/cancel`),
}

// What a look, a start or an end of a run makes stale: the host's entry may
// have a new user, and the run shows in Activity.
export const setupTouches = [
  "/v1/hosts",
  setupKeys.runs,
  "/v1/activity",
  "/v1/prompts",
]

// ---- pages

export type SetupStage = "found" | "choose" | "review" | "run"

// setupPath is a host's setup page: a stage of a new setup, or a run.
export const setupPath = (
  host: string,
  at: { stage?: "choose" | "review"; run?: string } = {}
) =>
  withSearch(buildPath("/ssh/hosts/:name/setup", { name: host }), {
    stage: at.stage,
    run: at.run,
  })

// canSetUp leaves out what is a host for ssh but no server to log in to: a
// code host.
export const canSetUp = (h: Pick<HostStatus, "user" | "hostname">) =>
  h.user !== "git"

// setupCommands finds a host's setup page in the command box, after the
// hosts themselves.
export function setupCommands(cache: QueryCache): CommandItem[] {
  return cache
    .data<HostsResponse>((k) => k === hostsKeys.list)
    .flatMap(({ data }) => data.hosts)
    .filter((h) => !h.shadowed && canSetUp(h))
    .map((h) => ({
      id: `host-setup:${h.name}`,
      group: "Hosts",
      label: `Set up ${h.name}`,
      hint: "server setup",
      keywords: [
        "new server",
        "vps",
        "docker",
        "firewall",
        "addons",
        "install",
      ],
      icon: ServerCogIcon,
      href: setupPath(h.name),
    }))
}
registerCommandProvider("server-setup", setupCommands)

// ---- what a look says

export type Verdict = {
  id: "unsupported" | "sudo" | "ready" | "new" | "used"
  tone: Tone
  title: string
  // why is one line under the title.
  why?: string
  // next is what to do about it, when the page does not say it in steps.
  next?: string
  // stop: nothing can be set up until this is solved.
  stop: boolean
}

export function verdict(l: Look): Verdict {
  if (!l.os.supported)
    return {
      id: "unsupported",
      tone: "idle",
      title: "ferrybox cannot set this server up",
      why: l.os.why
        ? said(l.os.why)
        : `It runs ${l.os.name}. ferrybox sets up Ubuntu 22.04, 24.04 and 26.04, and Debian 12 and 13.`,
      next: "To set it up, install one of these on it first, then look again.",
      stop: true,
    }
  if (!l.root && l.sudo !== "free")
    return {
      id: "sudo",
      tone: "warn",
      title:
        l.sudo === "password"
          ? `sudo asks ${l.user} for a password`
          : `${l.user} may not use sudo`,
      why: "The setup needs root on the server, and ferrybox never takes or sends a password for it.",
      stop: true,
    }
  if (l.applied?.length)
    return {
      id: "ready",
      tone: "ok",
      title: "This server is set up",
      stop: false,
    }
  if (l.new)
    return {
      id: "new",
      tone: "warn",
      title: "This server looks new",
      why: "Set it up before you put anything on it.",
      stop: false,
    }
  return {
    id: "used",
    tone: "idle",
    title: "This server is in use already",
    why: "You can still set it up. Only what you pick changes, and what is done already is left as it is.",
    stop: false,
  }
}

// sudoLine lets user use sudo without a password: a file for visudo, which
// refuses a line that would break sudo.
export const sudoLine = (user: string) => `${user} ALL=(ALL) NOPASSWD:ALL`

export const appliedAt = (l: Look): string | undefined =>
  l.applied?.map((a) => a.at).sort((a, b) => Date.parse(b) - Date.parse(a))[0]

export type Finding = {
  label: string
  value: string
  tone: Tone
  note?: string
}

// findings are what a look found, each with what it means.
export function findings(l: Look): Finding[] {
  // What the setup would do is only said where it can run.
  const would = (note: string) => (l.os.supported ? note : undefined)
  const out: Finding[] = [
    {
      label: "System",
      value: `${l.os.name}${l.arch ? `, ${l.arch}` : ""}`,
      tone: l.os.supported ? "ok" : "idle",
    },
  ]
  out.push(
    l.root
      ? {
          label: "You log in as",
          value: l.user || "root",
          tone: "warn",
          note: would("The setup makes a user of your own"),
        }
      : {
          label: "You log in as",
          value: l.user,
          tone: l.sudo === "free" ? "ok" : "warn",
          note:
            l.sudo === "free"
              ? "Can use sudo without a password"
              : l.sudo === "password"
                ? "sudo asks for a password"
                : "Cannot use sudo",
        }
  )
  const root = l.ssh.root_login
  out.push(
    root === ""
      ? { label: "Root login", value: "Not known", tone: "idle" }
      : root === "no"
        ? { label: "Root login", value: "Off", tone: "ok" }
        : {
            label: "Root login",
            value: root === "prohibit-password" ? "With a key only" : "Allowed",
            tone: "warn",
            note: would("The setup turns it off"),
          }
  )
  out.push(
    l.ssh.password_login
      ? {
          label: "Password login",
          value: "Allowed",
          tone: "warn",
          note: would("Anyone can try passwords. The setup turns it off"),
        }
      : root === ""
        ? { label: "Password login", value: "Not known", tone: "idle" }
        : { label: "Password login", value: "Off", tone: "ok" }
  )
  out.push(
    l.firewall === "none"
      ? {
          label: "Firewall",
          value: "None",
          tone: "warn",
          note: would("The setup turns one on"),
        }
      : l.firewall === "ufw"
        ? { label: "Firewall", value: "On (ufw)", tone: "ok" }
        : l.firewall === "unknown"
          ? { label: "Firewall", value: "Not known", tone: "idle" }
          : {
              label: "Firewall",
              value: l.firewall,
              tone: "ok",
              note: would("Yours. ferrybox leaves it alone"),
            }
  )
  if (l.reboot_needed)
    out.push({
      label: "Restart",
      value: "Needed",
      tone: "warn",
      note: "Updates wait for it. Restart it when it suits you: sudo reboot",
    })
  out.push({
    label: "SSH port",
    value: l.ssh.ports.join(", ") || "22",
    tone: "idle",
  })
  if (l.memory_mb)
    out.push({ label: "Memory", value: sizeOf(l.memory_mb), tone: "idle" })
  if (l.disk_free_mb)
    out.push({
      label: "Free disk",
      value: sizeOf(l.disk_free_mb),
      tone: "idle",
    })
  out.push({ label: "Swap", value: sizeOf(l.swap_mb), tone: "idle" })
  out.push({
    label: "Docker",
    value: l.docker ? "Installed" : "Not installed",
    tone: "idle",
  })
  if (l.hostname)
    out.push({ label: "Host name", value: l.hostname, tone: "idle" })
  if (l.timezone)
    out.push({ label: "Time zone", value: l.timezone, tone: "idle" })
  return out
}

const sizeOf = (mb: number) =>
  mb <= 0
    ? "None"
    : mb >= 1000
      ? `${Math.round(mb / 102.4) / 10} GB`
      : `${mb} MB`

// staleLook: a setup ran after the look, so the server is not as it says.
export const staleLook = (s: HostSetup): boolean =>
  !!s.look &&
  (s.runs ?? []).some(
    (r) => Date.parse(r.ended ?? r.started) > Date.parse(s.look!.at)
  )

// ---- choosing

// The server fills this one in, from the key that is picked.
const fromKey = (p: Pick<Plugin, "id">, i: Pick<PluginInput, "id">) =>
  p.id === "user" && i.id === "public_key"
export const questions = (p: Plugin): PluginInput[] =>
  (p.inputs ?? []).filter((i) => !fromKey(p, i))

export type Choice = {
  picked: Record<string, boolean>
  inputs: Record<string, Record<string, string>>
  // key is a ferrybox key's name; undefined until one is picked.
  key?: string
}

const nameOf = (all: Plugin[], id: string) =>
  all.find((p) => p.id === id)?.name ?? id

// isDone: the server has it already.
export function isDone(l: Look, p: Pick<Plugin, "id">): boolean {
  const s = l.steps?.[p.id]
  return s ? s === "done" : !!l.applied?.some((a) => a.id === p.id)
}
// The host name and the time zone can be set to another value at any time.
export const isLocked = (l: Look, p: Pick<Plugin, "id">) =>
  isDone(l, p) && p.id !== "hostname" && p.id !== "timezone"

// needsOf: turning root's login off needs another user who may use sudo.
export function needsOf(l: Look, p: Plugin): string[] {
  const needs = p.needs ?? []
  return p.id === "sshd" &&
    (l.root || l.sudo !== "free") &&
    !needs.includes("user")
    ? [...needs, "user"]
    : needs
}

const clash = (a: Plugin, b: Plugin) =>
  !!a.conflicts?.includes(b.id) || !!b.conflicts?.includes(a.id)

// blockedBy is why a step cannot be picked now, or undefined.
export function blockedBy(
  all: Plugin[],
  l: Look,
  c: Choice,
  p: Plugin,
  seen: string[] = []
): string | undefined {
  if (isLocked(l, p)) return undefined
  if (p.os?.length && !p.os.includes(l.os.id)) return `Not for ${l.os.name}`
  if (
    p.id === "firewall" &&
    l.firewall !== "none" &&
    l.firewall !== "ufw" &&
    l.firewall !== "unknown"
  )
    return `${l.firewall} manages this server's firewall. ferrybox leaves it alone.`
  const other = all.find(
    (x) => x.id !== p.id && clash(p, x) && (c.picked[x.id] || isDone(l, x))
  )
  if (other)
    return isDone(l, other)
      ? `Does not work with ${other.name}, which is on this server`
      : `Does not work with ${other.name}, which you picked`
  const unfit = l.blocked?.[p.id]
  if (unfit) return said(unfit)
  for (const id of needsOf(l, p)) {
    const n = all.find((x) => x.id === id)
    if (!n) return `Needs ${id}, which this ferrybox does not have`
    if (seen.includes(id) || isDone(l, n)) continue
    const why = blockedBy(all, l, c, n, [...seen, p.id])
    if (why) return `Needs ${n.name}, which cannot be picked`
  }
  return undefined
}

// startChoice: every base step that is not optional or done, and the key
// the host logs in with now.
export function startChoice(
  all: Plugin[],
  l: Look,
  keys: Pick<KeyDetail, "name">[] = [],
  current?: string
): Choice {
  const c: Choice = {
    picked: {},
    inputs: {},
    key: current ?? (keys.length === 1 ? keys[0].name : undefined),
  }
  for (const p of all) {
    c.inputs[p.id] = Object.fromEntries(
      questions(p).map((i) => [
        i.id,
        i.default ?? (i.kind === "bool" ? "false" : ""),
      ])
    )
  }
  for (const p of all)
    if (!p.optional && !isLocked(l, p) && !blockedBy(all, l, c, p))
      c.picked[p.id] = true
  return prune(all, l, c)
}

// prune takes out what lost something it needs.
function prune(all: Plugin[], l: Look, c: Choice): Choice {
  const picked = { ...c.picked }
  for (let again = true; again;) {
    again = false
    for (const p of all) {
      if (!picked[p.id]) continue
      const lost = needsOf(l, p).some((id) => !picked[id] && !isDone(l, { id }))
      if (lost) {
        picked[p.id] = false
        again = true
      }
    }
  }
  return { ...c, picked }
}

// pick turns a step on, with all it needs, or off, with all that needs it.
export function pick(
  all: Plugin[],
  l: Look,
  c: Choice,
  id: string,
  on: boolean
): Choice {
  const p = all.find((x) => x.id === id)
  if (!p || isLocked(l, p)) return c
  if (!on) return prune(all, l, { ...c, picked: { ...c.picked, [id]: false } })
  if (blockedBy(all, l, c, p)) return c
  const picked = { ...c.picked }
  const add = (x: Plugin) => {
    if (picked[x.id]) return
    picked[x.id] = true
    for (const n of needsOf(l, x)) {
      const y = all.find((z) => z.id === n)
      if (y && !isDone(l, y)) add(y)
    }
  }
  add(p)
  return { ...c, picked }
}

// needNames are the names of what p brings along.
export const needNames = (all: Plugin[], l: Look, p: Plugin) =>
  needsOf(l, p)
    .filter((id) => !isDone(l, { id }))
    .map((id) => nameOf(all, id))

export const pickedPlugins = (all: Plugin[], c: Choice) =>
  [...all.filter((p) => p.base), ...all.filter((p) => !p.base)].filter(
    (p) => c.picked[p.id]
  )

export function openedPorts(plugins: Pick<Plugin, "ports">[]): string[] {
  const seen = plugins
    .flatMap((p) => p.ports ?? [])
    .map((p) =>
      p.proto && p.proto !== "tcp" ? `${p.port}/${p.proto}` : String(p.port)
    )
  return [...new Set(seen)]
}
export const portText = (p: Port) =>
  `${p.port}${p.proto && p.proto !== "tcp" ? `/${p.proto}` : ""}${p.why ? ` (${p.why})` : ""}`

// ---- checking what was filled in (the server checks again, more strictly)

const hostText =
  /^(?=.{1,253}$)[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]{0,61}[A-Za-z0-9])?)*$/

export function inputProblem(
  plugin: string,
  i: PluginInput,
  value: string
): string | undefined {
  const v = value.trim()
  if (i.kind === "bool") return undefined
  if (!v) return i.required ? "Fill this in." : undefined
  if ([...v].some((c) => c < " " || c === "\x7f"))
    return "Use one line of plain text."
  if (plugin === "user" && i.id === "name") {
    if (v === "root") return "Pick a name other than root."
    if (!/^[a-z]/.test(v)) return "Start with a small letter."
    if (!/^[a-z0-9_-]+$/.test(v))
      return "Use small letters, digits, - and _ only."
    if (v.length > 31) return "Use at most 31 characters."
  }
  if (i.kind === "host" && !hostText.test(v))
    return "Use a name such as app.example.com."
  if (i.kind === "email" && !/^[^\s@]+@[^\s@]+\.[^\s@]+$/.test(v))
    return "Use an email address."
  if (i.kind === "select" && i.options?.length && !i.options.includes(v))
    return "Pick one."
  return undefined
}

export type ChoiceProblems = {
  inputs: Record<string, string>
  key?: string
  none?: string
}
export const inputKey = (plugin: string, input: string) => `${plugin}.${input}`

export function choiceProblems(
  all: Plugin[],
  c: Choice,
  keys: Pick<KeyDetail, "name">[]
): ChoiceProblems {
  const out: ChoiceProblems = { inputs: {} }
  const mine = pickedPlugins(all, c)
  for (const p of mine)
    for (const i of questions(p)) {
      const why = inputProblem(p.id, i, c.inputs[p.id]?.[i.id] ?? "")
      if (why) out.inputs[inputKey(p.id, i.id)] = why
    }
  if (c.picked.user && !keys.some((k) => k.name === c.key))
    out.key = "Pick the key this user logs in with."
  if (!mine.length) out.none = "Pick at least one step."
  return out
}
export const hasChoiceProblems = (p: ChoiceProblems) =>
  !!p.key || !!p.none || Object.keys(p.inputs).length > 0

// planRequest is the choice as the daemon takes it. A question left empty is
// left out.
export function planRequest(all: Plugin[], c: Choice): PlanRequest {
  const steps = pickedPlugins(all, c).map((p) => ({
    id: p.id,
    inputs: Object.fromEntries(
      questions(p)
        .map((i): [string, string] => [
          i.id,
          (c.inputs[p.id]?.[i.id] ?? "").trim(),
        ])
        .filter(([, v]) => v !== "")
    ),
  }))
  return { steps, ...(c.picked.user && c.key ? { key: c.key } : {}) }
}

// ---- starting: the yes is for exactly the plan that was read

export type StartAsk = { confirm: string; expires: string; plan: Plan }
export type StartResult =
  // The daemon asks; changed: its plan is not the one that was read, or it
  // cannot start any more (no token then, and the plan says why).
  | { is: "asked"; ask: StartAsk; changed: boolean }
  | { is: "started"; run: SetupRun }

type Post = (confirm?: string, password?: string) => Promise<SetupRun>

const askIn = (e: unknown): StartAsk | undefined => {
  if (
    !(e instanceof ApiError) ||
    e.status !== 409 ||
    !e.body ||
    typeof e.body !== "object"
  )
    return undefined
  const b = e.body as Partial<StartAsk>
  return b.plan
    ? { confirm: b.confirm ?? "", expires: b.expires ?? "", plan: b.plan }
    : undefined
}
const asked = (ask: StartAsk, read: string): StartResult => ({
  is: "asked",
  ask,
  changed: !ask.confirm || ask.plan.hash !== read,
})

// askStart sends the request without a token: the daemon starts nothing and
// answers with one. read is the hash of the plan on screen.
export async function askStart(post: Post, read: string): Promise<StartResult> {
  try {
    return { is: "started", run: await post() }
  } catch (e) {
    const ask = askIn(e)
    if (!ask) throw e
    return asked(ask, read)
  }
}

// confirmStart sends the token back, with the dashboard password. For one that ran out, was used, or is for
// a plan that changed since, the daemon sends a new one with the plan as it is
// now, and the user says yes again. A wrong password leaves the token good.
export async function confirmStart(
  post: Post,
  ask: StartAsk,
  password: string
): Promise<StartResult> {
  try {
    return { is: "started", run: await post(ask.confirm, password) }
  } catch (e) {
    const fresh = askIn(e)
    if (!fresh) throw e
    return asked(fresh, ask.plan.hash)
  }
}

// passwordProblem is what to say at the password's field, with the command
// that helps, or undefined when the start failed for another reason.
export function passwordProblem(
  e: unknown
): { text: string; command?: string } | undefined {
  switch (errorCode(e)) {
    case "password_wrong":
      return { text: "That is not the dashboard password. Try again." }
    case "password_not_set":
      return {
        text: "The dashboard has no password yet. Set one in a terminal with",
        command: "password",
      }
    case "password_wait": {
      const min = Math.ceil(((e as ApiError).retryAfter ?? 60) / 60)
      return {
        text: `Too many wrong passwords. Try again in ${min <= 1 ? "a minute" : `${min} minutes`}.`,
      }
    }
  }
  return undefined
}

// ---- ssh's question about a server's key

// askedHostKey: ssh gave up because nobody said that a new server's key is to
// be trusted. Only a terminal can answer that. A key that changed is another
// matter: ferrybox says what to do about it.
export const askedHostKey = (e: string | undefined): boolean =>
  !!e &&
  /host key verification failed/i.test(e) &&
  !/has changed|strict checking/i.test(e)

// ---- a run

export const stepStates: Record<StepState, { label: string; tone: Tone }> = {
  waiting: { label: "Waiting", tone: "idle" },
  running: { label: "Running", tone: "ok" },
  done: { label: "Done", tone: "ok" },
  skipped: { label: "Skipped", tone: "idle" },
  failed: { label: "Failed", tone: "bad" },
  put_back: { label: "Put back", tone: "warn" },
  unknown: { label: "Not known", tone: "warn" },
}

const over = (s: RunStep) => s.state === "done" || s.state === "skipped"
export const runProgress = (r: Pick<SetupRun, "steps">) => ({
  done: r.steps.filter(over).length,
  total: r.steps.length,
})

// focusStep is the step to look at: the one that runs, the one that went
// wrong, else the last that ran.
export function focusStep(r: Pick<SetupRun, "steps">): RunStep | undefined {
  return (
    r.steps.find((s) => s.state === "running") ??
    r.steps.find(
      (s) =>
        s.state === "failed" || s.state === "put_back" || s.state === "unknown"
    ) ??
    r.steps.filter((s) => s.state !== "waiting").at(-1) ??
    r.steps[0]
  )
}

export const canResume = (r: Pick<SetupRun, "state">) =>
  r.state !== "running" && r.state !== "done"

// said is a message of the server or the daemon as a sentence. A name at its
// start (a file, www-data, web1) keeps its letters.
export const said = (s: string) => (/^[a-z]+[-._/\d]/.test(s) ? s : sentence(s))

export type RunWords = {
  title: string
  tone: Tone
  what: string
  next?: string
}

// runWords is how a run goes or ended, and what to do next.
export function runWords(r: SetupRun): RunWords {
  const { done, total } = runProgress(r)
  const at = focusStep(r)
  const step = at?.name ?? "A step"
  switch (r.state) {
    case "running": {
      const title = `Setting up ${r.host}`
      if (r.stopping)
        return {
          title,
          tone: "ok",
          what: `Stopping after ${at?.state === "running" || at?.state === "unknown" ? at.name : "this step"}`,
          next: "The step that runs is finished first. What is done stays, and you can resume later.",
        }
      // The connection dropped in a guarded step: ferrybox waits until the
      // server has kept the change or put it back, then asks.
      if (at?.state === "unknown")
        return {
          title,
          tone: "warn",
          what: `Lost touch during ${at.name}, trying again`,
          next: "The server keeps the change or puts it back by itself. ferrybox waits for that, then logs in to see which. You can close this page.",
        }
      return {
        title,
        tone: "ok",
        what:
          at?.state === "running"
            ? `Step ${r.steps.indexOf(at) + 1} of ${total}: ${at.name}`
            : "Starting",
        next: "You can close this page: the setup goes on.",
      }
    }
    case "done":
      return {
        title: `${r.host} is set up`,
        tone: "ok",
        what: `${done} of ${total} steps done`,
      }
    case "cancelled":
      return {
        title: "You stopped the setup",
        tone: "idle",
        what: `${done} of ${total} steps done`,
        next: "What is done stays. Resume does the rest.",
      }
    case "interrupted":
      return {
        title: `ferrybox lost touch with ${r.host}`,
        tone: "warn",
        what: r.error ? said(r.error) : "The connection dropped.",
        next: "The step it was in goes on by itself on the server. Resume picks it up where it is; nothing runs twice.",
      }
    case "unknown":
      return {
        title: `ferrybox does not know how ${step} ended`,
        tone: "warn",
        what: at?.detail
          ? said(at.detail)
          : r.error
            ? said(r.error)
            : "The connection dropped before the server could answer.",
        next: !at?.guarded
          ? "Look at the server again, then resume."
          : `Without a word from ferrybox, the server puts its old settings back within ${r.guard_seconds} seconds. Look at it again after that, then resume.`,
      }
    case "failed":
      // It ended between steps: often before the first, at the login.
      if (at?.state !== "failed" && at?.state !== "put_back")
        return {
          title: `The setup of ${r.host} failed`,
          tone: "bad",
          what: r.error ? said(r.error) : "ferrybox could not go on.",
          next: "What was done stays. Fix the cause, then resume.",
        }
      if (at.state === "put_back")
        return {
          title: "The server put its old settings back",
          tone: "warn",
          what: at.detail
            ? said(at.detail)
            : `The new login did not work after ${step}.`,
          next: `You can log in as before. Check that the key and user are right, then resume to try ${step} again, or start a new setup without it.`,
        }
      return {
        title: `${step} failed`,
        tone: "bad",
        what: at?.detail
          ? said(at.detail)
          : r.error
            ? said(r.error)
            : "The log says why.",
        next: "Nothing after it ran, and what was done stays. Read the log, fix the cause, then resume.",
      }
  }
  return { title: String(r.state), tone: "idle", what: r.error ?? "" }
}

// guardLeft is how long, in seconds, the server may still put a guarded step
// back; 0 when it is over.
export function guardLeft(
  s: Pick<RunStep, "started" | "ended"> | undefined,
  seconds: number,
  now: number
): number {
  const from = Date.parse(s?.ended ?? s?.started ?? "")
  return Number.isNaN(from)
    ? 0
    : Math.max(0, Math.ceil((from + seconds * 1000 - now) / 1000))
}

// pollRun is how often to ask for a run. An interrupted one may be picked up
// by ferrybox itself.
export const pollRun = (r: Pick<SetupRun, "state"> | undefined) =>
  !r || r.state === "running"
    ? 1_000
    : r.state === "interrupted" || r.state === "unknown"
      ? 3_000
      : 30_000

export const activeRun = (s: HostSetup | undefined) =>
  (s?.runs ?? []).find((r) => r.state === "running")
export const lastRun = (s: HostSetup | undefined) =>
  activeRun(s) ??
  [...(s?.runs ?? [])].sort(
    (a, b) => Date.parse(b.started) - Date.parse(a.started)
  )[0]

// loginURL is where an addon asks the user to sign in: a fact the server
// printed, so only a plain https address counts.
export function loginURL(s: Pick<RunStep, "facts">): string | undefined {
  try {
    const u = new URL(s.facts?.login_url ?? "")
    return u.protocol === "https:" && !u.username && !u.password
      ? u.href
      : undefined
  } catch {
    return undefined
  }
}

export type AdminPage = {
  // ports are the server's; the page itself is on the first.
  ports: number[]
  // open: the page is open to the internet. Else only a tunnel reaches it.
  open: boolean
}

// adminPage is where an addon's own admin page is, once it runs. The server
// says it, so only plain ports count.
export function adminPage(
  s: Pick<RunStep, "facts" | "state">
): AdminPage | undefined {
  const { admin_ports: ports = "", admin_page: page } = s.facts ?? {}
  if (!/^\d{1,5}(,\d{1,5}){0,4}$/.test(ports)) return undefined
  if (s.state !== "done" && s.state !== "skipped") return undefined
  return { ports: ports.split(",").map(Number), open: page === "public" }
}

// adminTunnels are the commands that open a tunnel to every port of the page.
export const adminTunnels = (host: string, p: AdminPage): string =>
  p.ports
    .map((n) =>
      programLine(
        shellLine(["forwards", "add", host, "-L", `${n}:localhost:${n}`])
      )
    )
    .join("\n")

// tunnelTo is the saved tunnel from this computer's port to the server's own.
export const tunnelTo = (
  list: Forward[] | undefined,
  host: string,
  port: number
) =>
  list?.find(
    (f) =>
      !f.via &&
      f.kind === "L" &&
      f.host === host &&
      f.bindPort === port &&
      f.targetPort === port &&
      isLoopback(f.targetHost)
  )

// ---- the log

// mergeLog adds the next part. next is the daemon's offset (bytes), not the
// text's length. A step that runs again goes on in the same log.
export const mergeLog = (old: StepLog | undefined, part: StepLog): StepLog => ({
  ...part,
  text: (old?.text ?? "") + part.text,
})

// logLines is a log as a terminal would leave it: colours and cursor moves
// out, and a line that was written over (a progress bar) as it ended.
export function logLines(
  text: string,
  most = 2000
): { lines: string[]; cut: number } {
  const plain = text.replace(
    // eslint-disable-next-line no-control-regex
    /\x1b\[[0-?]*[ -/]*[@-~]|\x1b\][^\x07\x1b]*(?:\x07|\x1b\\)|\x1b[@-Z\\-_]/g,
    ""
  )
  const lines = plain
    .replace(/\n$/, "")
    .split("\n")
    .map((l) => l.replace(/\r+$/, "").split("\r").at(-1)!)
  if (!plain) return { lines: [], cut: 0 }
  return { lines: lines.slice(-most), cut: Math.max(0, lines.length - most) }
}
