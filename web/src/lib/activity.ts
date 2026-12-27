// What the daemon is doing in the background (internal/activity): AWS
// sign-ins, tunnels and forwards, login checks, AWS profile checks. The
// header's Activity button and the /activity page read GET /v1/activity;
// this file has the types, the API calls and the pure helpers (grouping,
// labels, elapsed time) that bun test drives.

import { ActivityIcon, ArchiveIcon, ArchiveRestoreIcon, BoxIcon, BrushCleaningIcon, CableIcon, ChartLineIcon, CircleArrowUpIcon, CloudIcon, ContainerIcon, FlaskConicalIcon, FolderUpIcon, KeyRoundIcon, LayersIcon, LogInIcon, type LucideIcon, PlugZapIcon, ServerCogIcon, ShieldCheckIcon } from "lucide-react"

import { request } from "@/lib/api"
import { atPlace, placeOf } from "@/lib/docker-place"
import { buildPath } from "@/lib/paths"
import type { KeyMatch } from "@/lib/query"
import { activityRunPath } from "@/lib/pulls"
import type { Tone } from "@/lib/tone"
import { visibleText } from "@/lib/untrusted"

// The states of a job: running, waiting (for the user: the browser, a
// prompt, a sign-in), retrying (by itself), up (long-lived and fine: a
// connected tunnel); failed, done and stopped have ended.
export type ActivityState = "running" | "waiting" | "retrying" | "up" | "failed" | "done" | "stopped"

export type ActivityAction = "cancel" | "stop" | "retry" | "dismiss"

export type ActivityKind = "sso-login" | "forward" | "host-check" | "aws-check" | "drop" | "upgrade" | "sync-restore" | "sync-verify" | "sync-pull" | "sync-test" | "key-rotation" | "server-setup" | "docker-run" | "docker-compose" | "docker-cleanup" | "docker-colima" | "monitor"

// An activity.Item.
export type ActivityItem = {
  id: string
  kind: ActivityKind | string
  // ref is the subject in its own part of ferrybox: the SSO session, the
  // forward's id, the host, the profile.
  ref: string
  title: string
  detail?: string
  state: ActivityState
  started: string
  updated: string
  link?: string
  actions: ActivityAction[]
}

export type ActivityList = { items: ActivityItem[]; running: number }

export const activityKeys = {
  list: "/v1/activity",
}

export const activityApi = {
  act: (id: string, action: ActivityAction) =>
    request<ActivityList>("POST", `/v1/activity/${encodeURIComponent(id)}/${action}`),
}

// itemText is an item's title or detail as the list shows it: a restore's
// may name a file out of a backup, which is untrusted (lib/untrusted).
export function itemText(item: Pick<ActivityItem, "kind">, text: string): string {
  return item.kind.startsWith("sync-") ? visibleText(text) : text
}

// itemLink is the item's own page: the daemon's link, or a pulled backup's
// run, which comes without one, or the setup page of a server setup's host.
export const itemLink = (item: Pick<ActivityItem, "id" | "link"> & Partial<Pick<ActivityItem, "kind" | "ref">>): string | undefined =>
  item.link || activityRunPath(item.id) || (item.kind === "server-setup" && item.ref ? buildPath("/ssh/hosts/:name/setup", { name: item.ref }) : undefined)

export const activityPath = "/activity"

const busyStates: ActivityState[] = ["running", "waiting", "retrying"]
const finishedStates: ActivityState[] = ["failed", "done", "stopped"]

// busy: work in flight (the count and the spinner). A tunnel that is up is
// not busy.
export const isBusy = (s: ActivityState) => busyStates.includes(s)
export const isFinished = (s: ActivityState) => finishedStates.includes(s)

const rank: Record<ActivityState, number> = { waiting: 0, running: 1, retrying: 2, up: 3, failed: 4, done: 4, stopped: 4 }

