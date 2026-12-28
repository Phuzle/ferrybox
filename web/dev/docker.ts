// The mock's Docker (/v1/docker): the whole API, on made-up containers. No
// Docker is read or touched.
//
// How Docker is: MOCK_DOCKER=<state> when it starts, or ?docker=<state> on
// the page's address (it stays until another one is given). The states are
// normal, empty, unreachable, stopped, fault, absent, loading and other (not
// in Colima).
//
// A repair works after 3 s; ?repair=lost brings one port not back, and
// ?repair=failed fails (or MOCK_REPAIR).
//
// What an image's name has in it decides a run: "notfound" is no image,
// "crash" ends at once, "private" needs a sign-in, "arm" is for another
// processor, "limited" and "offline" can't be downloaded now. Port 5000 is
// taken by a program that is no container. A folder, or a port for other
// computers, needs the password.

import type { ActivityItem } from "../src/lib/activity"
import type { Acted, ContainerDetail, ContainerList, DockerHealth, DockerStatus, HistoryRange, LogLine, Run, RunRequest, Series } from "../src/lib/docker-api"
import { alertRoutesFor } from "./docker-alerts"
import { atServer, countsOf, placeRoutes } from "./docker-servers"
import { cleanupActivity, cleanupRoutes } from "./docker-cleanup"
import { colimaActivity, colimaRoutes } from "./docker-colima"
import { composeActivity, composeRoutes } from "./docker-compose"
import { guarded, ruleRoutes } from "./docker-rules"
import { containers, images, machine, made, type MockContainer } from "./fixtures/docker"
import { iso } from "./fixtures/types"
import { uneven } from "./history"
import type { PlaceInfo } from "../src/lib/docker-places"
import type { MockTerminals } from "./terminals"

const MB = 1024 ** 2
const states = ["normal", "empty", "unreachable", "stopped", "fault", "absent", "loading", "other"] as const
type State = (typeof states)[number]
const isState = (x: string | null | undefined): x is State => states.includes(x as State)

export type DockerCtx = { req: Request; url: URL; s: { terminals?: MockTerminals }; p: Record<string, string>; body: <T>() => Promise<T> }
export type DockerRoute = { method: string; pattern: string; handle: (c: DockerCtx) => Response | Promise<Response> }

export const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json", "Cache-Control": "no-store" } })
const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))
export const fail = (status: number, code: string, error: string, more: object = {}) => json(status, { error, code, ...more })

// ---- what there is

let state: State = isState(process.env.MOCK_DOCKER) ? process.env.MOCK_DOCKER : "normal"
let repair = process.env.MOCK_REPAIR ?? ""
let since = Date.now() - 2 * 60_000
let all = state === "empty" ? [] : containers(Date.now())
let repairing = false
const runs = new Map<string, Run & { timer?: ReturnType<typeof setTimeout> }>()
const tokens = new Map<string, { name: string; until: number }>()
let n = 0

function turn(to: State) {
  if (to === state) return
  if (to === "empty" || state === "empty") all = to === "empty" ? [] : containers(Date.now())
  state = to
  since = Date.now() - (to === "normal" ? 0 : 2 * 60_000)
}

// look takes the state that the page's address asks for.
function look(c: DockerCtx) {
  const ref = c.req.headers.get("referer")
  const params = [c.url.searchParams, ref && URL.canParse(ref) ? new URL(ref).searchParams : undefined]
  for (const p of params) {
    const want = p?.get("docker")
    // A page that asks for "unreachable" and repaired it stays repaired.
    if (isState(want) && want !== asked) turn(want)
    if (isState(want)) asked = want
    repair = p?.get("repair") ?? repair
  }
}
let asked: State | undefined
// boxes are the containers there are, for the other parts of the mock.
export const boxes = () => all

const healthOf: Record<State, DockerHealth> = { normal: "healthy", empty: "healthy", other: "healthy", unreachable: "unreachable", stopped: "stopped", fault: "fault", absent: "absent", loading: "checking" }
export const health = () => healthOf[state]

