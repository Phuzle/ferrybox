// Example settings of the containers, for their Details tab. Secret values
// are never here: the engine leaves them out before a page sees them.

import type { Container } from "@/docker/data"
import type { RunPort } from "@/docker/run-command"

export type Env = { name: string; value?: string } // no value: a secret
export type Mount = { from: string; volume: boolean; to: string; readOnly?: boolean }
export type Setup = { command: string; env: Env[]; mounts: Mount[]; network?: string; ports?: RunPort[] }

const code = (c: Container, dir: string): Mount => ({ from: `~/Devs/${c.project ?? "shop"}/${dir}`, volume: false, to: "/app" })

const setups: Record<string, (c: Container) => Setup> = {
  "shop-web": (c) => ({ command: "bun run dev", env: [{ name: "API_URL", value: "http://shop-api:8080" }, { name: "PORT", value: "3000" }, { name: "SESSION_SECRET" }], mounts: [code(c, "web")] }),
  "shop-api": (c) => ({ command: "air -c .air.toml", env: [{ name: "DATABASE_URL" }, { name: "LOG_LEVEL", value: "debug" }, { name: "PAYMENTS_API_KEY" }, { name: "REDIS_URL", value: "redis://shop-redis:6379" }], mounts: [code(c, "api")] }),
  "shop-worker": (c) => ({ command: "go run ./cmd/worker", env: [{ name: "DATABASE_URL" }, { name: "QUEUE", value: "orders" }, { name: "REDIS_URL", value: "redis://shop-redis:6379" }], mounts: [code(c, "api")] }),
  "shop-postgres": () => ({ command: "postgres", env: [{ name: "POSTGRES_DB", value: "shop" }, { name: "POSTGRES_PASSWORD" }, { name: "POSTGRES_USER", value: "shop" }], mounts: [{ from: "shop_postgres-data", volume: true, to: "/var/lib/postgresql/data" }] }),
  "shop-redis": () => ({ command: "redis-server --save 60 1", env: [], mounts: [{ from: "shop_redis-data", volume: true, to: "/data" }] }),
  "analytics-clickhouse": () => ({ command: "clickhouse-server", env: [{ name: "CLICKHOUSE_DB", value: "events" }, { name: "CLICKHOUSE_PASSWORD" }], mounts: [{ from: "analytics_clickhouse-data", volume: true, to: "/var/lib/clickhouse" }, { from: "~/Devs/analytics/clickhouse.xml", volume: false, to: "/etc/clickhouse-server/config.d/local.xml", readOnly: true }] }),
  "media-minio": () => ({ command: "server /data --console-address :9001", env: [{ name: "MINIO_ROOT_PASSWORD" }, { name: "MINIO_ROOT_USER", value: "media" }], mounts: [{ from: "media_minio-data", volume: true, to: "/data" }] }),
  "docs-search": () => ({ command: "meilisearch", env: [{ name: "MEILI_MASTER_KEY" }], mounts: [{ from: "docs_meili-data", volume: true, to: "/meili_data" }] }),
}
export const ownCommand = "The image's own"
export const networkOf = (c: Container) => setupOf(c).network ?? (c.project ? `${c.project}_default` : "bridge")
export const setupOf = (c: Container): Setup => c.setup ?? setups[c.name]?.(c) ?? { command: ownCommand, env: [{ name: "TZ", value: "UTC" }], mounts: [] }
