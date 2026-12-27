// The mock's Docker on servers: /v1/docker/places, and every route of
// /v1/docker with ?at=<host>. Which there are is the scenario's
// (dev/fixtures/servers.ts); each has its own of everything, so what is done
// on one never shows on another. ?wait=<ms> on the page's address makes a
// server's answers slow.

import type { HostStatus } from "../src/lib/api"
import { isUp, needsLook } from "../src/lib/docker"
import type { AlertDetail, AlertList, AlertSettings, DockerAlert } from "../src/lib/docker-alerts"
import type { Acted, Container, DockerHealth, DockerStatus, HistoryRange, Machine, Series } from "../src/lib/docker-api"
import type { CleanupItem, CleanupJob, GroupId } from "../src/lib/docker-cleanup"
import type { PlaceInfo } from "../src/lib/docker-places"
import type { RuleDetail, RuleKind, RuleSettings } from "../src/lib/docker-rules"
import type { DockerCtx, DockerRoute } from "./docker"
import { composeAt, composeOf, guestbookBoxes } from "./docker-compose"
import { make, type MockContainer } from "./fixtures/docker"
import { iso } from "./fixtures/types"
import { uneven } from "./history"

const MB = 1024 ** 2
const GB = 1024 ** 3
const min = 60_000
const hour = 60 * min
const day = 24 * hour

export type MockServer = { at: string; health?: DockerHealth }

type Server = {
  at: string
  health: DockerHealth
  since: number
  boxes: MockContainer[]
  alerts: AlertDetail[]
  settings: AlertSettings
  rules: RuleDetail[]
  guarded: Map<string, boolean>
  images: CleanupItem[]
  volumes: CleanupItem[]
  jobs: Map<string, CleanupJob>
}

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json", "Cache-Control": "no-store" } })
const fail = (status: number, code: string, error: string, more: object = {}) => json(status, { error, code, ...more })
const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))
const none = () => new Response(null, { status: 204 })

// ---- what there is

const machine: Machine = { cpus: 4, cpu: 23, memory: 7.8 * GB, memory_used: 3.4 * GB, disk: 60 * GB, disk_used: 51 * GB, arch: "x86_64", containers_only: true }
const tag = "2026.12.4"

function shop(now: number): MockContainer[] {
  const c = (service: string, image: string, x: Parameters<typeof make>[4]) =>
    make(now, `shop-${service}-1`, "shop", image, { since: iso(now - 26 * hour), setup: { mounts: x.setup?.mounts ?? [], networks: [{ name: "shop_default", address: "172.18.0.4" }], env: [{ name: "TZ", value: "UTC" }, { name: "DATABASE_URL", value: "", hidden: true }] }, ...x, service })
  const db = ["shop-postgres-1", "shop-cache-1", "shop-migrate-1"]
  return [
    c("proxy", "nginx:1.29-alpine", { cpu: 1, mem: 31 * MB, mem_peak: 44 * MB, mem_limit: 128 * MB, ports: [[80, 80], [443, 443]], depends_on: ["shop-api-1", "shop-web-1"] }),
    c("postgres", "postgres:17-alpine", { cpu: 4, mem: 312 * MB, mem_peak: 610 * MB, mem_limit: 1024 * MB, setup: { mounts: [{ type: "volume", source: "shop_postgres", target: "/var/lib/postgresql/data" }] } }),
    c("cache", "valkey/valkey:9-alpine", { mem: 19 * MB, mem_peak: 24 * MB, mem_limit: 128 * MB }),
    c("search", `ghcr.io/shop/search:${tag}`, { cpu: 2, mem: 74 * MB, mem_peak: 90 * MB, mem_limit: 256 * MB, depends_on: ["shop-cache-1"] }),
    // It ended before the api began: that it runs once is worked out.
    c("migrate", `ghcr.io/shop/api:${tag}`, { state: "stopped", exit: 0, restart: "no", since: iso(now - 26 * hour - 20_000), mem_peak: 120 * MB, depends_on: ["shop-postgres-1"] }),
    c("api", `ghcr.io/shop/api:${tag}`, { cpu: 9, mem: 402 * MB, mem_peak: 480 * MB, mem_limit: 640 * MB, depends_on: db }),
    c("jobs", `ghcr.io/shop/api:${tag}`, { cpu: 6, mem: 288 * MB, mem_peak: 330 * MB, depends_on: db }),
    c("office", `ghcr.io/shop/office:${tag}`, { cpu: 1, mem: 141 * MB, mem_peak: 170 * MB, mem_limit: 256 * MB, depends_on: ["shop-api-1"] }),
    c("web", `ghcr.io/shop/web:${tag}`, { cpu: 3, mem: 262 * MB, mem_peak: 320 * MB, mem_limit: 320 * MB, restarts: 4, since: iso(now - 3 * hour), mem_kills: 4, depends_on: ["shop-api-1"] }),
  ]
}