function status(): DockerStatus {
  const h = health()
  const now = Date.now()
  const colima = state !== "other"
  const answers = h === "healthy"
  const none = { socket: "", provider: "" as const, evidence: [], machine: null }
  const base = { kind: "local" as const, health: h, since: iso(since), at: iso(now) }
  if (h === "checking") return { ...base, ...none }
  if (h === "absent") return { ...base, ...none, why: "no Docker was found on this computer" }
  const why = {
    healthy: undefined,
    no_permission: undefined,
    unreachable: "Docker runs in the virtual machine, but the connection from this computer to it is broken",
    fault: "the virtual machine runs, but Docker in it does not answer",
    stopped: "Colima is not running",
  }[h]
  return {
    ...base,
    why,
    socket: colima ? "/Users/me/.colima/default/docker.sock" : "/var/run/docker.sock",
    provider: colima ? "colima" : "other",
    profile: colima ? "default" : undefined,
    version: h === "stopped" ? undefined : "29.1.2",
    machine: h === "stopped" ? null : colima ? { ...machine, memory_used: state === "empty" ? 1.1 * 1024 * MB : machine.memory_used } : { ...machine, disk: undefined, disk_used: undefined },
    at: iso(answers ? now : since),
    evidence: [
      { name: "Docker answers on this computer", ok: answers, detail: answers ? "yes, in 4 ms" : "the socket is there, and nobody answers: connection refused" },
      ...(colima
        ? [
            { name: "The virtual machine runs", ok: h !== "stopped", detail: h === "stopped" ? "its process is gone" : "its process runs, 2 days" },
            ...(h === "stopped" ? [] : [{ name: "Docker answers inside the virtual machine", ok: h !== "fault", detail: h === "fault" ? "no answer in 5 seconds" : "yes, asked over ssh" }]),
          ]
        : []),
    ],
  }
}

// seen is a container as the list has it now.
function seen(c: MockContainer): MockContainer {
  if (state === "stopped") return { ...c, state: "stopped", usage: null }
  return c.usage && health() === "healthy" ? { ...c, usage: { ...c.usage, at: iso(Date.now()), cpu: c.usage.cpu * (0.9 + uneven(Date.now() / 5_000 + c.name.length) * 0.2) } } : c
}
const listAt = () => iso(state === "fault" ? since : Date.now())
const plain = (c: MockContainer) => {
  const { setup, ...rest } = seen(c)
  void setup
  return { ...rest, protected: guarded(c) }
}

const acted = (c: MockContainer): Acted => ({ id: c.id, name: c.name, image: c.image, state: c.state, since: c.since, exit: c.exit ?? null, restarts: c.restarts, restart: c.restart, mem_limit: c.mem_limit ?? 0, cpu_limit: c.cpu_limit ?? 0 })

// here is the container of a request, or why nothing can be done.
function here(c: DockerCtx): MockContainer | Response {
  const off = away()
  if (off) return off
  return all.find((x) => x.name === c.p.name || x.id.startsWith(c.p.name)) ?? fail(404, "not_found", `There is no container ${c.p.name}.`)
}
// For the mock's cleanup (dev/docker-cleanup.ts).
export const mockDocker = {
  away: () => away(),
  state: () => state,
  containers: () => all,
  remove: (id: string) => void (all = all.filter((c) => c.id !== id)),
  add: (c: MockContainer) => void all.push(c),
  turn: (to: "normal" | "stopped") => turn(to),
}
export { cancelCleanup } from "./docker-cleanup"
export { cancelCompose } from "./docker-compose"
const away = () => (health() === "healthy" ? undefined : fail(503, "unavailable", "Docker does not answer now.", { health: health() }))

// ---- history

const steps: Record<HistoryRange, [step: number, n: number]> = { "1h": [10, 360], "24h": [300, 288], "7d": [1_800, 336], "30d": [7_200, 360], "1y": [86_400, 365] }

