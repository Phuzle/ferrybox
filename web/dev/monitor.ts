// The mock's monitoring (/v1/monitor), for the "monitoring" scenario. All
// figures are made up and worked out from the time, so the charts move on.
//
// ?monitor=<state> on the page's address (or MOCK_MONITOR) is how atlas is:
// ok, off, starting, quiet, password, stopped, missing, outdated, newer, left
// (the probe there takes no rules from this ferrybox), new (never switched
// on). ?look=<code> is what a look at a server finds (no_systemd, no_root,
// arch, os, old_kernel, no_probe, same, ssh, needs_password, host_key), or
// joins: others monitor it already. ?job=failed makes a switching fail. Each
// stays until another one is given.
//
// Another ferrybox monitors web-prod too. edge-1 has no systemd. On vault-2
// sudo asks for a password; any will do, but "wrong".

import type { HostStatus } from "../src/lib/api"
import type { HistoryRange } from "../src/lib/docker-api"
import type { Prompt } from "../src/lib/keys-api"
import type { MonitorCheck, MonitorContainer, MonitorDisk, MonitorEvent, MonitorHistory, MonitorHost, MonitorJob, MonitorOther } from "../src/lib/monitor"
import { iso } from "./fixtures/types"

const MB = 1024 ** 2
const GB = 1024 ** 3
const min = 60_000
const hour = 60 * min
const day = 24 * hour

export const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json", "Cache-Control": "no-store" } })
export const fail = (status: number, code: string, error: string, more: object = {}) => json(status, { error, code, ...more })
export const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))

export type MonitorCtx = {
  req: Request
  url: URL
  s: { hosts: { hosts: HostStatus[] }; prompts: Prompt[]; dockerServers?: { at: string }[] }
  p: Record<string, string>
  body: <T>() => Promise<T>
  confirm: (target: string, error: string, more?: object) => Response | undefined
  tell: (n: { kind: "server.alert" | "server.recovered" | "prompt.waiting"; severity: "warning" | "success" | "error"; title: string; body?: string; link?: string; key?: string }) => void
}
export type MonitorRoute = { method: string; pattern: string; handle: (c: MonitorCtx) => Response | Promise<Response> }

// asked is a parameter of the page's address, which every request names.
export function asked(c: { req: Request }, name: string): string | undefined {
  try {
    return new URL(c.req.headers.get("referer") ?? "").searchParams.get(name) ?? undefined
  } catch {
    return undefined
  }
}

// ---- what there is

const opened = Date.now()

type Box = { name: string; cpu: number; mem: number; limit: number; kills?: number[]; stopped?: boolean }
type Server = {
  host: string
  os: string
  cores: number
  mem: number
  system: number
  swap: number
  swapUsed: number
  disk: number
  diskUsed: number
  perDay: number
  // Days since its disk was cleaned.
  cleaned: number
  others?: MonitorDisk[]
  cpu: number
  net: [number, number]
  boxes: Box[]
  silent?: number
  seed: number
}
const box = (name: string, cpu: number, mem: number, limit = 0, more: Partial<Box> = {}): Box => ({ name, cpu, mem: mem * MB, limit: limit * MB, ...more })

