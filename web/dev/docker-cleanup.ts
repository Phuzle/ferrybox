// The mock's Docker cleanup, on made-up things. ?cleanup=<how> on the page's
// address (it stays until another one is given):
//
//   normal   all of it goes
//   skips    some is used by now, and one fails
//   many     147 images
//   slow     reading takes 12 s
//   failed   reading fails
//   gone     Docker stops answering in the middle
//
// In "empty" there is nothing to free.

import type { ActivityItem } from "../src/lib/activity"
import type { CleanupGroup, CleanupItem, CleanupJob, CleanupList, CleanupQuestion, GroupId } from "../src/lib/docker-cleanup"
import { mockDocker, type DockerCtx, type DockerRoute } from "./docker"
import { iso } from "./fixtures/types"

const MB = 1024 ** 2
const GB = 1024 ** 3
const day = 86_400_000
const ways = ["normal", "skips", "many", "slow", "failed", "gone"] as const
type Way = (typeof ways)[number]

const json = (status: number, body: unknown) => new Response(JSON.stringify(body), { status, headers: { "Content-Type": "application/json", "Cache-Control": "no-store" } })
const fail = (status: number, code: string, error: string) => json(status, { error, code })
const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms))
const ago = (days: number) => iso(Date.now() - days * day)

let way: Way = "normal"
const gone = new Set<string>()
let last: { at: number; way: Way; state: string } | undefined
let n = 0
const tokens = new Map<string, { ids: string; until: number }>()
const jobs = new Map<string, CleanupJob>()

function look(c: DockerCtx) {
  const ref = c.req.headers.get("referer")
  const want = c.url.searchParams.get("cleanup") ?? (ref && URL.canParse(ref) ? new URL(ref).searchParams.get("cleanup") : null)
  if (!ways.includes(want as Way) || want === way) return
  way = want as Way
  gone.clear() // another state begins with all of it
}

const image = (at: number, name: string, size: number, made: number, x: Partial<CleanupItem> = {}): CleanupItem => ({ id: `image:sha256:${at.toString(16).padStart(64, "0")}`, group: "images", name, size, about: true, made: ago(made), final: false, ...x })
const volume = (name: string, size: number, made: number, x: Partial<CleanupItem> = {}): CleanupItem => ({ id: `volume:${name}`, group: "volumes", name, size, made: ago(made), final: true, ...x })
const unnamed = "9f3c1e7a2b40".padEnd(64, "5")

function items(): CleanupItem[] {
  if (mockDocker.state() === "empty") return []
  const old: CleanupItem[] =
    way === "many"
      ? Array.from({ length: 147 }, (_, i) => image(i + 1, `shop/${["web", "api", "worker"][i % 3]}:build-${900 - i}`, (900 - i * 5.5) * MB, i + 1, { shared: 210 * MB }))
      : [
          image(1, "shop/web:build-41", 1.4 * GB, 12, { shared: 310 * MB, note: "Also named shop/web:previous" }),
          image(2, "node:20-bookworm", 1.1 * GB, 48),
          image(3, "shop/web:build-40", 910 * MB, 19, { shared: 310 * MB }),
          image(4, "mongo:7", 812 * MB, 131),
          image(5, "postgres:16-alpine", 274 * MB, 164),
          image(6, "4be1c7d2a090", 96 * MB, 12, { shared: 1.2 * GB, note: "Without a name: left by a build, or replaced by a newer one" }),
          image(7, "ghcr.io/phuzle/ferrybox:latest", 61 * MB, 30, { kept: "Part of ferrybox" }),
        ]
  const stopped = mockDocker
    .containers()
    .filter((c) => c.state === "stopped")
    .map((c): CleanupItem => ({ id: `container:${c.id}`, group: "containers", name: c.name, note: `From ${c.image}`, project: c.project, size: c.written, used: c.since, final: true, ...(c.protected && { kept: "Protected" }) }))
  const cache = (id: string, name: string, note: string, size: number, x: Partial<CleanupItem>): CleanupItem => ({ id: `cache:${id}`, group: "cache", name, note, size, about: true, final: false, ...x })
  return [
    cache("regular", "Build steps", "What each step of a build made", 7.5 * GB, { used: ago(6) }),
    cache("exec.cachemount", "Folders that builds keep", "Such as downloaded packages", 1.6 * GB, { used: ago(20) }),
    cache("source.local", "Files sent to builds", "The folders of your projects, as builds saw them", 210 * MB, { made: ago(6) }),
    ...old,
    ...stopped,
    volume("analytics_clickhouse-old", 3.4 * GB, 96, { project: "analytics", probably: "a ClickHouse database" }),
    volume("shop_postgres-16", 1.8 * GB, 152, { project: "shop", probably: "a PostgreSQL database" }),
    volume(unnamed, 640 * MB, 121, { name: unnamed.slice(0, 12), note: "Without a name" }),
    volume("legacy-uploads", 0, 210, { unknown: true }),
  ].filter((i) => !gone.has(i.id))
}

