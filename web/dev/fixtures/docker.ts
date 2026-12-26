// The containers of the mock's Docker (dev/docker.ts). Made up; those of
// "normal" show each state and each thing that needs a look.

import type { Container, ContainerSetup, DockerImage, Machine } from "../../src/lib/docker-api"
import { iso } from "./types"

const MB = 1024 ** 2
const GB = 1024 ** 3
const hour = 3_600_000
const day = 24 * hour

// idOf makes 64 hex digits of a name.
const idOf = (name: string) => Array.from({ length: 64 }, (_, i) => ((name.charCodeAt(i % name.length) * (i + 7)) % 16).toString(16)).join("")

export type MockContainer = Container & { setup: ContainerSetup }

export const machine: Machine = { cpus: 6, cpu: 14, memory: 16 * GB, memory_used: 12.9 * GB, disk: 100 * GB, disk_used: 71 * GB, arch: "arm64" }

type Extra = Partial<Omit<Container, "ports">> & {
  ports?: [host: number, inside: number][]
  cpu?: number
  mem?: number
  setup?: Partial<ContainerSetup>
}

export function make(now: number, name: string, project: string | undefined, image: string, x: Extra): MockContainer {
  const { ports = [], cpu = 1, mem = 80 * MB, setup, ...rest } = x
  const since = rest.since ?? iso(now - (project === "shop" ? 18 * hour : 2 * day + 2.5 * hour))
  const off = rest.state === "stopped" || rest.state === "restarting"
  return {
    id: idOf(name),
    name,
    image,
    project,
    service: project && name.slice(project.length + 1),
    state: "running",
    restarts: 0,
    restart: "unless-stopped",
    depends_on: [],
    mem_peak: 120 * MB,
    written: 4 * MB,
    log_size: 6 * MB,
    ...rest,
    since,
    ports: ports.map(([host, container]) => ({ host, container, protocol: "tcp" })),
    usage: off ? null : { at: iso(now), cpu, memory: mem, net_in: 2_000, net_out: 1_000, disk_read: 0, disk_write: 4_000 },
    setup: {
      created: since,
      command: ["/usr/local/bin/entrypoint", "serve", "--listen", "0.0.0.0"],
      env: [{ name: "PATH", value: "/usr/local/bin:/usr/bin:/bin" }],
      mounts: [],
      networks: project ? [{ name: `${project}_default`, address: "172.20.0.4" }] : [{ name: "bridge", address: "172.17.0.3" }],
      ...setup,
    },
  }
}

export function containers(now: number): MockContainer[] {
  const c = (name: string, project: string | undefined, image: string, x: Extra) => make(now, name, project, image, x)
  return [
    c("shop-web", "shop", "shop/web:dev", { cpu: 6, mem: 412 * MB, mem_peak: 640 * MB, ports: [[3000, 3000]], depends_on: ["shop-api"], setup: { mounts: [{ type: "bind", source: "/Users/me/Devs/shop/web", target: "/app" }], env: [{ name: "NODE_ENV", value: "development" }, { name: "SESSION_SECRET", value: "", hidden: true }] } }),
    c("shop-api", "shop", "shop/api:dev", { cpu: 11, mem: 356 * MB, mem_peak: 520 * MB, mem_limit: GB, ports: [[8080, 8080]], depends_on: ["shop-postgres", "shop-redis"], log_size: 1.9 * GB }),
    c("shop-worker", "shop", "shop/api:dev", { state: "restarting", since: iso(now - 40_000), restarts: 9, mem_peak: 300 * MB, depends_on: ["shop-postgres", "shop-redis"], exit: 1, restart: "always" }),
    c("shop-postgres", "shop", "postgres:17-alpine", {
      cpu: 3,
      mem: 268 * MB,
      mem_peak: 410 * MB,
      ports: [[5432, 5432]],
      setup: {
        command: ["docker-entrypoint.sh", "postgres", "-c", "max_connections=200"],
        env: [{ name: "POSTGRES_USER", value: "shop" }, { name: "POSTGRES_PASSWORD", value: "", hidden: true }, { name: "PGDATA", value: "/var/lib/postgresql/data" }],
        mounts: [{ type: "volume", source: "shop_postgres", target: "/var/lib/postgresql/data" }],
      },
    }),
    c("shop-redis", "shop", "redis:8-alpine", { mem: 22 * MB, mem_peak: 30 * MB, ports: [[6379, 6379]], setup: { mounts: [{ type: "volume", source: "shop_redis", target: "/data" }] } }),
    c("analytics-clickhouse", "analytics", "clickhouse/clickhouse-server:25.8", { cpu: 38, mem: 5.6 * GB, mem_peak: 5.6 * GB, ports: [[8123, 8123], [9000, 9000]], setup: { mounts: [{ type: "volume", source: "analytics_clickhouse", target: "/var/lib/clickhouse" }] } }),
    c("analytics-grafana", "analytics", "grafana/grafana:12.1", { cpu: 2, mem: 184 * MB, mem_peak: 230 * MB, ports: [[3001, 3000]], depends_on: ["analytics-clickhouse"] }),
    c("analytics-vector", "analytics", "timberio/vector:0.49", { cpu: 4, mem: 241 * MB, mem_peak: 256 * MB, mem_limit: 256 * MB, cpu_limit: 1, depends_on: ["analytics-clickhouse"] }),
    c("media-minio", "media", "minio/minio:latest", { state: "unhealthy", mem: 620 * MB, mem_peak: 1.1 * GB, ports: [[9001, 9001]], log_cap: 50 * MB }),
    c("mailpit", undefined, "axllent/mailpit:v1.27", { mem: 28 * MB, mem_peak: 34 * MB, ports: [[8025, 8025]], restart: "no" }),
    c("test-mongo-1", undefined, "mongo:8", { cpu: 5, mem: 1.3 * GB, mem_peak: 1.6 * GB, temporary: true, restart: "no", since: iso(now - 5 * hour) }),
    c("test-mongo-2", undefined, "mongo:8", { cpu: 4, mem: 1.2 * GB, mem_peak: 1.5 * GB, temporary: true, restart: "no", since: iso(now - 5 * hour) }),
    c("docs-site", "docs", "node:22-alpine", { state: "stopped", since: iso(now - 2 * day), mem_peak: 380 * MB, exit: 0, restart: "no" }),
    c("docs-search", "docs", "getmeili/meilisearch:v1.22", { state: "stopped", since: iso(now - 2 * day), mem_peak: 210 * MB, exit: 3, restart: "no" }),
  ]
}

// made is a container that was run from the page.
export const made = (now: number, name: string, image: string, x: Extra) => make(now, name, undefined, image, { since: iso(now), written: 0, log_size: 2_000, mem_peak: 40 * MB, mem: 40 * MB, ...x })

const usual: Record<string, number> = { "postgres:17-alpine": 5432, "redis:8-alpine": 6379, "mongo:8": 27017, "axllent/mailpit:v1.27": 8025, "grafana/grafana:12.1": 3000, "nginx:alpine": 80 }
export const images = (now: number): DockerImage[] =>
  Object.entries(usual).map(([name, port], i) => ({ name, id: `sha256:${idOf(name)}`, size: (60 + i * 90) * MB, created: iso(now - (i + 3) * day), ports: [{ container: port, protocol: "tcp" }] }))