// series ends now. The machine has one gap (this computer slept); a
// container also one of its own, and nothing from before it was made.
function series(range: HistoryRange, name: string, cpu: number, memory: number, madeAt = 0): Series {
  const [step, count] = steps[range]
  const s = !name && range === "1h" ? 60 : step
  const len = !name && range === "1h" ? 60 : count
  const last = Math.floor(Date.now() / (s * 1000))
  const at = (i: number) => (last - len + 1 + i) * s * 1000
  const value = (end: number, i: number) => {
    const part = i / (len - 1)
    if (part > 0.42 && part < 0.47) return null
    if (name && part > 0.7 && part < 0.74) return null
    if (at(i) < madeAt || i === len - 1) return null
    return end * (0.72 + part * 0.22 + uneven(last - len + i + name.length * 31) * 0.1)
  }
  const line = (end: number) => Array.from({ length: len }, (_, i) => value(end, i))
  return { from: iso(at(0)), step: s, cpu: line(cpu), memory: line(memory) }
}

// ---- logs

const lines: [stream: "stdout" | "stderr", text: string][] = [
  ["stdout", "GET /api/products?page=2 200 14ms"],
  ["stdout", "GET /api/cart 200 8ms"],
  ["stderr", "POST /api/orders 201 63ms"],
  ["stderr", "WARN slow query, 812ms: select * from orders where status = 'open'"],
  // What a visitor typed is in here too: it must stay plain text.
  ["stdout", "GET /search?q=<b>shoes</b><script>alert(1)</script> 200 21ms"],
  ["stdout", '{"level":"info","msg":"saved","errors":0}'],
  ["stderr", "ERROR POST /api/payments 502: the payment service did not answer in 10s"],
  ["stdout", "signed in user=4182 token=[hidden]"],
]
const crash: LogLine[] = [
  { stream: "stdout", text: "starting, version 1.4.2" },
  { stream: "stderr", text: "Error: DATABASE_URL is not set" },
  { stream: "stderr", text: "exit status 1" },
]
const line = (i: number, at: number): LogLine => ({ at: iso(at), stream: lines[i % lines.length][0], text: lines[i % lines.length][1] })

function logStream(c: DockerCtx, box: MockContainer): Response {
  const enc = new TextEncoder()
  const after = Date.parse(c.req.headers.get("last-event-id") ?? "") || 0
  const tail = Number(c.url.searchParams.get("tail")) || 200
  let timer: ReturnType<typeof setInterval> | undefined
  let i = 0
  const body = new ReadableStream<Uint8Array>({
    start(ctrl) {
      const send = (text: string) => ctrl.enqueue(enc.encode(`${text}\n\n`))
      const put = (list: LogLine[]) => list.length && send(`event: lines\nid: ${list[list.length - 1].at}\ndata: ${JSON.stringify(list)}`)
      const stop = () => {
        clearInterval(timer)
        ctrl.close()
      }
      send(`retry: 2000\nevent: start\ndata: ${JSON.stringify({ name: box.name, state: box.state })}`)
      const end = box.state === "stopped" ? Date.parse(box.since) : Date.now()
      const old = Array.from({ length: Math.min(tail, 120) }, (_, k) => line(k, end - (120 - k) * 7_300)).filter((l) => Date.parse(l.at!) > after)
      put(box.image.includes("crash") ? crash.map((l) => ({ ...l, at: box.since })) : old)
      timer = setInterval(() => {
        const now = all.find((x) => x.name === box.name)
        if (!now || now.state === "stopped" || health() !== "healthy") {
          send(`event: end\ndata: ${JSON.stringify({ container: now ? acted(now) : null, ...(!now && { why: "the container was removed" }) })}`)
          return stop()
        }
        i++
        if (i % 40 === 0) send("event: skipped\ndata: {}")
        if (i % 8 === 0) return send(": ping")
        put([line(i, Date.now())])
      }, 1_500)
    },
    cancel: () => clearInterval(timer),
  })
  return new Response(body, { headers: { "Content-Type": "text/event-stream", "Cache-Control": "no-store" } })
}

// ---- running one

const known = ["image", "name", "ports", "env", "mounts", "memory", "cpus", "restart", "temporary", "command", "network"]