const sum = (list: { size: number }[]) => list.reduce((m, i) => m + i.size, 0)

function list(): CleanupList {
  const all = items()
  const groups = (["cache", "images", "containers", "volumes"] as GroupId[]).flatMap((id): CleanupGroup[] => {
    const own = all.filter((i) => i.group === id).sort((a, b) => Number(!!a.kept) - Number(!!b.kept) || b.size - a.size)
    return own.length ? [{ id, size: sum(own), about: own.some((i) => i.about || i.unknown) || undefined, items: own }] : []
  })
  return { at: iso(last?.at ?? Date.now()), groups, job: [...jobs.values()].find((j) => !j.ended)?.id }
}

// read is slow, as Docker is, unless it was read a moment ago.
async function read(fresh: boolean): Promise<Response | undefined> {
  const off = mockDocker.away()
  if (off) return off
  if (!fresh && last && last.way === way && last.state === mockDocker.state() && Date.now() - last.at < 120_000) return undefined
  await sleep(way === "slow" ? 12_000 : 1_200)
  if (way === "failed") return fail(502, "failed", "Docker says: the disk usage could not be read: input/output error")
  last = { at: Date.now(), way, state: mockDocker.state() }
  return undefined
}

const whys: Record<string, [CleanupJob["items"][number]["state"], string]> = {
  "image:sha256:2": ["skipped", "The container docs-build uses it now."],
  "image:sha256:4": ["skipped", "It changed since you saw it."],
  "image:sha256:5": ["failed", "Docker says: could not delete the image: device or resource busy"],
}
const short = (id: string) => id.replace(/^image:sha256:0+/, "image:sha256:")

async function work(j: CleanupJob) {
  await sleep(900)
  const step = () => sleep(way === "many" ? 120 : 800)
  j.state = "freeing"
  for (const i of j.items) {
    if (!j.cancellable) break
    i.state = "freeing"
    await step()
    const odd = way === "skips" ? whys[short(i.id)] : undefined
    if (odd) [i.state, i.why] = odd
    else if (way === "gone" && i !== j.items[0]) {
      Object.assign(i, { state: "failed", why: "Docker did not answer, so it is not known whether it is gone." })
      j.error = "Docker stopped answering. What was not reached is still there."
      break
    } else {
      i.state = "removed"
      gone.add(i.id)
      if (i.group === "containers") mockDocker.remove(i.id.slice("container:".length))
    }
  }
  const cancelled = !j.cancellable
  j.cancellable = false
  for (const i of j.items) if (i.state === "waiting") i.state = "left"
  if (!j.error) {
    j.state = "measuring"
    await sleep(1_200)
  }
  last = { at: Date.now(), way, state: mockDocker.state() }
  Object.assign(j, { freed: Math.round(sum(j.items.filter((i) => i.state === "removed")) * (j.error ? 1 : 0.97)), measured: !j.error, state: j.error ? "failed" : cancelled ? "cancelled" : "done", ended: iso(Date.now()) } satisfies Partial<CleanupJob>)
}

