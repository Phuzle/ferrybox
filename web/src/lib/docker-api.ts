// Docker as the daemon has it (internal/docker): the shapes of its answers,
// their cache keys, and the calls that change something.

import { confirmFirst, request, send, type Confirm } from "@/lib/api"
import { buildPath } from "@/lib/paths"
import { unlockHeaders } from "@/lib/terminals"

export type DockerHealth = "healthy" | "unreachable" | "fault" | "stopped" | "absent" | "checking"

export type Machine = {
  cpus: number
  /** Percent of all its cores. */
  cpu: number
  memory: number
  memory_used: number
  disk?: number
  disk_used?: number
  arch: string
}

export type DockerStatus = {
  health: DockerHealth
  /** Since when it is so. */
  since: string
  why?: string
  evidence: { name: string; ok: boolean; detail: string }[]
  socket: string
  provider: "colima" | "other" | ""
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
const at = (name: string) => `${base}/containers/${encodeURIComponent(name)}`

export const dockerKeys = {
  status: base,
  containers: `${base}/containers`,
  container: at,
  history: (range: HistoryRange, name?: string) => `${name === undefined ? base : at(name)}/history?range=${range}`,
  images: `${base}/images`,
  run: (id: string) => `${base}/runs/${encodeURIComponent(id)}`,
}

export const dockerApi = {
  act: (name: string, verb: "start" | "stop" | "restart") => request<Acted>("POST", `${at(name)}/${verb}`),
  // askRemove changes nothing: the daemon wants a removal confirmed, and
  // answers with the token for remove.
  askRemove: async (name: string): Promise<Confirm> => {
    const r = await confirmFirst<unknown>("DELETE", at(name))
    if ("confirm" in r) return r.confirm
    throw new Error("the daemon answered without asking to confirm")
  },
  remove: (name: string, token: string) => request<void>("DELETE", `${at(name)}?confirm=${encodeURIComponent(token)}`),
  limits: (name: string, body: { memory?: number; cpus?: number; force?: boolean }) => request<Acted & { notes: string[] }>("PATCH", `${at(name)}/limits`, body),
  logStream: (name: string, tail: number, after: string | undefined, signal: AbortSignal) =>
    send("GET", `${at(name)}/logs/stream?tail=${tail}`, undefined, { headers: after ? { "Last-Event-ID": after } : {}, signal }),
  run: (body: RunRequest) => request<Run>("POST", `${base}/run`, body, { headers: unlockHeaders() }),
  reconnect: () => request<Reconnected>("POST", `${base}/reconnect`),
  cancelRun: (id: string) => request<Run>("POST", `${dockerKeys.run(id)}/cancel`),
}

export const containersPath = "/docker/containers"
export const colimaPath = "/docker/colima"
export const cleanupPath = "/docker/cleanup"
export const containerPath = (name: string) => buildPath("/docker/containers/:name", { name })
export const runPath = `${containersPath}?new=run`
export const likePath = (name: string) => `${runPath}&like=${encodeURIComponent(name)}`