const first: Server[] = [
  {
    host: "atlas", os: "Debian 13", cores: 6, mem: 11.7 * GB, system: 890 * MB, swap: 2 * GB, swapUsed: 140 * MB, disk: 118 * GB, diskUsed: 96.4 * GB, perDay: 2.4 * GB, cleaned: 16, cpu: 19, net: [124_000, 563_000], seed: 1,
    others: [{ mount: "/srv/tiles", size: 465 * GB, used: 187 * GB, per_day: 0.4 * GB, full_in_days: 690 }],
    boxes: [
      box("mariadb", 5.8, 1840, 3072),
      box("tileserver", 6.1, 1130, 2048),
      box("importer", 3.7, 655, 896, { kills: [opened - 52 * min, opened - 6 * hour - 17 * min, opened - 11 * hour - 8 * min, opened - 15 * hour - 36 * min] }),
      box("catalog", 1.9, 507, 1024),
      box("grafana", 0.7, 163),
      box("matomo", 0.4, 118, 640),
      box("nginx", 0.8, 43),
      box("mosquitto", 0.1, 11, 96),
      box("nightly-report", 0, 0, 512, { stopped: true }),
    ],
  },
  { host: "vault-2", os: "Ubuntu 22.04", cores: 1, mem: 1.9 * GB, system: 730 * MB, swap: 1.5 * GB, swapUsed: 95 * MB, disk: 491 * GB, diskUsed: 449 * GB, perDay: 8.1 * GB, cleaned: 27, cpu: 7, net: [2_700_000, 34_000], boxes: [], seed: 2 },
  { host: "web-prod", os: "Ubuntu 24.04", cores: 8, mem: 15.5 * GB, system: 1300 * MB, swap: 4 * GB, swapUsed: 260 * MB, disk: 156 * GB, diskUsed: 61 * GB, perDay: 0.21 * GB, cleaned: 71, cpu: 34, net: [730_000, 2_900_000], boxes: [box("storefront", 14.5, 2350, 4096), box("payments", 8.2, 1420, 3072), box("mailer", 1.7, 310, 768), box("traefik", 2.6, 88)], seed: 3 },
  { host: "db-prod", os: "Debian 12", cores: 12, mem: 62 * GB, system: 2100 * MB, swap: 8 * GB, swapUsed: 0, disk: 930 * GB, diskUsed: 512 * GB, perDay: 1.3 * GB, cleaned: 90, cpu: 27, net: [1_100_000, 1_600_000], boxes: [box("timescale", 22, 38_600, 49_152)], seed: 4 },
  { host: "mail", os: "AlmaLinux 9", cores: 3, mem: 5.7 * GB, system: 3400 * MB, swap: 2 * GB, swapUsed: 480 * MB, disk: 74 * GB, diskUsed: 43 * GB, perDay: 0.07 * GB, cleaned: 180, cpu: 13, net: [21_000, 29_000], boxes: [], seed: 5 },
  { host: "staging", os: "Ubuntu 24.04", cores: 2, mem: 7.6 * GB, system: 2600 * MB, swap: 0, swapUsed: 0, disk: 58 * GB, diskUsed: 26 * GB, perDay: 0.15 * GB, cleaned: 45, cpu: 16, net: [14_000, 19_000], boxes: [], silent: opened - 5 * hour - 3 * min, seed: 6 },
]

// ---- the state

const states = ["ok", "off", "starting", "quiet", "password", "stopped", "missing", "outdated", "newer", "left", "new"] as const
type Demo = (typeof states)[number]
const isDemo = (x: string | undefined): x is Demo => states.includes(x as Demo)

type On = { since: number; health: boolean; off?: number; fresh?: boolean }
type Another = { user?: string; ago: number; old?: boolean }
type State = { demo: Demo; look?: string; fails: boolean; on: Map<string, On>; others: Map<string, Another[]>; jobs: Map<string, Job>; asks: Map<string, (answer?: string) => void> }
type Job = MonitorJob & { timer?: ReturnType<typeof setTimeout> }
const known = new WeakMap<object, State>()

export function stateOf(c: { req: Request; s: object }): State {
  let x = known.get(c.s)
  if (!x) {
    const demo = process.env.MOCK_MONITOR
    x = { demo: isDemo(demo) ? demo : "ok", fails: false, on: new Map(first.map((s) => [s.host, { since: opened - (34 + s.seed * 9) * day, health: s.host === "web-prod" }])), others: new Map([["web-prod", [{ user: "deploy", ago: 5 * min }]]]), jobs: new Map(), asks: new Map() }
    known.set(c.s, x)
    turn(x, x.demo)
  }
  const want = asked(c, "monitor")
  if (isDemo(want) && want !== x.demo) turn(x, want)
  x.look = asked(c, "look") ?? x.look
  const job = asked(c, "job")
  if (job) x.fails = job === "failed"
  return x
}