function start(c: DockerCtx, q: RunRequest): Response {
  const odd = Object.keys(q).find((k) => !known.includes(k))
  if (odd) return fail(400, "bad_request", `json: unknown field "${odd}"`)
  if (all.some((x) => x.name === q.name)) return fail(409, "name_taken", `There is a container ${q.name} already. Choose another name, or remove that one.`)
  for (const p of q.ports) {
    const by = p.host === 5000 ? "another program" : all.find((x) => x.state !== "stopped" && x.ports.some((o) => o.host === p.host))?.name
    let free = p.host + 1
    while (all.some((x) => x.ports.some((o) => o.host === free))) free++
    if (by) return fail(409, "port_taken", `Port ${p.host} of this computer is used by ${by}.`, { port: p.host, free_port: free })
  }
  const key = c.req.headers.get("Ferrybox-Terminal-Key")
  const open = !!key && (c.s.terminals?.keys.get(key)?.until ?? 0) > Date.now()
  if (!open && (q.mounts.some((m) => m.folder) || q.ports.some((p) => p.open))) return fail(423, "locked", "To use a folder of this computer, or to open a port to other computers, type your dashboard password.")
  if (q.mounts.some((m) => m.folder?.includes("missing"))) return fail(400, "no_folder", `There is no folder ${q.mounts.find((m) => m.folder)!.folder}.`)

  const id = (++n).toString(16).padStart(12, "0")
  const r: Run & { timer?: ReturnType<typeof setTimeout> } = { id, state: "pulling", image: q.image, name: q.name, container: "", ports: q.ports, pull: null, started: iso(Date.now()), ended: null, cancellable: true, exit: null, log: [], notes: [] }
  runs.set(id, r)
  const later = (ms: number, f: () => void) => (r.timer = setTimeout(f, ms))
  const over = (x: Partial<Run>) => Object.assign(r, { cancellable: false, ended: iso(Date.now()), ...x })
  const no = (code: string, error: string) => over({ state: "failed", code, error })
  const make = () => {
    Object.assign(r, { state: "starting", cancellable: false })
    later(700, () => {
      const ended = q.image.includes("crash")
      const box = made(Date.now(), q.name, q.image, {
        ...(ended && { state: "stopped" as const, exit: 1 }),
        restart: q.restart.split(":")[0] as MockContainer["restart"],
        temporary: q.temporary || undefined,
        mem_limit: q.memory || undefined,
        cpu_limit: q.cpus || undefined,
        setup: {
          created: iso(Date.now()),
          ...(q.command.length && { command: q.command }),
          env: Object.entries(q.env).map(([name, value]) => (/pass|secret|token|key/i.test(name) ? { name, value: "", hidden: true } : { name, value })),
          mounts: q.mounts.map((m) => ({ type: m.volume ? "volume" : "bind", source: m.volume ?? m.folder!, target: m.target, read_only: m.read_only })),
          networks: [{ name: q.network || "bridge" }],
        },
      })
      all.push({ ...box, ports: q.ports })
      Object.assign(r, { container: box.id, state: "watching" })
      later(1_500, () => (ended ? over({ state: "ended", code: "ended", exit: 1, log: crash, error: "It ended at once, with exit code 1." }) : over({ state: "running" })))
    })
  }
  const wrong: [string, string, string][] = [
    ["notfound", "image_unknown", `There is no image ${q.image}.`],
    ["private", "image_login", `Docker did not get ${q.image}: it does not exist, or its registry wants a sign-in, and ferrybox has none. Download it with docker pull in a terminal, then try again.`],
    ["arm", "image_arch", `There is no ${q.image} for this computer's kind of processor.`],
    ["limited", "image_rate", "The registry does not give out more images for now. Try again later."],
    ["offline", "image_offline", "Docker does not reach the registry: no such host"],
  ]
  const bad = wrong.find(([word]) => q.image.includes(word))
  if (bad) later(1_200, () => no(bad[1], bad[2]))
  else if (images(0).some((i) => i.name === q.image)) make()
  else {
    const total = 184 * MB
    const load = (done: number) => {
      if (done >= total) return make()
      r.pull = { done, total, layers_done: Math.floor((done / total) * 7), layers: 7 }
      later(250, () => load(done + 9 * MB))
    }
    later(600, () => load(0))
  }
  return json(202, view(r))
}

const view = (r: Run & { timer?: unknown }): Run => {
  const { timer, ...rest } = r
  void timer
  return rest
}

