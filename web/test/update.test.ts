// Updates: the reload after the daemon was updated, and the upgrade
// dialog's phases.

import { beforeEach, describe, expect, test } from "bun:test"

import { invalidationsFor } from "@/lib/query-events"
import {
  badgeShown,
  connection,
  downloadPercent,
  downloadText,
  leftText,
  loadedVersion,
  pageIdle,
  pendingText,
  resetLoadedVersion,
  upgradePhase,
  v,
  versionChanged,
  type UpdateInfo,
  type UpdateJob,
  type UpdateProgress,
} from "@/lib/update"

const base: UpdateInfo = { current: "0.1.0", available: false, install_method: "brew", auto_restart: true }

describe("versionChanged", () => {
  beforeEach(() => resetLoadedVersion())

  test("remembers the first version and flags another one", () => {
    expect(versionChanged(undefined)).toBe(false)
    expect(loadedVersion()).toBeUndefined()
    expect(versionChanged("0.1.0")).toBe(false)
    expect(loadedVersion()).toBe("0.1.0")
    expect(versionChanged("0.1.0")).toBe(false)
    expect(versionChanged("0.2.0")).toBe(true)
    // Still against the version the page came with.
    expect(versionChanged("0.2.0")).toBe(true)
    expect(versionChanged("0.1.0")).toBe(false)
  })
})

describe("pageIdle", () => {
  const doc = (open: string | null, active: { tagName: string; isContentEditable?: boolean } | null) =>
    ({
      querySelector: (sel: string) => (open && sel.includes(open) ? ({} as Element) : null),
      activeElement: active as Element | null,
    }) as Pick<Document, "querySelector" | "activeElement">

  test("idle with nothing open", () => {
    expect(pageIdle(doc(null, { tagName: "BODY" }))).toBe(true)
    expect(pageIdle(doc(null, null))).toBe(true)
  })
  test("not idle with a dialog or menu open", () => {
    expect(pageIdle(doc('[role="dialog"]', null))).toBe(false)
    expect(pageIdle(doc('[role="menu"]', null))).toBe(false)
  })
  test("not idle while typing", () => {
    expect(pageIdle(doc(null, { tagName: "INPUT" }))).toBe(false)
    expect(pageIdle(doc(null, { tagName: "TEXTAREA" }))).toBe(false)
    expect(pageIdle(doc(null, { tagName: "DIV", isContentEditable: true }))).toBe(false)
  })
})

describe("upgradePhase", () => {
  const job = (j: Partial<UpdateJob>): UpdateJob => ({ running: false, log: "", started: "2026-12-20T10:00:00Z", ...j })

  test("ready, manual and up to date", () => {
    expect(upgradePhase(undefined, undefined, false)).toBe("ready")
    expect(upgradePhase({ ...base, available: true, latest: "v0.2.0" }, undefined, false)).toBe("ready")
    expect(upgradePhase({ ...base, install_method: "other", available: true }, undefined, false)).toBe("manual")
  })
  test("running, failed, restarting, current", () => {
    expect(upgradePhase({ ...base, upgrading: true }, job({ running: true }), true)).toBe("running")
    expect(upgradePhase(base, job({ error: "brew upgrade: exit status 1" }), true)).toBe("failed")
    expect(upgradePhase({ ...base, pending_restart: true, available_version: "0.2.0" }, job({}), true)).toBe("restarting")
    expect(upgradePhase(base, job({ installed: "0.2.0" }), true)).toBe("restarting")
    expect(upgradePhase(base, job({}), true)).toBe("current")
    // An old job from before the dialog opened does not count.
    expect(upgradePhase({ ...base, available: true }, job({ error: "old" }), false)).toBe("ready")
  })
  test("installed but the daemon cannot restart itself", () => {
    expect(upgradePhase({ ...base, auto_restart: false, available_version: "0.2.0" }, undefined, false)).toBe("manual-restart")
  })
})

describe("badge and footer", () => {
  test("badgeShown", () => {
    expect(badgeShown(undefined)).toBe(false)
    expect(badgeShown(base)).toBe(false)
    expect(badgeShown({ ...base, available: true })).toBe(true)
    expect(badgeShown({ ...base, upgrading: true })).toBe(true)
  })
  test("pendingText", () => {
    expect(pendingText(base)).toBeUndefined()
    expect(pendingText({ ...base, pending_restart: true, blocked_by: ["AWS sign-in for lyzr"] })).toBe(
      "Update installed, restarting when idle (waiting for: AWS sign-in for lyzr)"
    )
    expect(pendingText({ ...base, pending_restart: true })).toBe("Update installed, restarting when idle")
    expect(pendingText({ ...base, available_version: "0.2.0", auto_restart: false })).toBe(
      "v0.2.0 installed: restart ferrybox to use it"
    )
  })
  test("v", () => {
    expect(v("0.2.0")).toBe("v0.2.0")
    expect(v("v0.2.0")).toBe("v0.2.0")
    expect(v("dev")).toBe("dev")
    expect(v(undefined)).toBe("")
  })
  test("an update event refreshes the status", () => {
    expect(invalidationsFor("ferrybox.update")).toEqual(["/v1/status", "/v1/update"])
  })
})

describe("how far the download is", () => {
  const p = (more: Partial<UpdateProgress> = {}): UpdateProgress => ({
    step: "download",
    since: "2026-12-26T20:00:00Z",
    done_bytes: 2.5 * 1024 ** 2,
    total_bytes: 10 * 1024 ** 2,
    bytes_per_second: 256 * 1024,
    ...more,
  })

  test("in percent, bytes, speed and time", () => {
    expect(downloadPercent(p())).toBe(25)
    expect(downloadText(p())).toBe("2.5 of 10.0 MB · 256 KB/s")
    expect(leftText(p())).toBe("less than a minute left")
    expect(leftText(p({ bytes_per_second: 8 * 1024 }))).toBe("about 16 min left")
  })
  test("never a percent it does not know", () => {
    expect(downloadPercent(undefined)).toBeUndefined()
    expect(downloadPercent(p({ step: "install" }))).toBeUndefined()
    expect(downloadPercent(p({ total_bytes: undefined }))).toBeUndefined()
    expect(downloadText(p({ total_bytes: undefined }))).toBe("2.5 MB so far · 256 KB/s")
    expect(leftText(p({ bytes_per_second: undefined }))).toBeUndefined()
  })
  test("before the first byte, never a bare 0 of the size", () => {
    expect(downloadText(p({ done_bytes: 0, bytes_per_second: undefined, connecting: true }))).toBe("Connecting to GitHub")
  })
  test("slow and stalled", () => {
    expect(connection(p())).toBe("ok")
    expect(connection(p({ bytes_per_second: 8 * 1024 }))).toBe("slow")
    expect(connection(p({ bytes_per_second: undefined, idle_seconds: 25 }))).toBe("stalled")
    expect(connection(p({ step: "formula", idle_seconds: 90 }))).toBe("ok")
  })
  test("a cancelled upgrade is not a failed one", () => {
    const job: UpdateJob = { running: false, cancelled: true, log: "", started: "2026-12-26T20:00:00Z" }
    expect(upgradePhase({ ...base, available: true }, job, true)).toBe("cancelled")
    expect(upgradePhase({ ...base, available: true }, job, false)).toBe("ready")
  })
})
