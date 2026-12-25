// Example data for the Docker mockup (.hq/docs/doksok-plan.md). Made up, no
// Docker is read: the shapes are a guess at the API to come.

import type { Setup } from "@/docker/container-details"
import type { Values } from "@/lib/chart"
import type { Tone } from "@/lib/tone"

export const MB = 1024 ** 2
export const GB = 1024 ** 3
const MIN = 60_000
const HOUR = 60 * MIN
const DAY = 24 * HOUR
export const now = Date.now()
export const ago = (ms: number) => now - ms
export { MIN, HOUR, DAY }

export type RunState = "running" | "stopped" | "restarting" | "unhealthy"
export type Restart = "always" | "unless-stopped" | "on-failure" | "no"

export type Container = {
  name: string
  // The Compose project; none for one started by hand.
  project?: string
  image: string
  state: RunState
  since: number
  cpu: number // percent of one core
  cpuLimit?: number // cores
  mem: number
  memPeak: number // the most in 30 days
  memLimit?: number
  netIn: number // bytes a second
  netOut: number
  disk: number // what it wrote itself
  logSize: number
  logCap?: number
  restart: Restart
  ports: string[]
  dependsOn?: string[]
  // Never stopped by a rule (databases).
  protected?: boolean
  // Marked as a test container.
  temporary?: boolean
  exit?: number
  why?: string
  // Its ports are open to other computers too.
  shared?: boolean
  // Started from here: when, and what with.
  created?: number
  setup?: Setup
}

const c = (name: string, project: string | undefined, image: string, x: Partial<Container>): Container => ({
  name, project, image, state: "running", since: project === "shop" ? ago(18 * HOUR) : ago(2 * DAY + 2.5 * HOUR), cpu: 1, mem: 80 * MB, memPeak: 120 * MB, netIn: 2_000, netOut: 1_000, disk: 4 * MB, logSize: 6 * MB, restart: "unless-stopped", ports: [], ...x,
})

export const containers: Container[] = [
  c("shop-web", "shop", "shop/web:dev", { cpu: 6, mem: 412 * MB, memPeak: 640 * MB, ports: ["3000"], dependsOn: ["shop-api"], netIn: 48_000, netOut: 210_000 }),
  c("shop-api", "shop", "shop/api:dev", { cpu: 11, mem: 356 * MB, memPeak: 520 * MB, memLimit: 1 * GB, ports: ["8080"], dependsOn: ["shop-postgres", "shop-redis"], logSize: 1.9 * GB }),
  c("shop-worker", "shop", "shop/api:dev", { state: "restarting", since: ago(40_000), cpu: 0, mem: 0, memPeak: 300 * MB, dependsOn: ["shop-postgres", "shop-redis"], exit: 1, why: "Restarted 9 times in 10 min, exit code 1", restart: "always" }),
  c("shop-postgres", "shop", "postgres:17-alpine", { cpu: 3, mem: 268 * MB, memPeak: 410 * MB, ports: ["5432"], protected: true, disk: 2 * MB }),
  c("shop-redis", "shop", "redis:8-alpine", { mem: 22 * MB, memPeak: 30 * MB, ports: ["6379"], protected: true }),
  c("analytics-clickhouse", "analytics", "clickhouse/clickhouse-server:25.8", { cpu: 38, mem: 5.6 * GB, memPeak: 5.6 * GB, ports: ["8123", "9000"], protected: true, why: "Memory grew from 1.2 GB to 5.6 GB in 6 h, no limit" }),
  c("analytics-grafana", "analytics", "grafana/grafana:12.1", { cpu: 2, mem: 184 * MB, memPeak: 230 * MB, ports: ["3001"], dependsOn: ["analytics-clickhouse"] }),
  c("analytics-vector", "analytics", "timberio/vector:0.49", { cpu: 4, mem: 96 * MB, memPeak: 256 * MB, memLimit: 256 * MB, dependsOn: ["analytics-clickhouse"] }),
  c("media-minio", "media", "minio/minio:latest", { state: "unhealthy", cpu: 1, mem: 620 * MB, memPeak: 1.1 * GB, ports: ["9001"], why: "Health check failed 4 times: connection refused", protected: true }),
  c("mailpit", undefined, "axllent/mailpit:v1.27", { mem: 28 * MB, memPeak: 34 * MB, ports: ["8025"], restart: "no", since: ago(2 * DAY + 2 * HOUR) }),
  c("test-mongo-1", undefined, "mongo:8", { cpu: 5, mem: 1.3 * GB, memPeak: 1.6 * GB, temporary: true, restart: "no", since: ago(5 * HOUR), why: "Test container, idle for 4 h" }),
  c("test-mongo-2", undefined, "mongo:8", { cpu: 4, mem: 1.2 * GB, memPeak: 1.5 * GB, temporary: true, restart: "no", since: ago(5 * HOUR), why: "Test container, idle for 4 h" }),
  c("docs-site", "docs", "node:22-alpine", { state: "stopped", since: ago(2 * DAY), cpu: 0, mem: 0, memPeak: 380 * MB, exit: 0, restart: "no" }),
  c("docs-search", "docs", "getmeili/meilisearch:v1.22", { state: "stopped", since: ago(2 * DAY), cpu: 0, mem: 0, memPeak: 210 * MB, exit: 0, restart: "no" }),
]