export function cancelCleanup(id: string): boolean {
  const j = jobs.get(id)
  if (!j?.cancellable) return false
  j.cancellable = false
  return true
}

export const cleanupActivity = (): ActivityItem[] =>
  [...jobs.values()].map((j) => ({
    id: `docker-cleanup:${j.id}`,
    kind: "docker-cleanup",
    ref: j.id,
    title: "Free space on Docker's disk",
    detail: j.ended ? `Freed ${(j.freed / GB).toFixed(1)} GB` : `${j.items.filter((i) => i.state !== "waiting").length} of ${j.items.length}`,
    state: !j.ended ? "running" : j.state === "failed" || j.items.some((i) => i.state === "failed") ? "failed" : j.state === "cancelled" ? "stopped" : "done",
    started: j.started,
    updated: j.ended ?? j.started,
    link: "/docker/cleanup",
    actions: j.cancellable ? ["cancel"] : [],
  }))

const base = "/v1/docker/cleanup"
const routes: DockerRoute[] = [
  { method: "GET", pattern: base, handle: async (c) => (await read(c.url.searchParams.get("fresh") === "1")) ?? json(200, list()) },
  {
    method: "POST",
    pattern: base,
    handle: async (c) => {
      const { ids } = await c.body<{ ids: string[] }>()
      const no = await read(false)
      if (no) return no
      const order: GroupId[] = ["containers", "images", "volumes", "cache"]
      const own = items()
        .filter((i) => ids.includes(i.id))
        .sort((a, b) => order.indexOf(a.group) - order.indexOf(b.group))
      const key = [...ids].sort().join("\n")
      const token = c.url.searchParams.get("confirm")
      if (!token) {
        if (own.length < ids.length) return fail(409, "changed", `${ids.length - own.length} of these cannot be freed any more: something uses it by now, or it is gone. Look at the list again.`)
        const confirm = `mock-${++n}`
        const until = Date.now() + 120_000
        tokens.set(confirm, { ids: key, until })
        return json(409, { error: "This frees space. Send the same list again with ?confirm=<token>.", code: "confirm_needed", confirm, expires: iso(until), items: own, size: sum(own), about: own.some((i) => i.about || i.unknown) || undefined, lost: [] } satisfies CleanupQuestion & { code: string })
      }
      const t = tokens.get(token)
      tokens.delete(token)
      if (!t || t.ids !== key || t.until < Date.now()) return fail(409, "confirm_stale", "that confirmation is unknown, used or too old: ask again")
      if ([...jobs.values()].some((j) => !j.ended)) return fail(409, "busy", "Space is being freed already. Wait for its end, or cancel it.")
      const j: CleanupJob = { id: `c${++n}`, state: "checking", items: own.map((i) => ({ id: i.id, group: i.group, name: i.name, size: i.size, state: "waiting" })), size: sum(own), freed: 0, measured: false, started: iso(Date.now()), ended: null, cancellable: true }
      jobs.set(j.id, j)
      void work(j)
      return json(202, j)
    },
  },
  { method: "GET", pattern: `${base}/jobs/{id}`, handle: (c) => (jobs.has(c.p.id) ? json(200, jobs.get(c.p.id)) : fail(404, "not_found", "ferrybox does not know this cleanup. It forgets them when it starts again.")) },
  { method: "POST", pattern: `${base}/jobs/{id}/cancel`, handle: (c) => (cancelCleanup(c.p.id) ? json(200, jobs.get(c.p.id)) : fail(409, "too_late", "It is too late to cancel this.")) },
]

export const cleanupRoutes: DockerRoute[] = routes.map((r) => ({
  ...r,
  handle: (c) => {
    look(c)
    return r.handle(c)
  },
}))
