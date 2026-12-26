// Docker as the daemon has it (internal/docker): the shapes of its answers,
// their cache keys, and the calls that change something.

import { confirmFirst, request, send, type Confirm } from "@/lib/api"
import { atPlace, colimaPath, pageAt, placeOf } from "@/lib/docker-place"
import { buildPath } from "@/lib/paths"
import { unlockHeaders } from "@/lib/terminals"

export type DockerHealth = "healthy" | "unreachable" | "fault" | "stopped" | "absent" | "checking" | "no_permission"

export type Machine = {
  cpus: number
  /** Percent of all its cores. */
  cpu: number
  memory: number
  memory_used: number
  disk?: number
  disk_used?: number
  arch: string
  /** cpu and memory_used are what all containers use together: the rest of a
   *  server is not measured. */
  containers_only?: boolean
}

export type DockerStatus = {
  health: DockerHealth
  /** Since when it is so. */
  since: string
  why?: string
  evidence: { name: string; ok: boolean; detail: string }[]
  socket: string
  /** A server is reached over ssh. Absent from older daemons. */
  kind?: "local" | "server"
  provider: "colima" | "other" | "server" | ""
  profile?: string
  version?: string
  /** What Docker runs on, as read at `at`; null before the first reading. */
  machine: Machine | null
  at: string
}

export type ContainerState = "running" | "stopped" | "restarting" | "unhealthy" | "paused"
export type RestartRule = "no" | "on-failure" | "unless-stopped" | "always"

export type Port = {
  /** The port of this computer; 0 or absent when it is not published. */
  host?: number
  container: number
  protocol: string
  /** Other computers reach it too. */
  open?: boolean
}

type Usage = {
  at: string
  /** Percent of one core. */
  cpu: number
  memory: number
  net_in: number
  net_out: number
  disk_read: number
  disk_write: number
}

export type Container = {
  id: string
  name: string
  image: string
  project?: string
  service?: string
  state: ContainerState
  since: string
  exit?: number
  restarts: number
  restart: RestartRule
  ports: Port[]
  depends_on: string[]
  usage: Usage | null
  /** The most memory it used in 30 days. */
  mem_peak: number
  mem_limit?: number
  cpu_limit?: number
  /** What it wrote inside itself. */
  written: number
  log_size?: number
  log_cap?: number
  /** A test container. */
  temporary?: boolean
  /** No rule stops it. */
  protected?: boolean
  /** It is to run once: others wait for its end (Compose's service_completed_successfully). */
  one_shot?: boolean
  /** How often it was killed at its own memory limit in the last 7 days. */
  mem_kills?: number
}

export type ContainerList = { health: DockerHealth; at: string; containers: Container[] }

export type ContainerSetup = {
  created: string
  command: string[]
  folder?: string
  user?: string
  env: { name: string; value: string; hidden?: boolean }[]
  mounts: { type: string; source: string; target: string; read_only?: boolean }[]
  networks: { name: string; address?: string }[]
}

/** setup is null for one that was only seen while Docker did not answer. */
export type ContainerDetail = Container & { health: DockerHealth; at: string; setup: ContainerSetup | null }

export type HistoryRange = "1h" | "24h" | "7d" | "30d" | "1y"
export type Series = { from: string; step: number; cpu: (number | null)[]; memory: (number | null)[] }

/** What an action answers: the container after it. */
export type Acted = {
  id: string
  name: string
  image: string
  state: ContainerState
  since: string
  exit: number | null
  restarts: number
  restart: RestartRule
  mem_limit: number
  cpu_limit: number
}

export type LogLine = { at?: string; stream: "stdout" | "stderr"; text: string; cut?: boolean }

export type DockerImage = { name: string; id: string; size: number; created: string; ports: Port[] }

export type RunMount = { volume?: string; folder?: string; target: string; read_only?: boolean }

/** The body of POST /v1/docker/run. A field it does not know is an error. */
export type RunRequest = {
  image: string
  name: string
  ports: Required<Port>[]
  env: Record<string, string>
  mounts: RunMount[]
  memory: number
  cpus: number
  restart: string
  temporary: boolean
  command: string[]
  network: string
}

export type Run = {
  id: string
  state: "pulling" | "creating" | "starting" | "watching" | "running" | "ended" | "failed" | "cancelled"
  image: string
  name: string
  container: string
  ports: Port[]
  pull: { done: number; total: number; layers_done: number; layers: number } | null
  started: string
  ended: string | null
  cancellable: boolean
  exit: number | null
  log: LogLine[]
  error?: string
  code?: string
  free_port?: number
  notes: string[]
}

