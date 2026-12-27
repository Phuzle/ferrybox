// What Docker keeps and nothing uses, and freeing it: the daemon's answers,
// and what the Cleanup page says about them. No React in here (bun test
// drives this).

import { runAction } from "@/lib/actions"
import { activityKeys } from "@/lib/activity"
import { ApiError, confirmFirst, request, type Confirm } from "@/lib/api"
import { size } from "@/lib/docker"
import { placeAt } from "@/lib/docker-api"
import { atPlace, onPlace } from "@/lib/docker-place"
import { sentence, timeAgo } from "@/lib/format"
import { queryCache } from "@/lib/query"

export type GroupId = "cache" | "images" | "containers" | "volumes"

/** One thing that nothing uses. Size is what comes free; about: it can be more or less. */
export type CleanupItem = {
  id: string
  group: GroupId
  name: string
  note?: string
  project?: string
  size: number
  about?: boolean
  /** Docker did not say how big it is. */
  unknown?: boolean
  shared?: number
  /** When it was last used, where that is known. */
  used?: string
  made?: string
  /** What is in a volume, by its name: "a PostgreSQL database". */
  probably?: string
  /** Why it only goes when it is ticked by itself. */
  kept?: string
  /** What is in it can't be made or downloaded again. */
  final: boolean
}
export type CleanupGroup = { id: GroupId; size: number; about?: boolean; items: CleanupItem[] }
/** GET /v1/docker/cleanup. Job is the one that goes on now. */
export type CleanupList = { at: string; groups: CleanupGroup[]; job?: string }

/** What goes, to be confirmed: the token is good for exactly these. */
export type CleanupQuestion = Confirm & { items: CleanupItem[]; size: number; about?: boolean; lost: string[] }

export type CleanupResult = { id: string; group: GroupId; name: string; size: number; state: "waiting" | "freeing" | "removed" | "skipped" | "failed" | "left"; why?: string }
export type CleanupJob = {
  id: string
  state: "checking" | "freeing" | "measuring" | "done" | "cancelled" | "failed"
  items: CleanupResult[]
  size: number
  freed: number
  /** Docker was asked again how much came free. */
  measured: boolean
  started: string
  ended: string | null
  cancellable: boolean
  error?: string
}

const base = "/v1/docker/cleanup"
// cleanupKeys and cleanupApi are those of one place (lib/docker-place).
export const cleanupKeys = (at: string) => ({ list: atPlace(at, base), job: (id: string) => atPlace(at, `${base}/jobs/${encodeURIComponent(id)}`) })

export const cleanupApi = (at: string) => ({
  // fresh asks Docker, which can take many seconds. Without it the daemon
  // gives what it read a moment ago.
  fresh: () => request<CleanupList>("GET", atPlace(at, `${base}?fresh=1`)),
  // ask changes nothing: it answers with exactly what would go.
  ask: async (ids: string[]): Promise<CleanupQuestion> => {
    const r = await confirmFirst<unknown>("POST", atPlace(at, base), { ids })
    if ("confirm" in r) return r.confirm as CleanupQuestion
    throw new Error("the daemon answered without asking to confirm")
  },
  free: (ids: string[], token: string) => request<CleanupJob>("POST", atPlace(at, `${base}?confirm=${encodeURIComponent(token)}`), { ids }),
  cancel: (id: string) => request<CleanupJob>("POST", atPlace(at, `${base}/jobs/${encodeURIComponent(id)}/cancel`)),
})

// cleanupChanged are the keys to ask again after something was freed.
export const cleanupChanged = (at: string) => (key: string) => key === cleanupKeys(at).list || key === activityKeys.list || placeAt(at).changed(key)

// ---- the list

type Words = {
  name: string
  // What it costs to free it.
  risk: string
  // One of them, beside its name.
  one: string
  // Docker can usually make or download these again, so it is ticked from the start.
  safe: boolean
}
export const groupWords: Record<GroupId, Words> = {
  cache: { name: "Build cache", risk: "Safe. The next build takes longer.", one: "Build cache", safe: true },
  images: { name: "Images nothing uses", risk: "Low risk. Docker downloads or builds them again when needed.", one: "Image", safe: true },
  containers: { name: "Stopped containers", risk: "What they wrote inside themselves is lost. Volumes stay.", one: "Container", safe: false },
  volumes: { name: "Volumes nothing uses", risk: "May hold data that exists nowhere else. You confirm each one.", one: "Volume", safe: false },
}

// Ticks is what was ticked or unticked by hand.
export type Ticks = Readonly<Record<string, boolean>>

// isTicked: the rest is as its group begins. What is protected, or
// ferrybox's own, waits for a tick of its own.
export const isTicked = (i: CleanupItem, ticks: Ticks) => ticks[i.id] ?? (groupWords[i.group].safe && !i.kept)

export const tickedOf = (list: CleanupList | undefined, ticks: Ticks) => (list?.groups ?? []).flatMap((g) => g.items.filter((i) => isTicked(i, ticks)))

// tickAll ticks a group, or takes all its ticks away. It never ticks what is
// kept, nor a volume: each of those is asked about by itself.
export function tickAll(g: CleanupGroup, on: boolean, ticks: Ticks): Ticks {
  const items = on ? g.items.filter((i) => !i.kept && i.group !== "volumes") : g.items
  return { ...ticks, ...Object.fromEntries(items.map((i) => [i.id, on])) }
}