export function dockerActivity(): ActivityItem[] {
  const own = [...runs.values()].map((r): ActivityItem => ({
    id: `docker-run:${r.id}`,
    kind: "docker-run",
    ref: r.id,
    title: `Run ${r.image}`,
    detail: r.state === "pulling" ? "Downloading" : r.ended ? (r.error ?? `Runs as ${r.name}`) : "Starting it",
    state: r.state === "failed" || r.state === "ended" ? "failed" : r.state === "cancelled" ? "stopped" : r.ended ? "done" : "running",
    started: r.started,
    updated: r.ended ?? r.started,
    link: r.container ? `/docker/containers/${r.name}` : "/docker/containers",
    actions: r.cancellable ? ["cancel"] : [],
  }))
  return [...own, ...composeActivity(), ...cleanupActivity(), ...colimaActivity()]
}
export const cancelDockerRun = (id: string) => {
  const r = runs.get(id)
  if (!r?.cancellable) return false
  clearTimeout(r.timer)
  Object.assign(r, { state: "cancelled", cancellable: false, ended: iso(Date.now()) })
  return true
}

// ---- the routes

const did = (verb: "start" | "stop" | "restart") => async (c: DockerCtx) => {
  const box = here(c)
  if (box instanceof Response) return box
  await sleep(600)
  const off = verb === "stop"
  Object.assign(box, { state: off ? "stopped" : "running", since: iso(Date.now()), exit: off ? 0 : undefined, restarts: 0, usage: off ? null : { at: iso(Date.now()), cpu: 3, memory: 90 * MB, net_in: 0, net_out: 0, disk_read: 0, disk_write: 0 } } satisfies Partial<MockContainer>)
  return json(200, acted(box))
}