function turn(x: State, demo: Demo) {
  x.demo = demo
  const now = Date.now()
  x.jobs.delete("atlas")
  x.on.set("atlas", { since: demo === "starting" ? now - 3 * min : opened - 43 * day, health: false, ...(demo === "off" && { off: now - 6 * day }) })
  if (demo === "new") x.on.delete("atlas")
  if (demo === "left") x.others.set("atlas", [{ user: "ops", ago: 12 * min }])
  else x.others.delete("atlas")
}

const joined: Another[] = [{ user: "deploy", ago: 5 * min }, { user: "ops", ago: 3 * hour }, { ago: 26 * hour, old: true }]

// othersOf are the other ferryboxes at a server's probe.
function othersOf(x: State, host: string): MonitorOther[] | undefined {
  const list = x.others.get(host) ?? (x.look === "joins" && (!x.on.has(host) || x.on.get(host)!.off) ? joined : undefined)
  return list?.map(({ user, ago, old }) => ({ user, seen: iso(Date.now() - ago), old }))
}

// ---- what was measured

const hash = (n: number) => {
  const x = Math.sin(n * 127.1 + 11.7) * 43758.5453
  return x - Math.floor(x)
}
// wave is smooth and uneven, 0 to 1, with bends about every period.
function wave(t: number, period: number, seed: number) {
  const k = t / period
  const i = Math.floor(k)
  const f = (1 - Math.cos((k - i) * Math.PI)) / 2
  return hash(i + seed * 57) * (1 - f) + hash(i + 1 + seed * 57) * f
}
function dayPart(t: number) {
  const d = new Date(t)
  const h = d.getHours() + d.getMinutes() / 60
  return 0.5 + 0.5 * Math.max(0, Math.sin(((h - 6) / 16) * Math.PI))
}
// Every night at 02:15 there is a backup: the share of the time from t on
// that it ran.
function nightly(t: number, step: number) {
  const d = new Date(t)
  const m = d.getHours() * 60 + d.getMinutes() - 135
  const long = Math.max(1, step / min)
  const part = (from: number) => Math.max(0, Math.min(31, from + long) - Math.max(0, from))
  return Math.min(1, (part(m) + part(m - 1440)) / long)
}

function boxMem(b: Box, t: number, seed: number) {
  if (!b.kills?.length) return b.mem * (0.95 + 0.1 * wave(t, 2 * hour, seed + b.name.length))
  // It fills up to its limit, is ended, and begins again.
  const start = b.limit * 0.34
  const next = [...b.kills].reverse().find((k) => k >= t)
  const last = b.kills.find((k) => k < t)
  if (next === undefined) return start + (b.mem - start) * Math.min(1.25, ((t - last!) / (opened - last!)) ** 0.8) + b.limit * 0.02 * wave(t, 6 * min, seed)
  if (last !== undefined) return Math.min(b.limit, start + (b.limit - start) * ((t - last) / (next - last)) ** 0.7)
  return Math.min(b.limit, b.limit * (0.48 + 0.18 * wave(t, 5 * hour, seed)) + b.limit * 0.45 * Math.max(0, 1 - (next - t) / (7 * hour)))
}