export type Amount = { size: number; about?: boolean }
export const sumOf = (items: CleanupItem[]): Amount => ({ size: items.reduce((n, i) => n + i.size, 0), about: items.some((i) => i.about || i.unknown) })
export const amount = (a: Amount) => (a.about ? `about ${size(a.size)}` : size(a.size))
export const itemSize = (i: CleanupItem) => (i.unknown ? "Not known" : size(i.size))

// freeWords are the button's: what is in it can also have no size.
export const freeWords = (items: CleanupItem[]) => {
  const a = sumOf(items)
  return a.size > 0 ? `Free ${amount(a)}` : `Free ${items.length === 1 ? "1 item" : `${items.length} items`}`
}

// whenOf is when it was last used. Where nobody knows that, it is when it was
// made, and says so.
export function whenOf(i: CleanupItem, now = Date.now()): string {
  if (i.used) return timeAgo(i.used, now)
  return i.made ? `Made ${timeAgo(i.made, now)}` : "Not known"
}

// aboutItem is the line under its name.
export function aboutItem(i: CleanupItem): string {
  return [i.kept && `${i.kept}: it stays unless you tick it here`, i.probably ? `Probably ${i.probably}` : i.note, i.project && `Project ${i.project}`].filter(Boolean).join(". ")
}

// ---- a job

export const over = (j: CleanupJob | undefined) => !!j?.ended
const count = (j: CleanupJob, state: CleanupResult["state"]) => j.items.filter((i) => i.state === state).length

// progressOf is how far it is, in words and in percent.
export function progressOf(j: CleanupJob | undefined): { text: string; percent: number } {
  if (!j || j.state === "checking") return { text: "Looking at what is still unused", percent: 0 }
  if (j.state === "measuring") return { text: "Asking Docker how much came free", percent: 100 }
  const done = j.items.filter((i) => i.state !== "waiting" && i.state !== "freeing").length
  const now = j.items.find((i) => i.state === "freeing")
  return { text: now ? `${done + 1} of ${j.items.length}: ${now.name}` : `${done} of ${j.items.length}`, percent: Math.round((done / Math.max(1, j.items.length)) * 100) }
}

// resultOf is what came of it. good: all of it went.
export function resultOf(j: CleanupJob): { title: string; text: string; good: boolean } {
  const n = { removed: count(j, "removed"), skipped: count(j, "skipped"), failed: count(j, "failed"), left: count(j, "left") }
  const freed: Amount = { size: j.freed, about: !j.measured }
  const text = [n.removed && `${n.removed} removed`, n.skipped && `${n.skipped} skipped`, n.failed && `${n.failed} failed`, n.left && `${n.left} not reached`].filter(Boolean).join(", ")
  const words = [j.state === "cancelled" && "Cancelled", text && sentence(text), j.error && sentence(j.error).replace(/\.$/, "")].filter(Boolean)
  return {
    title: n.removed ? `Freed ${amount(freed)}` : "Nothing was freed",
    text: words.length ? `${words.join(". ")}.` : "",
    good: j.state === "done" && n.removed === j.items.length,
  }
}

// whysOf are the ones that are still there, with the reason.
export const whysOf = (j: CleanupJob) => j.items.filter((i) => i.state === "skipped" || i.state === "failed" || i.why)

const pollMs = 700
const wait = (ms: number) => new Promise((r) => setTimeout(r, ms))

// followed waits for the end of a job. The daemon goes on with it whether
// anybody looks or not, so a look that fails is tried again for a while.
export async function followed<J extends { ended: string | null }>(id: string, get: () => Promise<J>, pause = () => wait(pollMs)): Promise<J> {
  for (let failed = 0; ; ) {
    try {
      const j = await get()
      if (j.ended) return j
      failed = 0
    } catch (e) {
      if ((e instanceof ApiError && e.status === 404) || ++failed >= 10) throw new Error(`It is not known how it ended. Look at the timeline, and at this page again. (${id})`, { cause: e })
    }
    await pause()
  }
}

// freeNow starts it, and says how it ended wherever the user is by then.
// started gets the job as soon as there is one; when it could not even start,
// that is the answer.
export async function freeNow(at: string, ids: string[], token: string, started: (j: CleanupJob) => void): Promise<unknown> {
  let begun = false
  const r = await runAction(
    async () => {
      const j = await cleanupApi(at).free(ids, token)
      begun = true
      queryCache.set(cleanupKeys(at).job(j.id), j)
      started(j)
      const end = await followed(j.id, () => queryCache.fetch<CleanupJob>(cleanupKeys(at).job(j.id)))
      const said = resultOf(end)
      if (!end.items.some((i) => i.state === "removed") && end.state !== "cancelled") throw new Error(said.text)
      return said
    },
    { success: (said) => ({ title: `${said.title}${onPlace(at)}`, description: said.good ? undefined : said.text }), error: `Nothing was freed${onPlace(at)}`, invalidate: cleanupChanged(at) }
  )
  return r.ok || begun ? undefined : r.error
}