// sortActivity is the order the daemon sends (activity.Sort): what waits
// for you first, then work in flight, retries and what is up, each newest
// started first; then what ended, newest first.
export function sortActivity(items: ActivityItem[]): ActivityItem[] {
  const t = (s: string) => new Date(s).getTime() || 0
  return [...items].sort((a, b) => {
    const r = (rank[a.state] ?? 4) - (rank[b.state] ?? 4)
    if (r !== 0) return r
    const d = isFinished(a.state) ? t(b.updated) - t(a.updated) : t(b.started) - t(a.started)
    if (d !== 0) return d
    return a.id < b.id ? -1 : a.id > b.id ? 1 : 0
  })
}

// groupActivity splits the list into what runs now and what ended
// recently, each sorted.
export function groupActivity(items: ActivityItem[]): { running: ActivityItem[]; recent: ActivityItem[] } {
  const sorted = sortActivity(items)
  return { running: sorted.filter((i) => !isFinished(i.state)), recent: sorted.filter((i) => isFinished(i.state)) }
}

// busyCount is how many jobs are in flight (the badge on the button).
export function busyCount(list: ActivityList | undefined): number {
  if (!list) return 0
  return list.items.filter((i) => isBusy(i.state)).length
}

// elapsed is a short duration: "40 s", "12 min", "1 h 5 min", "2 d".
export function elapsed(ms: number): string {
  const s = Math.max(0, Math.floor(ms / 1000))
  if (s < 60) return `${s} s`
  const m = Math.floor(s / 60)
  if (m < 60) return `${m} min`
  const h = Math.floor(m / 60)
  if (h < 48) return m % 60 ? `${h} h ${m % 60} min` : `${h} h`
  return `${Math.floor(h / 24)} d`
}

// itemTime is when, in words: how long a live job has run ("for 2 min"),
// or how long ago a finished one ended ("3 min ago").
export function itemTime(item: Pick<ActivityItem, "state" | "started" | "updated">, now: number): string {
  if (isFinished(item.state)) {
    const ago = now - new Date(item.updated).getTime()
    return ago < 5_000 ? "just now" : `${elapsed(ago)} ago`
  }
  return `for ${elapsed(now - new Date(item.started).getTime())}`
}

export const stateLabel: Record<ActivityState, string> = {
  running: "Running",
  waiting: "Waiting for you",
  retrying: "Retrying",
  up: "Up",
  failed: "Failed",
  done: "Done",
  stopped: "Stopped",
}

// stateTone is what a state's colour means (convention 12).
export function stateTone(s: ActivityState): Tone {
  switch (s) {
    case "waiting":
    case "retrying":
      return "warn"
    case "up":
    case "done":
    case "running":
      return "ok"
    case "failed":
      return "bad"
  }
  return "idle"
}

// words is a kind as words: "kubectl-forward" is "kubectl forward".
const words = (kind: string) => kind.replace(/[-_.]+/g, " ").trim()

// kindInfo is how a job's kind is shown: an icon and a label (its tooltip
// and screen-reader name). Kinds this dashboard does not know yet keep a
// meaningful one where the name says enough: anything ending in
// "forward" (a kubectl forward) is a forward, anything kubectl or k8s a
// cluster job; the rest get the generic icon and their name as words.
export function kindInfo(kind: string): { label: string; icon: LucideIcon } {
  switch (kind) {
    case "sso-login":
      return { label: "AWS sign-in", icon: LogInIcon }
    case "forward":
      return { label: "Forward", icon: CableIcon }
    case "host-check":
      return { label: "Login check", icon: PlugZapIcon }
    case "aws-check":
      return { label: "AWS profile check", icon: CloudIcon }
    case "drop":
      return { label: "File drop", icon: FolderUpIcon }
    case "key-rotation":
      return { label: "Key rotation", icon: KeyRoundIcon }
    case "server-setup":
      return { label: "Server setup", icon: ServerCogIcon }
    case "upgrade":
      return { label: "ferrybox upgrade", icon: CircleArrowUpIcon }
    case "sync-restore":
      return { label: "Restore", icon: ArchiveRestoreIcon }
    case "sync-verify":
      return { label: "Backup check", icon: ShieldCheckIcon }
    case "sync-pull":
      return { label: "Backup", icon: ArchiveIcon }
    case "sync-test":
      return { label: "Test restore", icon: FlaskConicalIcon }
    case "docker-run":
      return { label: "New container", icon: ContainerIcon }
    case "monitor":
      return { label: "Monitoring", icon: ChartLineIcon }
    case "docker-compose":
      return { label: "Compose project", icon: LayersIcon }
    case "docker-cleanup":
      return { label: "Docker cleanup", icon: BrushCleaningIcon }
    case "docker-colima":
      return { label: "Colima", icon: BoxIcon }
  }
  const w = words(kind)
  if (/forward$/i.test(w)) return { label: w.charAt(0).toUpperCase() + w.slice(1), icon: CableIcon }
  if (/\b(kubectl|kube|k8s|eks|cluster)\b/i.test(w)) return { label: w.charAt(0).toUpperCase() + w.slice(1), icon: ContainerIcon }
  return { label: w ? w.charAt(0).toUpperCase() + w.slice(1) : "Background job", icon: ActivityIcon }
}