type Row = { cpu: number; load: number; memory: number; swap: number; disk: number; read: number; write: number; net_in: number; net_out: number }
function measure(s: Server, t: number, step: number): Row {
  const fine = 0.75 + 0.5 * wave(t, 4 * min, s.seed) * (0.6 + 0.8 * wave(t, 50 * min, s.seed + 3))
  const busy = dayPart(t) * fine
  const night = nightly(t, step)
  // Back from now: the disk grows, and every few weeks it is cleaned.
  const ago = (opened - t) / day
  const every = s.cleaned + 6
  const since = ago <= s.cleaned ? s.cleaned - ago : every - ((ago - s.cleaned) % every)
  return {
    cpu: Math.min(97, s.cpu * busy * 1.35 + night * (29 + 14 * wave(t, 3 * min, 9)) + (wave(t, 11 * min, s.seed + 8) > 0.965 ? 23 : 0)),
    load: (s.cpu / 100) * s.cores * (0.7 + busy * 1.5) + night * 1.1 + 0.12 * wave(t, 9 * min, s.seed),
    memory: s.system * (0.97 + 0.06 * wave(t, 3 * hour, s.seed)) + s.boxes.reduce((n, b, i) => n + boxMem(b, t, s.seed + i), 0),
    swap: s.swapUsed * (0.9 + 0.2 * wave(t, 5 * hour, s.seed)),
    disk: s.diskUsed - s.perDay * s.cleaned + s.perDay * since * (ago > s.cleaned ? 0.92 : 1) + night * 0.008 * s.disk,
    read: (310_000 * busy + night * 14_000_000) * (0.7 + 0.6 * wave(t, 5 * min, s.seed + 1)),
    write: (520_000 * busy + night * 3_100_000) * (0.7 + 0.6 * wave(t, 7 * min, s.seed + 2)),
    net_in: s.net[0] * busy * (0.6 + 1.1 * wave(t, 6 * min, s.seed + 4)),
    net_out: s.net[1] * busy * (0.6 + 1.1 * wave(t, 8 * min, s.seed + 5)) + night * s.net[1] * 4,
  }
}

const ranges: Record<HistoryRange, [long: number, n: number]> = { "1h": [hour, 240], "24h": [day, 288], "7d": [7 * day, 336], "30d": [30 * day, 360], "1y": [365 * day, 365] }
const offFrom = opened - 3.6 * day
const offTo = offFrom + 7 * hour
const laterFrom = opened - 18 * hour - 50 * min
const laterTo = laterFrom + 2 * hour + 25 * min

// heardOf is when a server was last heard from, before what it does now.
function heardOf(x: State, s: Server): number | undefined {
  const gone = x.on.get(s.host)?.off
  if (gone) return gone
  if (s.host !== "atlas") return s.silent
  return x.demo === "quiet" ? opened - 2 * hour - 21 * min : x.demo === "stopped" || x.demo === "missing" ? opened - 74 * min : x.demo === "password" ? opened - 38 * min : undefined
}

// serverOf is one of the first, or one that somebody switched on since.
function serverOf(x: State, host: string): Server | undefined {
  if (!x.on.has(host)) return undefined
  const s = first.find((f) => f.host === host)
  if (s) return s
  const seed = [...host].reduce((n, c) => (n * 31 + c.charCodeAt(0)) % 97, 7) + 7
  return { host, os: "Debian 12", cores: 2, mem: 3.4 * GB, system: 640 * MB, swap: 0, swapUsed: 0, disk: 47 * GB, diskUsed: 13 * GB, perDay: 0.03 * GB, cleaned: 50, cpu: 6, net: [9_000, 12_000], boxes: [], seed }
}