const own: DockerRoute[] = [
  { method: "GET", pattern: "/v1/docker", handle: () => json(200, status()) },
  { method: "GET", pattern: "/v1/docker/containers", handle: () => json(200, { health: health(), at: health() === "checking" || health() === "absent" ? "0001-01-01T00:00:00Z" : listAt(), containers: health() === "absent" || health() === "checking" ? [] : all.map(plain) } satisfies ContainerList) },
  {
    method: "GET",
    pattern: "/v1/docker/containers/{name}",
    handle: (c) => {
      const box = all.find((x) => x.name === c.p.name)
      return box ? json(200, { ...seen(box), protected: guarded(box), health: health(), at: listAt() } satisfies ContainerDetail) : fail(404, "not_found", `There is no container ${c.p.name}.`)
    },
  },
  { method: "GET", pattern: "/v1/docker/history", handle: (c) => (steps[c.url.searchParams.get("range") as HistoryRange] ? json(200, series(c.url.searchParams.get("range") as HistoryRange, "", machine.cpu, machine.memory_used)) : fail(400, "bad_request", "range is 1h, 24h, 7d, 30d or 1y")) },
  {
    method: "GET",
    pattern: "/v1/docker/containers/{name}/history",
    handle: (c) => {
      const box = all.find((x) => x.name === c.p.name)
      const range = c.url.searchParams.get("range") as HistoryRange
      if (!box) return fail(404, "not_found", `There is no container ${c.p.name}.`)
      if (!steps[range]) return fail(400, "bad_request", "range is 1h, 24h, 7d, 30d or 1y")
      const recent = Date.parse(box.setup.created) > Date.now() - 3_600_000
      return json(200, series(range, box.name, box.usage?.cpu ?? 4, box.usage?.memory ?? box.mem_peak * 0.8, recent ? Date.parse(box.setup.created) : 0))
    },
  },
  { method: "POST", pattern: "/v1/docker/containers/{name}/start", handle: did("start") },
  { method: "POST", pattern: "/v1/docker/containers/{name}/stop", handle: did("stop") },
  { method: "POST", pattern: "/v1/docker/containers/{name}/restart", handle: did("restart") },
  {
    method: "DELETE",
    pattern: "/v1/docker/containers/{name}",
    handle: (c) => {
      const box = here(c)
      if (box instanceof Response) return box
      if (box.state !== "stopped") return fail(409, "not_stopped", `${box.name} is ${box.state}. Stop it before you remove it.`)
      const token = c.url.searchParams.get("confirm")
      const t = token ? tokens.get(token) : undefined
      if (token && t?.name === box.name && t.until > Date.now()) {
        tokens.delete(token)
        all = all.filter((x) => x !== box)
        return new Response(null, { status: 204 })
      }
      if (token) return fail(409, "confirm_stale", "the question ran out: ask again")
      const confirm = crypto.randomUUID()
      const until = Date.now() + 60_000
      tokens.set(confirm, { name: box.name, until })
      return fail(409, "confirm_needed", `this removes ${box.name}. Send the request again with ?confirm=<token>.`, { confirm, expires: iso(until), container: acted(box) })
    },
  },
  {
    method: "PATCH",
    pattern: "/v1/docker/containers/{name}/limits",
    handle: async (c) => {
      const box = here(c)
      if (box instanceof Response) return box
      const q = await c.body<{ memory?: number; cpus?: number; force?: boolean }>()
      const used = box.usage?.memory ?? 0
      if (q.memory && q.memory < used && !q.force) return fail(409, "below_use", `${box.name} uses ${Math.round(used / MB)} MB now, more than ${Math.round(q.memory / MB)} MB. Docker may end it at once. Send "force": true to do it all the same.`, { memory_used: used })
      if (q.memory !== undefined) box.mem_limit = q.memory && q.memory < machine.memory ? q.memory : undefined
      if (q.cpus !== undefined) box.cpu_limit = q.cpus && q.cpus < machine.cpus ? q.cpus : undefined
      return json(200, { ...acted(box), notes: box.project ? ["compose sets its own limits again the next time it makes the container"] : [] })
    },
  },
  {
    method: "GET",
    pattern: "/v1/docker/containers/{name}/logs/stream",
    handle: (c) => {
      const box = here(c)
      return box instanceof Response ? box : logStream(c, box)
    },
  },
  { method: "GET", pattern: "/v1/docker/images", handle: () => away() ?? json(200, { images: images(Date.now()) }) },
  { method: "POST", pattern: "/v1/docker/run", handle: async (c) => away() ?? start(c, await c.body<RunRequest>()) },
  {
    method: "GET",
    pattern: "/v1/docker/runs/{id}",
    handle: (c) => {
      const r = runs.get(c.p.id)
      return r ? json(200, view(r)) : fail(404, "not_found", "ferrybox does not know this run. It forgets them when it starts again.")
    },
  },
  {
    method: "POST",
    pattern: "/v1/docker/runs/{id}/cancel",
    handle: (c) => (cancelDockerRun(c.p.id) ? json(200, view(runs.get(c.p.id)!)) : fail(409, "too_late", "This can only be cancelled while the image downloads.")),
  },
  {
    method: "POST",
    pattern: "/v1/docker/reconnect",
    handle: async () => {
      if (health() === "healthy") return fail(409, "not_needed", "Docker answers: there is nothing to repair.")
      if (health() !== "unreachable") return fail(409, "not_possible", "ferrybox can only repair the connection to Colima's virtual machine, and only while Docker runs in there.")
      if (repairing) return fail(409, "busy", "The connection is being repaired already.")
      repairing = true
      await sleep(3_000)
      repairing = false
      if (repair === "failed") return fail(502, "failed", "The connection could not be repaired: ssh to the virtual machine did not answer in 15 seconds")
      turn("normal")
      const lost = repair === "lost" ? ["127.0.0.1:3001: another program uses it now (node, 4711)"] : []
      return json(200, { new_connection: true, sockets: ["/Users/me/.colima/default/docker.sock"], ports: ["127.0.0.1:3000", "127.0.0.1:8080", "127.0.0.1:5432"], lost })
    },
  },
]

// place is this computer among the places.
function place(): PlaceInfo {
  const list = health() === "absent" ? [] : all.map(seen)
  return { at: "", name: "This Mac", kind: "local", status: status(), containers: countsOf(list) }
}

export const dockerRoutes: DockerRoute[] = [...own, ...alertRoutesFor(status), ...ruleRoutes, ...cleanupRoutes, ...colimaRoutes, ...composeRoutes, ...placeRoutes(place)].map((r) => ({
  ...r,
  handle: (c) => {
    look(c)
    // With ?at=<host> it is about a server.
    return atServer(r.method, r.pattern, c) ?? r.handle(c)
  },
}))