const alert = (now: number, id: number, x: Partial<AlertDetail> & Pick<AlertDetail, "kind" | "title" | "body">, ago: number, lasts: number, steps: [number, string][]): AlertDetail => ({
  id, tone: "warn", urgent: false, told: true, snoozed: null, fix: null, chart: null, facts: [], killed: [], growing: [], possibly: [], output: null, todo: [],
  at: iso(now - ago),
  ended: lasts ? iso(now - ago + lasts) : null,
  steps: steps.map(([t, text]) => ({ at: iso(now - t), text })),
  ...x,
})

function shopAlerts(now: number): AlertDetail[] {
  const box = "shop-web-1"
  return [
    alert(now, 9, { kind: "disk", title: "The disk of shop-staging fills up", body: "9 GB of 60 GB left. Old images take 9.5 GB.", fix: { do: "cleanup" }, todo: [{ text: "Free what nothing uses", why: "Old images take 9.5 GB.", fix: { do: "cleanup" } }] }, 5 * hour, 0, [[5 * hour, "Less than 8 GB left"], [5 * hour, "ferrybox sends this alert"]]),
    alert(
      now, 8,
      {
        kind: "oom", container: box, kernel: "unread", title: `${box} hit its memory limit`, body: "Its own limit of 320 MB, 4 times in 40 minutes. The server had memory left.",
        facts: [{ label: "Limit", text: "320 MB" }],
        todo: [
          { text: "Raise its limit to 512 MB", why: "Compose sets its own limit again the next time it makes the container: change it in the compose file too.", fix: { do: "limits", container: box } },
          { text: "Read what it said before it ended", fix: { do: "logs", container: box } },
        ],
      },
      3 * hour + 40 * min, 45 * min,
      [[3 * hour + 40 * min, "It reaches its limit of 320 MB, and is ended"], [3 * hour + 15 * min, "It hits its limit again"], [3 * hour, "It hits its limit again"], [3 * hour - 5 * min, "It runs normally from here on. Over"]]
    ),
  ]
}

const textOf = (kind: RuleKind, s: RuleSettings) =>
  kind === "tests" ? `Stop test containers after ${s.hours} h without activity` : kind === "schedule" ? `Stop ${s.project ?? s.container ?? "every container"} at ${s.stop_at}${s.start_at ? `, start it at ${s.start_at}` : ""}` : kind === "idle" ? `Stop ${s.project ?? s.container ?? "every container"} after ${s.hours} h without activity` : `When ${s.project ?? s.container ?? "any container"} uses ${s.percent}% of its ${s.of} for ${s.minutes} min, ${s.do === "tell" ? "tell me" : `${s.do} it`}`
const rule = (id: string, kind: RuleKind, on: boolean, settings: RuleSettings): RuleDetail => ({ id, kind, on, built_in: kind === "tests", text: textOf(kind, settings), settings, last: null, stopped: [], log: [] })