function view(x: State, s: Server): MonitorHost {
  const on = x.on.get(s.host)!
  const atlas = s.host === "atlas"
  const demo = atlas ? x.demo : "ok"
  const heard = heardOf(x, s)
  const now = Date.now()
  const busy = x.jobs.get(s.host)?.state === "running"
  const starting = !on.off && now - on.since < (demo === "starting" ? hour : 8_000)
  const state = on.off ? "off" : starting ? "starting" : s.silent ? "quiet" : demo === "quiet" || demo === "password" || demo === "stopped" || demo === "outdated" || demo === "left" ? demo : demo === "missing" ? "stopped" : "ok"
  const said: Partial<MonitorHost> =
    state === "password"
      ? { code: "needs_password", reason: "ssh asks for the passphrase of your key, and nobody can type one in the background", fix: "Unlock the key for ssh-agent with ssh-add, then try again" }
      : state === "stopped"
        ? demo === "missing" ? { code: "missing", reason: "somebody removed the program", fix: "" } : { code: "stopped", reason: "its service was stopped", fix: "" }
        : state === "outdated"
          ? { code: "old_probe", reason: "It is too old to give its figures" }
          : state === "left"
            ? { code: "no_seat", reason: "the probe there does not know this ferrybox: somebody put it there anew", fix: "Send your alert rules there again" }
            : state === "quiet"
              ? { code: "ssh", reason: s.silent ? "ssh: connect to host staging.example.com port 2222: Connection refused" : "ssh: connect to host 203.0.113.147 port 22: Operation timed out", fix: "" }
              : {}
  const at = heard ?? now
  const r = measure(s, at, 15_000)
  const soon = (s.disk - s.diskUsed) / s.perDay
  const none = starting && demo !== "starting"
  const version = demo === "outdated" ? "0.31.0" : demo === "newer" ? "0.38.2" : "0.39.0"
  return {
    host: s.host, state, since: iso(on.since), heard: starting && none ? null : iso(heard ?? now - 6_000), os: s.os, cores: s.cores, version, encrypted: s.host !== "vault-2", health: on.health,
    outdated: version !== "0.39.0", latest: version !== "0.39.0" ? "0.39.0" : undefined, reason: "", fix: "", job: busy || undefined, others: on.off ? undefined : othersOf(x, s.host),
    own: { cpu: 0.04, memory: 7.3 * MB, disk: 3.8 * MB },
    ...said,
    ...(on.off && { off: iso(on.off) }),
    now: none ? null : {
      at: iso(at), cpu: r.cpu, load: r.load, memory: r.memory, memory_total: s.mem, swap: r.swap, swap_total: s.swap, read: r.read, write: r.write, net_in: r.net_in, net_out: r.net_out,
      disks: [{ mount: "/", size: s.disk, used: s.diskUsed, per_day: Math.round(s.perDay), full_in_days: soon > 3650 ? null : soon }, ...(s.others ?? [])],
    },
    containers: none ? [] : s.boxes.map((b): MonitorContainer => ({ name: b.name, cpu: b.stopped ? 0 : b.cpu * (r.cpu / s.cpu), memory: b.stopped ? 0 : boxMem(b, at, s.seed), limit: b.limit, kills: demo === "starting" ? 0 : b.kills?.filter((k) => k > now - day).length ?? 0, running: !b.stopped })),
  }
}

export const hostsOf = (c: { req: Request; s: object }): MonitorHost[] => {
  const x = stateOf(c)
  return [...x.on.keys()].flatMap((h) => serverOf(x, h) ?? []).map((s) => view(x, s))
}

function history(x: State, s: Server, range: HistoryRange, b?: Box): MonitorHistory {
  const [long, n] = ranges[range]
  const step = long / n
  const from = Date.now() - long
  const heard = heardOf(x, s) ?? Infinity
  const on = x.on.get(s.host)!
  const known = first.includes(s) && !(s.host === "atlas" && x.demo === "starting") ? -Infinity : on.since
  const rows = Array.from({ length: n + 1 }, (_, i) => {
    const t = from + i * step
    const measured = t <= heard && t >= known && !(s.host === "atlas" && t > offFrom && t < offTo)
    return measured ? { t, r: measure(s, t, step) } : undefined
  })
  const base = { from: iso(from), step: step / 1000 }
  if (b) return { ...base, cpu: rows.map((x) => (x ? b.cpu * (x.r.cpu / s.cpu) : null)), memory: rows.map((x) => (x ? boxMem(b, x.t, s.seed) : null)) }
  const of = (k: keyof Row) => rows.map((x) => x?.r[k] ?? null)
  return { ...base, cpu: of("cpu"), load: of("load"), memory: of("memory"), swap: of("swap"), disk: of("disk"), read: of("read"), write: of("write"), net_in: of("net_in"), net_out: of("net_out") }
}

