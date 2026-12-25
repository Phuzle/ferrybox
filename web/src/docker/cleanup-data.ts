// Example data for Cleanup: what can be freed, and what already was.

import { containers as firstContainers, DAY, GB, MB, ago, type Container } from "@/docker/data"
import { dockerState, setDocker, type DockerState } from "@/docker/store"

export type GroupId = "cache" | "images" | "containers" | "logs" | "volumes"
export type Item = {
  id: string
  name: string
  // What it is, in a few words.
  note: string
  size: number
  used?: number
  // For a volume: what is probably in it.
  holds?: string
  container?: string
}
export type Group = {
  id: GroupId
  name: string
  // What it costs to free it.
  risk: string
  // Can be made or downloaded again, so it is ticked from the start.
  safe: boolean
  items: Item[]
}

// Least risk first, and that is most of the space too.
const about: Omit<Group, "items">[] = [
  { id: "cache", name: "Build cache", risk: "Safe. The next build takes longer.", safe: true },
  { id: "images", name: "Images nothing uses", risk: "Low risk. Docker downloads or builds them again when needed.", safe: true },
  { id: "containers", name: "Stopped containers", risk: "What they wrote inside themselves is lost. Volumes stay.", safe: false },
  { id: "logs", name: "Large logs", risk: "The older lines are lost, the newest 10 MB stay.", safe: false },
  { id: "volumes", name: "Volumes nothing uses", risk: "May hold data that exists nowhere else. You confirm each one.", safe: false },
]

const cache: Item[] = [
  { id: "c1", name: "shop/web", note: "Build steps", size: 4.2 * GB, used: ago(6 * DAY) },
  { id: "c2", name: "shop/api", note: "Build steps", size: 3.3 * GB, used: ago(9 * DAY) },
  { id: "c3", name: "npm and Go packages", note: "Downloads kept for builds", size: 1.6 * GB, used: ago(20 * DAY) },
]
const images: Item[] = [
  { id: "m1", name: "shop/web, 3 older builds", note: "Built here", size: 2.3 * GB, used: ago(12 * DAY) },
  { id: "m2", name: "node:20-bookworm", note: "Downloaded", size: 1.6 * GB, used: ago(48 * DAY) },
  { id: "m3", name: "mongo:7", note: "Downloaded", size: 0.8 * GB, used: ago(31 * DAY) },
  { id: "m4", name: "postgres:16-alpine", note: "Downloaded", size: 0.4 * GB, used: ago(64 * DAY) },
]
const volumes: Item[] = [
  { id: "v1", name: "analytics_clickhouse-backup", note: "analytics", size: 3.4 * GB, used: ago(36 * DAY), holds: "ClickHouse backup files, from the project analytics" },
  { id: "v2", name: "shop_postgres-data-old", note: "shop", size: 1.8 * GB, used: ago(92 * DAY), holds: "A Postgres 16 database, from the project shop" },
  { id: "v3", name: "9f3c1e7a2b40", note: "No project", size: 640 * MB, used: ago(120 * DAY), holds: "A MongoDB database, probably from a test" },
  { id: "v4", name: "legacy-uploads", note: "No project", size: 120 * MB, used: ago(210 * DAY), holds: "Files, mostly pictures" },
]

// What Trim leaves of a log, and from which size on one is offered.
const kept = 10 * MB
const large = 100 * MB

// What was freed, for as long as Docker's disk is as it was left by that:
// showing another state of the mockup brings everything back.
let gone: { diskUsed: number; ids: Set<string> } = { diskUsed: -1, ids: new Set() }

const wasStopped = (c: Container) => firstContainers.find((f) => f.name === c.name)?.state === "stopped"

export function groupsOf(s: DockerState): Group[] {
  if (s.demo === "empty") return []
  // Turned off, all of them are stopped: only the ones that were before count.
  const stopped = s.containers.filter((c) => c.state === "stopped" && (s.demo !== "stopped" || wasStopped(c)))
  const calm = s.demo === "calm"
  const items: Record<GroupId, Item[]> = {
    cache: calm ? cache.slice(2) : cache,
    images: calm ? images.slice(3) : images,
    containers: stopped.map((c) => ({ id: `s-${c.name}`, name: c.name, note: c.project ?? "No project", size: c.disk, used: c.since, container: c.name })),
    logs: s.containers.filter((c) => c.logSize > large).map((c) => ({ id: `l-${c.name}`, name: c.name, note: c.logCap ? "Has a size limit" : "Has no size limit", size: c.logSize - kept, container: c.name })),
    volumes: calm ? volumes.slice(3) : volumes,
  }
  const ids = gone.diskUsed === s.vm.diskUsed ? gone.ids : new Set<string>()
  return about.map((g) => ({ ...g, items: items[g.id].filter((i) => !ids.has(i.id)).sort((a, b) => b.size - a.size) })).filter((g) => g.items.length > 0)
}

export type Picked = { group: Group; items: Item[] }[]

export const totalOf = (picked: Picked) => picked.reduce((n, p) => n + p.items.reduce((m, i) => m + i.size, 0), 0)

// free takes the picked things away.
export function free(picked: Picked): void {
  const s = dockerState()
  const of = (id: GroupId) => picked.find((p) => p.group.id === id)?.items ?? []
  const before = gone.diskUsed === s.vm.diskUsed ? gone.ids : []
  const removed = new Set(of("containers").map((i) => i.container))
  const trimmed = new Set(of("logs").map((i) => i.container))
  const diskUsed = s.vm.diskUsed - totalOf(picked)
  gone = { diskUsed, ids: new Set([...before, ...[...of("cache"), ...of("images"), ...of("volumes")].map((i) => i.id)]) }
  setDocker({
    vm: { ...s.vm, diskUsed },
    containers: s.containers.filter((c) => !removed.has(c.name)).map((c) => (trimmed.has(c.name) ? { ...c, logSize: kept } : c)),
    alerts: s.alerts.map((a) => (a.kind === "logs" && !a.ended && a.container && trimmed.has(a.container) ? { ...a, ended: Date.now() } : a)),
  })
}

// amount is a size with one decimal from a GB on: what is freed is counted.
export function amount(bytes: number): string {
  if (bytes >= GB) return `${(bytes / GB).toFixed(1).replace(/\.0$/, "")} GB`
  if (bytes >= MB) return `${Math.round(bytes / MB)} MB`
  return bytes === 0 ? "0" : `${Math.max(1, Math.round(bytes / 1024))} KB`
}