function server({ at, health = "healthy" }: MockServer): Server {
  const now = Date.now()
  const full = at !== "far-away" || health === "healthy"
  const boxes = at === "shop-staging" ? [...shop(now), ...guestbookBoxes(now)] : full && health !== "no_permission" ? [make(now, "web", undefined, "nginx:1.29-alpine", { ports: [[80, 80]], mem: 12 * MB, mem_peak: 15 * MB })] : [
    make(now, "metrics-prometheus-1", "metrics", "prom/prometheus:v3.7", { cpu: 5, mem: 410 * MB, mem_peak: 520 * MB, since: iso(now - 9 * day) }),
    make(now, "metrics-grafana-1", "metrics", "grafana/grafana:12.1", { cpu: 1, mem: 170 * MB, mem_peak: 190 * MB, since: iso(now - 9 * day) }),
  ]
  const releases = ["2026.11.28", "2026.11.21", "2026.11.14", "2026.11.3", "2026.10.27"]
  const images = at !== "shop-staging" ? [] : releases.flatMap((v, i) => (["api", "office", "web"] as const).map((s, k): CleanupItem => ({ id: `image:sha256:${`${i}${k}`.padStart(64, "0")}`, group: "images", name: `ghcr.io/shop/${s}:${v}`, size: [0.9, 0.6, 0.4][k] * GB, about: true, made: iso(now - (28 + i * 7) * day), final: false })))
  const volumes = at !== "shop-staging" ? [] : Array.from({ length: 14 }, (_, i): CleanupItem => {
    let n = i + 1
    const name = Array.from({ length: 64 }, () => ((n = (n * 48271) % 2147483647) % 16).toString(16)).join("")
    return { id: `volume:${name}`, group: "volumes", name: name.slice(0, 12), note: "Without a name", size: Math.round((1 + uneven(i) * 40) * MB), made: iso(now - (20 + i) * day), final: true }
  })
  return {
    at, health, boxes, images, volumes,
    since: now - (health === "healthy" ? 3 * day : 47 * min),
    alerts: at === "shop-staging" ? shopAlerts(now) : [],
    settings: { kinds: { connection: true, "low-memory": true, oom: true, "crash-loop": true, health: true, disk: true, logs: true, busy: false, leftovers: true }, quiet: { on: false, from: "22:00", to: "08:00", urgent: true }, muted: [] },
    // Rules are off on a server until somebody turns one on.
    rules: [rule("tests", "tests", false, { hours: 2, low_memory: true, cooldown: 30 })],
    guarded: new Map(),
    jobs: new Map(),
  }
}

type Scenario = DockerCtx["s"] & { dockerServers?: MockServer[]; hosts?: { hosts: HostStatus[] } }
const known = new WeakMap<object, Map<string, Server>>()

function serversOf(s: Scenario): Map<string, Server> {
  let m = known.get(s)
  if (!m) known.set(s, (m = new Map((s.dockerServers ?? []).map((x) => [x.at, server(x)]))))
  return m
}

const whys: Partial<Record<DockerHealth, string>> = {
  unreachable: "ssh: connect to host 203.0.113.61 port 22: Operation timed out",
  no_permission: "the user maya may not use Docker's socket: permission denied",
  fault: "Docker is there, but does not answer",
  stopped: "Docker's service is not running",
}

function status(x: Server): DockerStatus {
  const ok = x.health === "healthy"
  return {
    health: x.health, kind: "server", provider: "server", since: iso(x.since), at: iso(ok ? Date.now() : x.since), why: whys[x.health],
    socket: `/Users/you/ferrybox/docker/${x.at}.sock`, version: "29.10.1",
    machine: x.health === "no_permission" ? null : { ...machine, memory_used: x.at === "shop-staging" ? machine.memory_used : 1.2 * GB, disk_used: x.at === "shop-staging" ? machine.disk_used : 9 * GB },
    evidence: [],
  }
}

const running = (c: Container) => c.state !== "stopped"
// countsOf are a place's counts, as the pages count.
export const countsOf = (l: Container[]) => ({ running: l.filter(isUp).length, stopped: l.filter((c) => !running(c)).length, problems: l.filter(needsLook).length })
export function placeOf(x: Server): PlaceInfo {
  return { at: x.at, name: x.at, kind: "server", status: status(x), containers: countsOf(x.boxes) }
}

// ---- places

const refusals: Record<string, [code: string, error: string]> = {
  "no-ssh": ["ssh", "ssh: deploy@203.0.113.65: Permission denied (publickey)."],
  "needs-password": ["needs_password", "ssh asks for a password, and nobody is there to type it"],
  "host-key": ["host_key", "Host key verification failed."],
  "no-docker": ["no_docker", "there is no Docker on no-docker"],
  "no-permission": ["no_permission", "the user deploy may not use Docker's socket"],
  "old-docker": ["old_docker", "Docker there is 20.10 (API 1.41). ferrybox needs Docker 25 (API 1.44)"],
}