function events(x: State, s: Server, range: HistoryRange): MonitorEvent[] {
  const from = Date.now() - ranges[range][0]
  const out: MonitorEvent[] = []
  const atlas = s.host === "atlas"
  if (!first.includes(s) || (atlas && x.demo === "starting")) return out
  let id = s.seed * 100
  for (const b of s.boxes) if (b.kills?.length) out.push({ id: id++, kind: "oom", at: iso(b.kills.at(-1)!), ended: null, times: b.kills.map(iso).reverse(), container: b.name, limit: b.limit })
  if (atlas) {
    out.push({ id: id++, kind: "replaced", at: iso(opened - 13 * hour - 20 * min), times: [], containers: ["catalog", "importer"] })
    out.push({ id: id++, kind: "later", at: iso(laterFrom), ended: iso(laterTo), times: [] })
    out.push({ id: id++, kind: "boot", at: iso(offFrom), ended: iso(offTo), times: [], clean: true })
    out.push({ id: id++, kind: "gone", at: iso(opened - 9 * day), times: [], container: "adminer" })
  }
  if (s.host === "web-prod") out.push({ id: id++, kind: "unhealthy", at: iso(opened - 31 * hour), ended: iso(opened - 31 * hour + 6 * min), times: [], container: "payments" })
  if (s.host === "db-prod") out.push({ id: id++, kind: "boot", at: iso(opened - 3 * day), ended: iso(opened - 3 * day + 71_000), times: [], clean: true })
  out.push({ id: id++, kind: "disk_freed", at: iso(opened - s.cleaned * day), times: [], bytes: Math.round(s.perDay * (s.cleaned + 6) * 0.92) })
  const heard = heardOf(x, s)
  if (heard !== undefined && !x.on.get(s.host)?.off && !(atlas && x.demo === "password")) out.push({ id, kind: atlas && (x.demo === "stopped" || x.demo === "missing") ? "stopped" : "silent", at: iso(heard), ended: null, open: true, times: [] })
  const gone = x.on.get(s.host)?.off ?? Infinity
  return out.filter((e) => Date.parse(e.at) <= gone && Math.max(Date.parse(e.at), Date.parse(e.ended ?? e.at), ...(e.times ?? []).map((t) => Date.parse(t))) >= from || e.open)
}

// ---- a look, and switching

const files = [
  { path: "/usr/local/lib/ferrybox-probe/ferrybox-probe", what: "The program" },
  { path: "/etc/systemd/system/ferrybox-probe.service", what: "Starts it, and holds it to its limits" },
  { path: "/var/lib/ferrybox-probe", what: "Its figures of the last 7 days, at most 10 MB" },
  { path: "ferrybox-probe", what: "Its user, which cannot log in" },
  { path: "/var/lib/systemd/credential.secret", what: "systemd's own key for this server, if there is none yet. It stays, as other services may use it by then" },
]
const reasons: Record<string, string> = {
  no_systemd: "it has no systemd (Alpine Linux 3.22)",
  no_root: "the user deploy may not use sudo there",
  arch: "its processor is an armv6l",
  os: "it runs FreeBSD",
  old_kernel: "its Linux 4.15 is too old: the program needs 5.4",
  no_probe: "this ferrybox was built without the program",
  same: "it is monitored already, as web-prod",
  ssh: "ssh: connect to host 198.51.100.44 port 22: Operation timed out",
  needs_password: "ssh asks for a password, and nobody is there to type it",
  host_key: "Host key verification failed.",
}

function check(x: State, host: string): MonitorCheck {
  const code = x.look && reasons[x.look] ? x.look : host === "edge-1" ? "no_systemd" : undefined
  const about = { os: host === "edge-1" ? "Alpine Linux 3.22" : (first.find((s) => s.host === host)?.os ?? "Debian 12"), kernel: "6.12.41", arch: "x86_64", systemd: code === "no_systemd" ? 0 : 257, user: "deploy", root: host === "vault-2" || host === "tiny" ? "password" : "free", docker: !!first.find((s) => s.host === host)?.boxes.length, names: true, size: 4.6 * MB, files } as const
  if (code) return { ...about, can: false, code, reason: reasons[code] }
  const others = othersOf(x, host)
  return { ...about, can: true, ...(others && { others, joins: true, installed: "0.39.0", health: x.on.get(host)?.health ?? true }) }
}

