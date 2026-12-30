// Updates (internal/selfupdate): the update part of /v1/status, the
// upgrade job, and the pure rules the header badge, the upgrade dialog and
// the reload after an update go by.

import { request, type Status, type UpdateInfo, type UpdateJob, type UpdateProgress, type UpdateState } from "@/lib/api"
import { formatUptime } from "@/lib/format"

// The types are api.ts's (UpdateInfo, UpdateJob, UpdateState).
export type { UpdateInfo, UpdateJob, UpdateProgress } from "@/lib/api"
export type UpdateResponse = UpdateState

export const updateKeys = { status: "/v1/status", update: "/v1/update" }

export const updateApi = {
  get: () => request<UpdateResponse>("GET", "/v1/update"),
  check: () => request<UpdateInfo>("POST", "/v1/update/check"),
  upgrade: () => request<UpdateResponse>("POST", "/v1/update/upgrade"),
  cancel: () => request<UpdateResponse>("POST", "/v1/update/cancel"),
}

export const releasesURL = "https://github.com/Phuzle/ferrybox/releases"

// terminalCommand is the upgrade to run in a terminal instead.
export const terminalCommand = "brew upgrade phuzle/tap/ferrybox"

export const brewSteps = [
  'git -C "$(brew --repository phuzle/tap)" pull --ff-only',
  "brew upgrade phuzle/tap/ferrybox",
]

// v puts a "v" before a bare version.
export function v(version: string | undefined): string {
  if (!version) return ""
  return /^\d/.test(version) ? `v${version}` : version
}

// statusUpdate is the update part of a status, if any.
export function statusUpdate(s: Status | undefined): UpdateInfo | undefined {
  return s?.update
}

// The version the page's code came with: the first status the page saw
// (the daemon that served the page answered it).
let loadedVersion_: string | undefined

// versionChanged remembers the first version it is given and reports
// whether a later one differs: the daemon was updated under this page,
// which still runs the old bundle.
export function versionChanged(now: string | undefined): boolean {
  if (!now) return false
  if (loadedVersion_ === undefined) {
    loadedVersion_ = now
    return false
  }
  return now !== loadedVersion_
}

// loadedVersion is the version the page came with, once known.
export function loadedVersion(): string | undefined {
  return loadedVersion_
}

// resetLoadedVersion is for tests.
export function resetLoadedVersion(version?: string) {
  loadedVersion_ = version
}

// pageIdle: nothing would be lost by reloading now. No dialog, sheet or
// menu is open, and no text field has focus.
export function pageIdle(
  doc: Pick<Document, "querySelector" | "activeElement">
): boolean {
  if (doc.querySelector('[role="dialog"], [role="alertdialog"], [role="menu"]'))
    return false
  const a = doc.activeElement as
    (Element & { isContentEditable?: boolean }) | null
  if (
    a &&
    (a.tagName === "INPUT" ||
      a.tagName === "TEXTAREA" ||
      a.tagName === "SELECT" ||
      a.isContentEditable)
  )
    return false
  return true
}

// UpgradePhase is where the upgrade dialog is.
export type UpgradePhase =
  | "ready" // nothing started: the warnings and the Upgrade button
  | "manual" // not a Homebrew install: the download steps
  | "running" // brew runs
  | "failed" // brew failed
  | "cancelled" // stopped before anything was installed
  | "restarting" // a new version is installed; the daemon restarts (when idle)
  | "manual-restart" // installed, but the daemon cannot restart itself
  | "current" // brew ran and installed nothing newer

export function upgradePhase(
  u: UpdateInfo | undefined,
  job: UpdateJob | undefined,
  started: boolean
): UpgradePhase {
  if (!u) return "ready"
  if (job?.running || u.upgrading) return "running"
  if (u.pending_restart) return "restarting"
  if (u.available_version)
    return u.auto_restart ? "restarting" : "manual-restart"
  if (started && job?.cancelled) return "cancelled"
  if (started && job && !job.running)
    return job.error ? "failed" : job.installed ? "restarting" : "current"
  if (u.install_method !== "brew") return "manual"
  return "ready"
}

// badgeShown: the header's "Upgrade available" button.
export function badgeShown(u: UpdateInfo | undefined): boolean {
  return !!u && (u.available || !!u.upgrading)
}

// pendingText is the daemon status footer's line while a restart waits.
export function pendingText(u: UpdateInfo | undefined): string | undefined {
  if (!u) return undefined
  if (u.upgrading) return "Upgrading ferrybox…"
  if (u.pending_restart) {
    const waiting = u.blocked_by?.length
      ? ` (waiting for: ${u.blocked_by.join(", ")})`
      : ""
    return `Update installed, restarting when idle${waiting}`
  }
  if (u.available_version)
    return `${v(u.available_version)} installed: restart ferrybox to use it`
  return undefined
}

// ---- How far a running upgrade is

const MB = 1024 ** 2
const mb = (n: number) => (n / MB).toFixed(1)

// downloadPercent is 0 to 100, or undefined while the size is not known.
export function downloadPercent(p: UpdateProgress | undefined): number | undefined {
  if (p?.step !== "download" || !p.total_bytes) return undefined
  return Math.min(100, Math.floor(((p.done_bytes ?? 0) / p.total_bytes) * 100))
}

// downloadText is "2.4 of 9.2 MB · 41 KB/s", or "Connecting to GitHub"
// before the first byte.
export function downloadText(p: UpdateProgress): string | undefined {
  if (p.connecting) return "Connecting to GitHub"
  if (!p.done_bytes && !p.total_bytes) return undefined
  const done = mb(p.done_bytes ?? 0)
  const size = p.total_bytes ? `${done} of ${mb(p.total_bytes)} MB` : `${done} MB so far`
  const rate = p.bytes_per_second
  if (!rate) return size
  return `${size} · ${rate >= MB ? `${mb(rate)} MB/s` : `${Math.max(1, Math.round(rate / 1024))} KB/s`}`
}

// secondsLeft is a guess from the speed of the last seconds.
export function secondsLeft(p: UpdateProgress): number | undefined {
  if (!p.total_bytes || !p.bytes_per_second) return undefined
  return Math.ceil((p.total_bytes - (p.done_bytes ?? 0)) / p.bytes_per_second)
}

export function leftText(p: UpdateProgress): string | undefined {
  const s = secondsLeft(p)
  if (s === undefined) return undefined
  return s < 60 ? "less than a minute left" : `about ${formatUptime(s + 59)} left`
}

// Connection is how the download goes: "stalled" when nothing has arrived
// for 20 s, "slow" when more than 3 minutes are left.
export type Connection = "ok" | "slow" | "stalled"

export function connection(p: UpdateProgress | undefined): Connection {
  if (p?.step !== "download") return "ok"
  if ((p.idle_seconds ?? 0) >= 20) return "stalled"
  return (secondsLeft(p) ?? 0) > 180 ? "slow" : "ok"
}