/** What a repair of the connection did. Each of lost has its reason: "127.0.0.1:8080: …". */
export type Reconnected = { new_connection: boolean; sockets: string[]; ports: string[]; lost: string[] }

/** Why an action was refused: the body beside its error text. */
export type DockerRefusal = { error: string; code?: string; health?: DockerHealth; memory_used?: number; port?: number; free_port?: number }

const base = "/v1/docker"

function keysAt(at: string) {
  const own = (name: string) => `${base}/containers/${encodeURIComponent(name)}`
  const key = (path: string) => atPlace(at, path)
  return {
    status: key(base),
    containers: key(`${base}/containers`),
    container: (name: string) => key(own(name)),
    history: (range: HistoryRange, name?: string) => key(`${name === undefined ? base : own(name)}/history?range=${range}`),
    images: key(`${base}/images`),
    run: (id: string) => key(`${base}/runs/${encodeURIComponent(id)}`),
  }
}

function apiAt(at: string) {
  const to = (path: string) => atPlace(at, base + path)
  const own = (name: string, path = "") => to(`/containers/${encodeURIComponent(name)}${path}`)
  return {
    act: (name: string, verb: "start" | "stop" | "restart") => request<Acted>("POST", own(name, `/${verb}`)),
    // askRemove changes nothing: the daemon wants a removal confirmed, and
    // answers with the token for remove.
    askRemove: async (name: string): Promise<Confirm> => {
      const r = await confirmFirst<unknown>("DELETE", own(name))
      if ("confirm" in r) return r.confirm
      throw new Error("the daemon answered without asking to confirm")
    },
    remove: (name: string, token: string) => request<void>("DELETE", own(name, `?confirm=${encodeURIComponent(token)}`)),
    limits: (name: string, body: { memory?: number; cpus?: number; force?: boolean }) => request<Acted & { notes: string[] }>("PATCH", own(name, "/limits"), body),
    logStream: (name: string, tail: number, after: string | undefined, signal: AbortSignal) =>
      send("GET", own(name, `/logs/stream?tail=${tail}`), undefined, { headers: after ? { "Last-Event-ID": after } : {}, signal }),
    run: (body: RunRequest) => request<Run>("POST", to("/run"), body, { headers: unlockHeaders() }),
    reconnect: () => request<Reconnected>("POST", to("/reconnect")),
    cancelRun: (id: string) => request<Run>("POST", to(`/runs/${encodeURIComponent(id)}/cancel`)),
  }
}

// Place is one Docker with its keys and calls. What a page starts there stays
// there, whatever the page shows by the time an answer comes.
export type Place = {
  at: string
  server: boolean
  keys: ReturnType<typeof keysAt>
  api: ReturnType<typeof apiAt>
  // to is a Docker page of this place.
  to: (href: string) => string
  // changed are the keys to ask again after something was done there: not the
  // histories.
  changed: (key: string) => boolean
}

const places = new Map<string, Place>()

export function placeAt(at: string): Place {
  let p = places.get(at)
  if (!p) {
    const keys = keysAt(at)
    p = {
      at,
      server: !!at,
      keys,
      api: apiAt(at),
      to: (href) => atPlace(at, href),
      changed: (key) => key === keys.status || (key.startsWith(`${base}/containers`) && placeOf(key) === at && !key.includes("/history")),
    }
    places.set(at, p)
  }
  return p
}

// dockerKeys and dockerApi are those of the page's place, for a dialog that
// is gone once the place changes. Everything else goes by usePlace.
const ofPage = <T extends object>(pick: (p: Place) => T): T => new Proxy({} as T, { get: (_, name) => pick(placeAt(pageAt()))[name as keyof T] })
export const dockerKeys = ofPage((p) => p.keys)
export const dockerApi = ofPage((p) => p.api)

export { colimaPath }
export const containersPath = "/docker/containers"
export const cleanupPath = "/docker/cleanup"
export const overviewPath = "/docker/overview"
export const containerPath = (name: string, at: string = pageAt(), tab?: "logs") => atPlace(at, buildPath("/docker/containers/:name", { name }) + (tab ? `?tab=${tab}` : ""))
export const runPath = `${containersPath}?new=run`
export const likePath = (name: string) => `${runPath}&like=${encodeURIComponent(name)}`