const tokens = new Map<string, { of: string; until: number }>()
// confirmed asks first; it answers nothing once the token is right.
function confirmed(c: DockerCtx, of: string, error: string, more: object = {}, stale = "the question ran out: ask again"): Response | undefined {
  const token = c.url.searchParams.get("confirm")
  if (token) {
    const t = tokens.get(token)
    tokens.delete(token)
    return t?.of === of && t.until > Date.now() ? undefined : fail(409, "confirm_stale", stale)
  }
  const confirm = crypto.randomUUID()
  const until = Date.now() + 2 * min
  tokens.set(confirm, { of, until })
  return fail(409, "confirm_needed", error, { confirm, expires: iso(until), ...more })
}

export const placeRoutes = (local: () => PlaceInfo): DockerRoute[] => [
  { method: "GET", pattern: "/v1/docker/places", handle: (c) => json(200, { places: [local(), ...[...serversOf(c.s).values()].map(placeOf)] }) },
  {
    method: "POST",
    pattern: "/v1/docker/places",
    handle: async (c) => {
      const { host } = await c.body<{ host: string }>()
      const all = serversOf(c.s)
      if (!(c.s as Scenario).hosts?.hosts.some((h) => h.name === host)) return fail(404, "not_found", `There is no ssh host ${host}.`)
      await sleep(1_800)
      const no = refusals[host]
      if (no) return fail(422, no[0], no[1])
      const x = all.get(host) ?? server({ at: host })
      all.set(host, x)
      return json(201, placeOf(x))
    },
  },
  {
    method: "DELETE",
    pattern: "/v1/docker/places/{at}",
    handle: (c) => {
      const all = serversOf(c.s)
      if (!all.has(c.p.at)) return fail(404, "no_place", `ferrybox does not look after Docker on ${c.p.at}.`)
      const no = confirmed(c, `place ${c.p.at}`, `this forgets ${c.p.at} and its history here. Send the request again with ?confirm=<token>.`, { projects: composeOf(all.get(c.p.at)!) })
      if (no) return no
      all.delete(c.p.at)
      return none()
    },
  },
]

// ---- one server

const steps: Record<HistoryRange, [step: number, n: number]> = { "1h": [10, 360], "24h": [300, 288], "7d": [1_800, 336], "30d": [7_200, 360], "1y": [86_400, 365] }
function series(range: HistoryRange, seed: number, cpu: number, memory: number): Series {
  const [step, n] = steps[range]
  const last = Math.floor(Date.now() / (step * 1000))
  const line = (to: number) => Array.from({ length: n }, (_, i) => (i === n - 1 || (range === "1y" && i < 330) ? null : to * (0.75 + (i / n) * 0.15 + uneven(last - n + i + seed) * 0.12)))
  return { from: iso((last - n + 1) * step * 1000), step, cpu: line(cpu), memory: line(memory) }
}

const acted = (c: MockContainer): Acted => ({ id: c.id, name: c.name, image: c.image, state: c.state, since: c.since, exit: c.exit ?? null, restarts: c.restarts, restart: c.restart, mem_limit: c.mem_limit ?? 0, cpu_limit: c.cpu_limit ?? 0 })
const short = (a: AlertDetail): DockerAlert => ({ id: a.id, kind: a.kind, tone: a.tone, urgent: a.urgent, container: a.container, title: a.title, body: a.body, at: a.at, ended: a.ended, told: a.told, snoozed: a.snoozed, waiting: a.waiting, fix: a.fix })
const says = ["GET /api/products?page=2 200 14ms", "GET /api/cart 200 8ms", "WARN slow query, 812ms", "GET /healthz 200 1ms", "ERROR payment service did not answer in 10s"]

