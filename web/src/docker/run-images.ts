// Example data for "Run a container": what is on this Mac already, and what
// an image says about itself.

import { groupsOf } from "@/docker/cleanup-data"
import { usualMem } from "@/docker/container-history"
import { memFor } from "@/docker/container-limits"
import { containers as firstContainers, GB, MB } from "@/docker/data"
import type { DockerState } from "@/docker/store"

export type ImageFacts = {
  size: number
  // In the container: "5432", "53/udp".
  ports: string[]
  // Where it keeps its data.
  keeps?: string
  // Ends at once without a value for this.
  needs?: string
  memory?: number
}

const known: Record<string, ImageFacts> = {
  postgres: { size: 278 * MB, ports: ["5432"], keeps: "/var/lib/postgresql/data", needs: "POSTGRES_PASSWORD", memory: 512 * MB },
  redis: { size: 42 * MB, ports: ["6379"], keeps: "/data", memory: 256 * MB },
  mongo: { size: 850 * MB, ports: ["27017"], keeps: "/data/db", memory: 1 * GB },
  mysql: { size: 790 * MB, ports: ["3306"], keeps: "/var/lib/mysql", needs: "MYSQL_ROOT_PASSWORD", memory: 1 * GB },
  mariadb: { size: 330 * MB, ports: ["3306"], keeps: "/var/lib/mysql", needs: "MARIADB_ROOT_PASSWORD", memory: 512 * MB },
  nginx: { size: 192 * MB, ports: ["80"], memory: 128 * MB },
  rabbitmq: { size: 240 * MB, ports: ["5672"], keeps: "/var/lib/rabbitmq", memory: 512 * MB },
  adminer: { size: 118 * MB, ports: ["8080"], memory: 128 * MB },
  node: { size: 160 * MB, ports: [] },
  "axllent/mailpit": { size: 32 * MB, ports: ["8025", "1025"] },
  "grafana/grafana": { size: 640 * MB, ports: ["3000"], keeps: "/var/lib/grafana" },
  "clickhouse/clickhouse-server": { size: 720 * MB, ports: ["8123", "9000"], keeps: "/var/lib/clickhouse" },
  "minio/minio": { size: 175 * MB, ports: ["9000", "9001"], keeps: "/data" },
  "getmeili/meilisearch": { size: 180 * MB, ports: ["7700"], keeps: "/meili_data", memory: 512 * MB },
  "timberio/vector": { size: 140 * MB, ports: ["8686"] },
  "shop/web": { size: 940 * MB, ports: ["3000"] },
  "shop/api": { size: 610 * MB, ports: ["8080"] },
  crash: { size: 24 * MB, ports: ["8080"] },
}

const short = (image: string) => image.replace(/^(docker\.io|index\.docker\.io)\//, "").replace(/^library\//, "").replace(/@sha256:.*$/, "")
// repoOf is an image without its version.
export const repoOf = (image: string) => short(image).replace(/:[^:/]*$/, "")
const full = (image: string) => (/:[^:/]*$/.test(short(image)) ? short(image) : `${short(image)}:latest`)

export const factsOf = (image: string): ImageFacts | undefined => known[repoOf(image)]

// The two names that show what can go wrong.
export const isMissing = (image: string) => /(^|\/)notfound$/.test(repoOf(image))
export const isCrash = (image: string) => /(^|\/)crash$/.test(repoOf(image))

// Downloaded while the mockup is open.
const pulled = new Set<string>()
export const keepImage = (image: string) => void pulled.add(full(image))

export function imagesHere(s: DockerState): string[] {
  const unused = groupsOf(s).find((g) => g.id === "images")?.items.map((i) => i.name).filter((n) => !n.includes(" ")) ?? []
  // An image stays when its container is removed.
  const used = [...(s.demo === "empty" ? [] : firstContainers), ...s.containers].map((c) => c.image)
  return [...new Set([...used, ...unused, ...pulled])].sort((a, b) => a.localeCompare(b))
}
export const isHere = (image: string, s: DockerState) => imagesHere(s).some((i) => full(i) === full(image))

// sizeOf is what a download takes; for one nobody knows, made up.
export function sizeOf(image: string): number | undefined {
  if (isMissing(image)) return undefined
  let h = 7
  for (const ch of repoOf(image)) h = (h * 31 + ch.charCodeAt(0)) % 9973
  return factsOf(image)?.size ?? (40 + (h % 360)) * MB
}

// limitsFor: what the same image needed here before, else what is usual for
// it, else enough for most.
export function limitsFor(image: string, s: DockerState): { memory: number; cpus: number; why: string } {
  const peaks = s.containers.filter((c) => !c.created && repoOf(c.image) === repoOf(image)).map((c) => usualMem(c) ?? c.memPeak)
  const memory = peaks.length ? memFor(Math.max(...peaks)) : (factsOf(image)?.memory ?? 1 * GB)
  return { memory: Math.min(memory, s.vm.memory), cpus: Math.min(2, s.vm.cpus), why: peaks.length ? "Enough for what this image used here before." : factsOf(image)?.memory ? "Usual for this image." : "Enough for most." }
}

export type LogLine = [level: "info" | "warn" | "error", text: string]
// endLog is what a container says that ends at once.
export function endLog(image: string): LogLine[] {
  const f = factsOf(image)
  if (isCrash(image) || !f?.needs)
    return [
      ["info", "starting, version 1.4.2"],
      ["info", "reading /etc/app/config.yaml"],
      ["error", "error: open /etc/app/config.yaml: no such file or directory"],
      ["error", "exit status 1"],
    ]
  return [
    ["error", `Error: ${repoOf(image)} is not set up and ${f.needs} is not specified.`],
    ["error", `You must give ${f.needs} a value that is not empty.`],
  ]
}

// needsMet: the value it can't do without is given, or one that stands in.
export const needsMet = (f: ImageFacts | undefined, env: { name: string; value?: string }[]) => !f?.needs || env.some((e) => !!e.value && (e.name.trim() === f.needs || e.name.trim() === `${f.needs}_FILE` || /ALLOW_EMPTY|AUTH_METHOD/.test(e.name)))