const plans: Record<MonitorJob["kind"], [id: string, text: string][]> = {
  on: [["look", "Look at the server"], ["root", "Get root with sudo"], ["send", "Send the program, 4.6 MB"], ["user", "Make its user and its folder"], ["start", "Start it"], ["hear", "Hear from it"]],
  update: [["root", "Get root with sudo"], ["send", "Send the newer program, 4.6 MB"], ["start", "Start it again"], ["hear", "Hear from it"]],
  off: [["root", "Get root with sudo"], ["stop", "Stop the program"], ["remove", "Remove the program, its user and its files"]],
}

// Where others stay, only this ferrybox's rules come and go.
const joining: Record<MonitorJob["kind"], [id: string, text: string][]> = {
  on: [["look", "Look at the server"], ["root", "Get root with sudo"], ["join", "Add your alert rules to the program there"], ["hear", "Hear from it"]],
  update: [["root", "Get root with sudo"], ["join", "Add your alert rules to the program there"], ["hear", "Hear from it"]],
  off: [["root", "Get root with sudo"], ["stop", "Take your alert rules and channels away"]],
}

function startJob(c: MonitorCtx, x: State, host: string, kind: MonitorJob["kind"], done: () => void, joins = false): MonitorJob {
  const job: Job = { id: `m_${crypto.randomUUID().slice(0, 8)}`, kind, state: "running", error: "", steps: (joins ? joining : plans)[kind].map(([id, text]) => ({ id, text, state: "waiting" })) }
  x.jobs.set(host, job)
  const root = check(x, host).root
  const fails = x.fails
  const end = (error?: string, code?: string) => {
    for (const s of job.steps!) if (s.state === "running") s.state = error ? "failed" : "done"
    Object.assign(job, { state: error ? "failed" : "done", error: error ?? "", code, prompt: undefined })
    if (!error) done()
  }
  const step = (i: number) => {
    const s = job.steps![i]
    if (i > 0) job.steps![i - 1].state = "done"
    if (!s) return end()
    s.state = "running"
    if (s.id === "root" && root === "password") return ask(i)
    if (fails && s.id === (kind === "off" ? "stop" : "hear")) return void setTimeout(() => end(kind === "off" ? "the server did not answer any more (ssh: Broken pipe)" : "the program started, but did not answer within 20 seconds. It was removed again", "failed"), 1_600)
    setTimeout(() => step(i + 1), s.id === "send" ? 2_200 : 1_100)
  }
  const ask = (i: number, note?: string) => {
    const id = `p_${crypto.randomUUID().slice(0, 8)}`
    const now = Date.now()
    c.s.prompts.push({ id, host, job: `monitoring ${kind} ${host}`, kind: "password", text: `[sudo] password for deploy:`, state: "waiting", created: iso(now), expires: iso(now + 2 * min), note })
    job.prompt = { id }
    x.asks.set(id, (answer) => {
      job.prompt = undefined
      if (answer === undefined) return end("you skipped the password question", "no_root")
      if (answer === "wrong") return ask(i, "That was not the password. Try again.")
      setTimeout(() => step(i + 1), 900)
    })
  }
  step(0)
  return job
}

// answeredMonitor goes on with a job once its question for the sudo password
// was answered, or skipped.
export function answeredMonitor(s: object, id: string, answer?: string) {
  const x = known.get(s)
  x?.asks.get(id)?.(answer)
  x?.asks.delete(id)
}

const isRange = (r: string | null): r is HistoryRange => r !== null && r in ranges

