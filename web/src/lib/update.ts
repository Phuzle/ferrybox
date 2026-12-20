// Updates (internal/selfupdate): the update part of /v1/status, the
// upgrade job, and the pure rules the header badge, the upgrade dialog and
// the reload after an update go by.

import { request, type Status } from "@/lib/api"

// UpdateInfo is api.Update: /v1/status's update, POST /v1/update/check's
// answer. Absent on a development build.
export type UpdateInfo = {
  current: string
  latest?: string
  available: boolean
  install_method: "brew" | "other"
  notes_url?: string
  checked_at?: string
  error?: string
  pending_restart?: boolean
  blocked_by?: string[]
  /** A newer version installed on disk that the daemon does not run yet. */
  available_version?: string
  /** The daemon runs as its service and restarts itself into a new version. */
  auto_restart?: boolean
  restart_error?: string
  upgrading?: boolean
}

// UpdateJob is the running or last brew upgrade.
export type UpdateJob = {
  running: boolean
  log: string
  error?: string
  started: string
  ended?: string
  installed?: string
}

export type UpdateResponse = { update: UpdateInfo; job?: UpdateJob }

export const updateKeys = { status: "/v1/status", update: "/v1/update" }

export const updateApi = {
  get: () => request<UpdateResponse>("GET", "/v1/update"),
  check: () => request<UpdateInfo>("POST", "/v1/update/check"),
  upgrade: () => request<UpdateResponse>("POST", "/v1/update/upgrade"),
}

export const releasesURL = "https://github.com/Phuzle/ferrybox/releases"

export const brewSteps = [
  "brew update --quiet",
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
