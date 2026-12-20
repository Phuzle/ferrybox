// Deleting an SSO session and reverting a change: the rules the dialogs
// follow, and the history page's paths.

import { describe, expect, test } from "bun:test"

import {
  actionLabel,
  canDelete,
  canRevert,
  deleteNeedsName,
  fieldText,
  groupChanges,
  historyPath,
  previewOf409,
  revertPath,
  sectionLabel,
  type SSODeletePreview,
} from "@/lib/aws-history"
import { pageFor, routeFor } from "@/lib/nav"

const preview = (over: Partial<SSODeletePreview> = {}): SSODeletePreview => ({
  session: "corp",
  owner: "ferrybox",
  blocked: [],
  effects: [],
  profiles: [],
  forwards: [],
  signed_in: false,
  confirm_name: false,
  confirm: "t",
  ...over,
})

const tunnel = (enabled: boolean) => ({ id: 1, title: "db", profile: "dev", state: enabled ? "connected" : "off", enabled })

describe("delete an SSO session", () => {
  test("the name is typed only when tunnels run or it is signed in", () => {
    expect(deleteNeedsName(preview())).toBe(false)
    expect(deleteNeedsName(preview({ forwards: [tunnel(false)] }))).toBe(false)
    expect(deleteNeedsName(preview({ forwards: [tunnel(true)] }))).toBe(true)
    expect(deleteNeedsName(preview({ signed_in: true }))).toBe(true)
  })

  test("Delete is enabled when nothing blocks it and the name is typed when asked", () => {
    expect(canDelete(preview(), "")).toBe(true)
    const warn = preview({ signed_in: true })
    expect(canDelete(warn, "")).toBe(false)
    expect(canDelete(warn, "cor")).toBe(false)
    expect(canDelete(warn, " corp ")).toBe(true)
    const blocked = preview({ blocked: [{ code: "sign_in_running", message: "running", action: "cancel_sign_in" }] })
    expect(canDelete(blocked, "corp")).toBe(false)
  })

  test("a 409 carries a fresh preview", () => {
    expect(previewOf409<SSODeletePreview>({ error: "x", preview: preview({ confirm: "new" }) })?.confirm).toBe("new")
    expect(previewOf409({ error: "x" })).toBeUndefined()
    expect(previewOf409(undefined)).toBeUndefined()
  })
})

describe("revert a change", () => {
  test("conflicts need acknowledging; a missing backup cannot be reverted", () => {
    expect(canRevert({ conflicts: [] }, false)).toBe(true)
    const later = { conflicts: [{ kind: "outside" as const, message: "edited" }] }
    expect(canRevert(later, false)).toBe(false)
    expect(canRevert(later, true)).toBe(true)
    expect(canRevert({ unavailable: "gone", conflicts: [] }, true)).toBe(false)
  })

  test("changes are grouped and labelled", () => {
    const g = groupChanges([
      { kind: "sso-session", name: "corp", change: "added" },
      { kind: "profile", name: "dev", change: "added" },
      { kind: "profile", name: "x", change: "removed" },
      { kind: "plugins", name: "plugins", change: "changed", fields: [{ key: "a", from: "1", to: "2" }] },
    ])
    expect(g.restored.map(sectionLabel)).toEqual(["SSO session corp", "profile dev"])
    expect(g.removed.map(sectionLabel)).toEqual(["profile x"])
    expect(g.changed.map(sectionLabel)).toEqual(["[plugins]"])
    expect(sectionLabel({ kind: "services", name: "local" })).toBe("[services local]")
    expect(fieldText({ key: "region", from: "a", to: "b" })).toBe("region: a → b")
    expect(fieldText({ key: "region", to: "b" })).toBe("region: set to b")
    expect(fieldText({ key: "region", from: "a" })).toBe("region: removed (was a)")
    expect(actionLabel("sso.delete")).toBe("Deleted SSO session")
    expect(actionLabel("other")).toBe("other")
  })

  test("the history page and the toast's Undo link", () => {
    expect(historyPath).toBe("/aws/history")
    expect(revertPath("20261220T101010Z-2")).toBe("/aws/history?revert=20261220T101010Z-2")
    expect(pageFor("/aws/history")?.title).toBe("Config history")
    expect(routeFor("/aws/history")?.page.section).toBe("AWS")
  })
})