export const monitorRoutes: MonitorRoute[] = [
  { method: "GET", pattern: "/v1/monitor", handle: (c) => json(200, { hosts: hostsOf(c) }) },
  { method: "GET", pattern: "/v1/monitor/{host}", handle: (c) => withServer(c, (x, s) => json(200, view(x, s))) },
  {
    method: "GET",
    pattern: "/v1/monitor/{host}/check",
    handle: async (c) => {
      const x = stateOf(c)
      if (!c.s.hosts.hosts.some((h) => h.name === c.p.host)) return fail(404, "unknown_host", `There is no ssh host ${c.p.host}.`)
      await sleep(1_300)
      return json(200, check(x, c.p.host))
    },
  },
  {
    method: "POST",
    pattern: "/v1/monitor/{host}",
    handle: async (c) => {
      const x = stateOf(c)
      const host = c.p.host
      if (x.jobs.get(host)?.state === "running") return fail(409, "busy", "ferrybox is working on that server already.")
      const { health } = await c.body<{ health?: boolean }>()
      const before = x.on.get(host)
      const others = x.others.get(host) ?? (othersOf(x, host) && joined)
      const there = check(x, host).health ?? (before && !before.off && before.health)
      const job = startJob(c, x, host, before && !before.off ? "update" : "on", () => {
        x.on.set(host, { since: before && !before.off ? before.since : Date.now(), health: health ?? !!there })
        if (others) x.others.set(host, others)
        if (host === "atlas") x.demo = "ok"
      }, !!others && health === undefined)
      return json(202, job)
    },
  },
  {
    method: "DELETE",
    pattern: "/v1/monitor/{host}",
    handle: (c) =>
      withServer(c, (x, s) => {
        const q = c.url.searchParams
        const everyone = q.get("everyone") === "1"
        if (everyone && q.get("forget")) return fail(400, "bad_request", "everyone and forget do not go together.")
        const no = c.confirm(`monitor:${s.host}`, "This needs a yes.", { host: view(x, s) })
        if (no) return no
        const done = () => {
          if (everyone) x.others.delete(s.host)
          if (q.get("history") === "keep") x.on.set(s.host, { ...x.on.get(s.host)!, off: Date.now() })
          else x.on.delete(s.host)
        }
        if (q.get("forget")) {
          const job: Job = { id: `m_${crypto.randomUUID().slice(0, 8)}`, kind: "off", state: "running", error: "", steps: [{ id: "forget", text: "Remove what is on this computer", state: "running" }] }
          x.jobs.set(s.host, job)
          setTimeout(() => {
            job.state = "done"
            job.steps![0].state = "done"
            done()
          }, 1_200)
          return json(202, job)
        }
        return json(202, startJob(c, x, s.host, "off", done, !everyone && x.others.has(s.host)))
      }),
  },
  {
    method: "GET",
    pattern: "/v1/monitor/{host}/job",
    handle: (c) => {
      const j = stateOf(c).jobs.get(c.p.host)
      return j ? json(200, j) : fail(404, "no_job", "Nothing was switched since ferrybox started.")
    },
  },
  {
    method: "POST",
    pattern: "/v1/monitor/{host}/collect",
    handle: async (c) => {
      await sleep(1_800)
      return withServer(c, (x, s) => json(200, view(x, s)))
    },
  },
  {
    method: "GET",
    pattern: "/v1/monitor/{host}/history",
    handle: (c) =>
      withServer(c, (x, s) => {
        const range = c.url.searchParams.get("range")
        if (!isRange(range)) return fail(400, "bad_range", "range is one of 1h, 24h, 7d, 30d and 1y.")
        const name = c.url.searchParams.get("container")
        const b = s.boxes.find((b) => b.name === name)
        return name && !b ? fail(404, "no_container", "There is no history of a container with that name.") : json(200, history(x, s, range, b))
      }),
  },
  {
    method: "GET",
    pattern: "/v1/monitor/{host}/events",
    handle: (c) =>
      withServer(c, (x, s) => {
        const range = c.url.searchParams.get("range")
        return isRange(range) ? json(200, { events: events(x, s, range) }) : fail(400, "bad_range", "range is one of 1h, 24h, 7d, 30d and 1y.")
      }),
  },
]

function withServer(c: MonitorCtx, then: (x: State, s: Server) => Response): Response {
  const x = stateOf(c)
  const s = serverOf(x, c.p.host)
  return s ? then(x, s) : fail(404, "not_monitored", `${c.p.host} is not monitored.`)
}