export type VM = { name: string; cpus: number; memory: number; memoryUsed: number; disk: number; diskUsed: number; cpu: number; since: number; arch: string; docker: string }
export const vm: VM = { name: "default", cpus: 6, memory: 16 * GB, memoryUsed: 12.9 * GB, disk: 100 * GB, diskUsed: 71 * GB, cpu: 14, since: ago(2 * DAY + 2.6 * HOUR), arch: "arm64", docker: "29.1.2" }
export const mac = { cpus: 10, memory: 24 * GB, diskFree: 212 * GB }

// series is a made-up line that ends at end: grow makes it climb over the
// last part, gap leaves a hole (0 to 1) nobody measured.
export function series(seed: string, end: number, o: { n?: number; grow?: number; noise?: number; gap?: [number, number] } = {}): Values {
  const { n = 288, grow = 0, noise = 0.08, gap } = o
  let h = 7
  for (const ch of seed) h = (h * 31 + ch.charCodeAt(0)) % 2147483647
  const next = () => (h = (h * 48271) % 2147483647) / 2147483647
  return Array.from({ length: n }, (_, i) => {
    const at = i / (n - 1)
    const r = next()
    if (gap && at >= gap[0] && at <= gap[1]) return null
    if (i === n - 1) return end
    const base = grow && at > 0.7 ? end * (1 - grow * (1 - (at - 0.7) / 0.3)) : end * (1 - grow)
    return Math.max(0, base * (1 + (r - 0.5) * 2 * noise + Math.sin(at * 18) * noise * 0.6))
  })
}

export type AlertKind = "memory" | "low-memory" | "disk" | "logs" | "crash-loop" | "health" | "connection" | "oom-vm" | "oom-container"
export type DockerAlert = {
  id: string
  kind: AlertKind
  tone: Tone
  title: string
  body: string
  at: number
  // Ended; open ones have none.
  ended?: number
  container?: string
}
export const alerts: DockerAlert[] = [
  { id: "a1", kind: "low-memory", tone: "bad", title: "Memory is running low", body: "3.1 GB of 16 GB left. analytics-clickhouse uses 5.6 GB and has no limit.", at: ago(12 * MIN) },
  { id: "a2", kind: "crash-loop", tone: "bad", title: "shop-worker keeps restarting", body: "9 restarts in 10 minutes, exit code 1.", at: ago(10 * MIN), container: "shop-worker" },
  { id: "a3", kind: "health", tone: "warn", title: "media-minio fails its health check", body: "4 times in a row: connection refused.", at: ago(34 * MIN), container: "media-minio" },
  { id: "a4", kind: "logs", tone: "warn", title: "shop-api's log is large", body: "1.9 GB, and it has no size limit.", at: ago(5 * HOUR), container: "shop-api" },
  { id: "i1", kind: "oom-vm", tone: "bad", title: "Docker ran out of memory", body: "The kernel ended 3 processes to free memory.", at: ago(DAY + 2 * HOUR), ended: ago(DAY + 2 * HOUR - 6 * MIN) },
  { id: "i2", kind: "connection", tone: "bad", title: "Docker could not be reached", body: "18 minutes. The containers kept running.", at: ago(2 * DAY + 3 * HOUR), ended: ago(2 * DAY + 3 * HOUR - 18 * MIN) },
  { id: "i3", kind: "oom-container", tone: "warn", title: "analytics-vector hit its memory limit", body: "Its own limit of 256 MB. Nothing else was affected.", at: ago(4 * DAY), ended: ago(4 * DAY - MIN), container: "analytics-vector" },
]