export const actionLabel: Record<ActivityAction, string> = {
  cancel: "Cancel",
  stop: "Stop",
  retry: "Retry",
  dismiss: "Dismiss",
}

// actionToast is the success toast of action on item.
export function actionToast(item: ActivityItem, action: ActivityAction): string {
  const title = itemText(item, item.title)
  switch (action) {
    case "cancel":
      return `Cancelled: ${title}`
    case "stop":
      return `Stopped: ${title}`
    case "retry":
      return `Trying again: ${title}`
  }
  return `Dismissed: ${title}`
}

// invalidationsFor is what an action on item makes stale: the list, and
// the keys of the item's own part of the dashboard.
export function activityInvalidations(item: Pick<ActivityItem, "kind"> & Partial<Pick<ActivityItem, "link">>): KeyMatch {
  const keys = [activityKeys.list]
  // Docker is that of one place, which its link says.
  const docker = (...paths: string[]) => keys.push(...paths.map((p) => atPlace(placeOf(item.link ?? ""), `/v1/docker/${p}`)))
  switch (item.kind) {
    case "sso-login":
      keys.push("/v1/aws", "/v1/forwards")
      break
    case "forward":
      keys.push("/v1/forwards")
      break
    case "host-check":
      keys.push("/v1/hosts")
      break
    case "aws-check":
      keys.push("/v1/aws")
      break
    case "upgrade":
      keys.push("/v1/status", "/v1/update")
      break
    case "key-rotation":
      keys.push("/v1/key-rotations", "/v1/keys", "/v1/hosts")
      break
    case "server-setup":
      keys.push("/v1/setup-runs", "/v1/hosts")
      break
    case "monitor":
      keys.push("/v1/monitor", "/v1/alerts", "/v1/hosts")
      break
    case "docker-run":
      docker("containers")
      break
    case "docker-compose":
      docker("compose", "containers")
      break
    case "docker-cleanup":
      docker("cleanup", "containers")
      break
    case "docker-colima":
      keys.push("/v1/docker", "/v1/docker/colima", "/v1/docker/containers")
      break
    case "sync-restore":
    case "sync-verify":
      keys.push("/v1/sync/tasks")
      break
    case "sync-test":
      keys.push("/v1/sync/tests", "/v1/sync/test-schedules")
      break
    case "sync-pull":
      keys.push("/v1/sync/runs", "/v1/sync/pulls", "/v1/sync/schedules")
      break
    default:
      // A forward of a kind the dashboard does not know yet (kubectl).
      if (/forward$/.test(item.kind)) keys.push("/v1/forwards")
  }
  return keys
}

// openSignIn says whether item is an SSO sign-in the sign-in dialog can
// follow (it waits on the browser, or is only starting).
export function canOpenSignIn(item: Pick<ActivityItem, "kind" | "state">): boolean {
  return item.kind === "sso-login" && (item.state === "waiting" || item.state === "running")
}

// pollMs is how often the list is asked for: often while the panel or
// page shows it or anything is in flight, else now and then.
export function activityPollMs(open: boolean, busy: number): number {
  return open || busy > 0 ? 2_000 : 15_000
}