function logs(x: Server, box: MockContainer): Response {
  const enc = new TextEncoder()
  let timer: ReturnType<typeof setInterval> | undefined
  let i = 0
  const line = (t: number) => ({ at: iso(t), stream: "stdout", text: `${box.service ?? box.name} on ${x.at}: ${says[i++ % says.length]}` })
  const body = new ReadableStream<Uint8Array>({
    start(ctrl) {
      const send = (text: string) => ctrl.enqueue(enc.encode(`${text}\n\n`))
      const put = (list: ReturnType<typeof line>[]) => send(`event: lines\nid: ${list.at(-1)!.at}\ndata: ${JSON.stringify(list)}`)
      send(`retry: 2000\nevent: start\ndata: ${JSON.stringify({ name: box.name, state: box.state })}`)
      put(Array.from({ length: 60 }, (_, k) => line((running(box) ? Date.now() : Date.parse(box.since)) - (60 - k) * 7_300)))
      if (!running(box)) {
        send(`event: end\ndata: ${JSON.stringify({ container: acted(box) })}`)
        return ctrl.close()
      }
      timer = setInterval(() => put([line(Date.now())]), 1_500)
    },
    cancel: () => clearInterval(timer),
  })
  return new Response(body, { headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-store" } })
}

const items = (x: Server): CleanupItem[] => [
  ...x.images,
  ...x.boxes.filter((c) => !running(c)).map((c): CleanupItem => ({ id: `container:${c.id}`, group: "containers", name: c.name, note: `From ${c.image}`, project: c.project, size: c.written, used: c.since, final: true })),
  ...x.volumes,
]
const sum = (l: { size: number }[]) => l.reduce((n, i) => n + i.size, 0)

async function free(x: Server, j: CleanupJob) {
  await sleep(700)
  j.state = "freeing"
  for (const i of j.items) {
    if (!j.cancellable) i.state = "left"
    else {
      i.state = "freeing"
      await sleep(250)
      i.state = "removed"
      x.images = x.images.filter((o) => o.id !== i.id)
      x.volumes = x.volumes.filter((o) => o.id !== i.id)
      x.boxes = x.boxes.filter((o) => `container:${o.id}` !== i.id)
    }
  }
  Object.assign(j, { state: j.cancellable ? "done" : "cancelled", cancellable: false, freed: sum(j.items.filter((i) => i.state === "removed")), measured: true, ended: iso(Date.now()) } satisfies Partial<CleanupJob>)
}

type Handler = (c: DockerCtx, x: Server) => Response | Promise<Response>
const withBox = (f: (c: DockerCtx, x: Server, box: MockContainer) => Response | Promise<Response>): Handler => (c, x) => {
  if (x.health !== "healthy") return fail(503, "unavailable", `Docker on ${x.at} does not answer now.`, { health: x.health })
  const box = x.boxes.find((b) => b.name === c.p.name)
  return box ? f(c, x, box) : fail(404, "not_found", `There is no container ${c.p.name}.`)
}
const verb = (state: "running" | "stopped") =>
  withBox(async (_, __, box) => {
    await sleep(600)
    Object.assign(box, { state, since: iso(Date.now()), exit: state === "stopped" ? 0 : undefined, restarts: 0, usage: state === "stopped" ? null : { at: iso(Date.now()), cpu: 3, memory: 90 * MB, net_in: 0, net_out: 0, disk_read: 0, disk_write: 0 } } satisfies Partial<MockContainer>)
    return json(200, acted(box))
  })
const listed = (x: Server, c: MockContainer) => {
  const { setup, ...rest } = c
  void setup
  return { ...rest, protected: x.guarded.get(c.name) ?? /postgres|redis/.test(c.image) }
}
const listAt = (x: Server) => iso(x.health === "healthy" ? Date.now() : x.since)
const range = (c: DockerCtx) => c.url.searchParams.get("range") as HistoryRange
const withRule = (f: (c: DockerCtx, x: Server, r: RuleDetail) => Response | Promise<Response>): Handler => (c, x) => {
  const r = x.rules.find((o) => o.id === c.p.id)
  return r ? f(c, x, r) : fail(404, "not_found", `There is no rule ${c.p.id}.`)
}
const withAlert = (f: (c: DockerCtx, x: Server, a: AlertDetail) => Response | Promise<Response>): Handler => (c, x) => {
  const a = x.alerts.find((o) => String(o.id) === c.p.id)
  return a ? f(c, x, a) : fail(404, "not_found", "There is no alert with this number. ferrybox keeps them for a year.")
}

const own: Record<string, Handler> = {
  "GET ": (_, x) => json(200, status(x)),
  "GET /containers": (_, x) => json(200, { health: x.health, at: x.health === "no_permission" ? "0001-01-01T00:00:00Z" : listAt(x), containers: x.health === "no_permission" ? [] : x.boxes.map((c) => listed(x, c)) }),
  "GET /containers/{name}": (c, x) => {
    const box = x.boxes.find((b) => b.name === c.p.name)
    return box ? json(200, { ...box, protected: listed(x, box).protected, health: x.health, at: listAt(x) }) : fail(404, "not_found", `There is no container ${c.p.name}.`)
  },
  "GET /history": (c, x) => json(200, series(range(c), x.at.length, machine.cpu, status(x).machine?.memory_used ?? 0)),
  "GET /containers/{name}/history": (c, x) => {
    const box = x.boxes.find((b) => b.name === c.p.name)
    return box ? json(200, series(range(c), box.name.length * 7, box.usage?.cpu ?? 0, box.usage?.memory ?? 0)) : fail(404, "not_found", `There is no container ${c.p.name}.`)
  },
  "POST /containers/{name}/start": verb("running"),
  "POST /containers/{name}/stop": verb("stopped"),
  "POST /containers/{name}/restart": verb("running"),
  "DELETE /containers/{name}": withBox((c, x, box) => {
    if (running(box)) return fail(409, "not_stopped", `${box.name} is ${box.state}. Stop it before you remove it.`)
    const no = confirmed(c, `${x.at} ${box.id}`, `this removes ${box.name}. Send the request again with ?confirm=<token>.`, { container: acted(box) })
    if (no) return no
    x.boxes = x.boxes.filter((b) => b !== box)
    return none()
  }),
  "PATCH /containers/{name}/limits": withBox(async (c, _, box) => {
    const q = await c.body<{ memory?: number; cpus?: number; force?: boolean }>()
    const used = box.usage?.memory ?? 0
    if (q.memory && q.memory < used && !q.force) return fail(409, "below_use", `${box.name} uses ${Math.round(used / MB)} MB now, more than ${Math.round(q.memory / MB)} MB.`, { memory_used: used })
    if (q.memory !== undefined) box.mem_limit = q.memory || undefined
    if (q.cpus !== undefined) box.cpu_limit = q.cpus || undefined
    return json(200, { ...acted(box), notes: ["compose sets its own limits again the next time it makes the container"] })
  }),
  "GET /containers/{name}/logs/stream": withBox((_, x, box) => logs(x, box)),
  "PUT /containers/{name}/protected": async (c, x) => {
    const q = await c.body<{ protected: boolean }>()
    x.guarded.set(c.p.name, q.protected)
    return json(200, { name: c.p.name, protected: q.protected })
  },
  "GET /images": (_, x) => json(200, { images: [...new Set(x.boxes.map((b) => b.image))].map((name, i) => ({ name, id: `sha256:${i}`, size: 200 * MB, created: iso(Date.now() - 4 * day), ports: [] })) }),
  "POST /run": (_, x) => fail(501, "not_in_mock", `The mock runs nothing on ${x.at}.`),
  "POST /reconnect": async (_, x) => {
    await sleep(2_500)
    if (x.health === "healthy") return fail(409, "not_needed", "Docker answers: there is nothing to repair.")
    if (x.health === "no_permission") return fail(502, "no_permission", "Docker still says no: the group counts from the next login")
    Object.assign(x, { health: "healthy", since: Date.now() })
    return json(200, { new_connection: true, sockets: [], ports: [], lost: [] })
  },
  "GET /alerts": (c, x) => {
    const ended = x.alerts.filter((a) => a.ended)
    const off = x.health !== "healthy"
    const open = x.alerts.filter((a) => !a.ended)
    return json(200, { health: x.health, open: off ? [] : open.map(short), ended: ended.slice(0, Number(c.url.searchParams.get("ended") ?? 50)).map(short), ended_total: ended.length, waiting: off ? open.length : 0 } satisfies AlertList)
  },
  "GET /alerts/settings": (_, x) => json(200, x.settings),
  "PUT /alerts/settings": async (c, x) => json(200, (x.settings = { ...x.settings, ...(await c.body<AlertSettings>()) })),
  "GET /alerts/{id}": withAlert((_, __, a) => json(200, a)),
  "POST /alerts/{id}/snooze": withAlert(async (c, _, a) => {
    const how = (await c.body<{ for: string }>()).for
    a.snoozed = how === "always" ? { always: true } : { until: iso(Date.now() + (how === "tomorrow" ? 14 : 1) * hour) }
    return json(200, short(a))
  }),
  "POST /alerts/{id}/wake": withAlert((_, __, a) => {
    a.snoozed = null
    return json(200, short(a))
  }),
  "GET /rules": (_, x) => json(200, { health: x.health, rules: x.rules.map(({ log, ...r }) => (void log, r)) }),
  "POST /rules": async (c, x) => {
    const q = await c.body<{ kind: RuleKind; settings: RuleSettings; on?: boolean }>()
    const r = rule(crypto.randomUUID().slice(-12), q.kind, q.on ?? true, q.settings)
    x.rules = [r, ...x.rules]
    return json(201, r)
  },
  "POST /rules/preview": async (c, x) => {
    const q = await c.body<{ kind: RuleKind; settings: RuleSettings }>()
    return json(200, { text: textOf(q.kind, q.settings), from: iso(Date.now() - 7 * day), measured: true, total: 0, runs: [], spared: x.boxes.filter((b) => listed(x, b).protected).map((b) => b.name), note: "" })
  },
  "GET /rules/{id}": withRule((_, __, r) => json(200, r)),
  "PATCH /rules/{id}": withRule(async (c, _, r) => {
    const q = await c.body<{ on?: boolean; settings?: RuleSettings }>()
    Object.assign(r, { on: q.on ?? r.on, settings: q.settings ?? r.settings })
    r.text = textOf(r.kind, r.settings)
    return json(200, r)
  }),
  "DELETE /rules/{id}": withRule((_, x, r) => {
    x.rules = x.rules.filter((o) => o !== r)
    return none()
  }),
  "GET /cleanup": async (_, x) => {
    if (x.health !== "healthy") return fail(503, "unavailable", `Docker on ${x.at} does not answer now.`)
    await sleep(900)
    const all = items(x)
    const groups = (["images", "containers", "volumes"] as GroupId[]).flatMap((id) => {
      const l = all.filter((i) => i.group === id).sort((a, b) => b.size - a.size)
      return l.length ? [{ id, size: sum(l), about: id === "images" || undefined, items: l }] : []
    })
    return json(200, { at: iso(Date.now()), groups, job: [...x.jobs.values()].find((j) => !j.ended)?.id })
  },
  "POST /cleanup": async (c, x) => {
    const { ids } = await c.body<{ ids: string[] }>()
    const l = items(x).filter((i) => ids.includes(i.id))
    const no = confirmed(c, `${x.at} ${[...ids].sort().join(" ")}`, "This frees space. Send the same list again with ?confirm=<token>.", { items: l, size: sum(l), about: true, lost: [] })
    if (no) return no
    const j: CleanupJob = { id: crypto.randomUUID().slice(0, 8), state: "checking", items: l.map((i) => ({ id: i.id, group: i.group, name: i.name, size: i.size, state: "waiting" })), size: sum(l), freed: 0, measured: false, started: iso(Date.now()), ended: null, cancellable: true }
    x.jobs.set(j.id, j)
    void free(x, j)
    return json(202, j)
  },
  "GET /cleanup/jobs/{id}": (c, x) => (x.jobs.has(c.p.id) ? json(200, x.jobs.get(c.p.id)) : fail(404, "not_found", "ferrybox does not know this cleanup.")),
  "POST /cleanup/jobs/{id}/cancel": (c, x) => {
    const j = x.jobs.get(c.p.id)
    if (j) j.cancellable = false
    return j ? json(200, j) : fail(404, "not_found", "ferrybox does not know this cleanup.")
  },
}

// atServer answers a request that names a server; nothing when it is about
// this computer.
export function atServer(method: string, pattern: string, c: DockerCtx): Response | Promise<Response> | undefined {
  const at = c.url.searchParams.get("at")
  if (!at) return undefined
  const x = serversOf(c.s).get(at)
  if (!x) return fail(404, "no_place", `ferrybox does not look after Docker on ${at}.`)
  const f = own[`${method} ${pattern.slice("/v1/docker".length)}`]
  const answer = () => f?.(c, x) ?? composeAt(x, method, pattern, c) ?? fail(501, "not_in_mock", `The mock has no ${method} ${pattern} for a server.`)
  const ref = c.req.headers.get("referer")
  const wait = ref && URL.canParse(ref) ? Number(new URL(ref).searchParams.get("wait")) : 0
  return wait ? sleep(wait).then(answer) : answer()
}
