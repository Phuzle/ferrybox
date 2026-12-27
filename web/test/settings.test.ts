// Settings' tabs: their pages and redirect, which tab (and sidebar item)
// is current, the breadcrumbs and title, the command box's names, and the
// update check's toast.

import { describe, expect, test } from "bun:test"

import { crumbsFor } from "@/components/page-breadcrumbs"
import type { NotifyPref, UpdateInfo } from "@/lib/api"
import { rankCommands, type CommandItem } from "@/lib/commands"
import { areaOf, currentPage } from "@/lib/areas"
import { allPages, isActivePath, pageKeywords, pageTitle, redirectFor, routeFor, settingsPage, settingsTabs } from "@/lib/nav"
import { customPrefs, defaultModes } from "@/pages/settings"
import { checkMessage } from "@/pages/settings-updates"

describe("settings tabs", () => {
  test("/settings redirects to its first tab, General", () => {
    expect(settingsTabs[0].path).toBe("/settings/general")
    expect(redirectFor("/settings")).toBe("/settings/general")
    expect(redirectFor("/settings/")).toBe("/settings/general")
    expect(redirectFor("/settings/notifications")).toBeUndefined()
    expect(redirectFor("/")).toBeUndefined()
    expect(redirectFor("/keys")).toBeUndefined()
  })

  test("every tab is a page under Settings", () => {
    expect(settingsTabs.map((t) => t.path)).toEqual([
      "/settings/general",
      "/settings/notifications",
      "/settings/updates",
      "/settings/shortcuts",
      "/settings/about",
    ])
    expect(routeFor("/settings/help")).toBeUndefined()
    for (const t of settingsTabs) {
      const r = routeFor(t.path)
      expect(r?.page.path).toBe(t.path)
      expect(r?.page.parent).toBe(settingsPage.path)
    }
    expect(routeFor("/settings/nope")).toBeUndefined()
  })

  test("About moved into Settings: its old address goes there, and it is found by its words", () => {
    expect(redirectFor("/about")).toBe("/settings/about")
    expect(redirectFor("/alerts")).toBe("/alerts/now")
    expect(redirectFor("/settings", "?x=1")).toBe("/settings/general?x=1")
    // Docker's alerts had pages of their own.
    expect(redirectFor("/docker/alerts", "?at=web")).toBe("/alerts/now")
    expect(redirectFor("/docker/alerts/12")).toBe("/alerts/docker%3A%3A12")
    expect(redirectFor("/docker/alerts/12", "?at=web")).toBe("/alerts/docker%3Aweb%3A12")
    expect(redirectFor("/about/")).toBe("/settings/about")
    expect(pageTitle(routeFor("/settings/about"))).toBe("About · Settings")
    expect(allPages.filter((p) => p.title === "About")).toHaveLength(1)
    const pages = allPages.map((p): CommandItem => ({ id: p.path, group: "Pages", label: p.parent ? `Settings: ${p.title}` : p.title, keywords: pageKeywords(p) }))
    for (const words of ["about", "help", "report a problem"]) {
      expect(rankCommands(pages, words)[0].items[0].id).toBe("/settings/about")
    }
    expect(rankCommands(pages, "keyboard shortcuts")[0].items[0].id).toBe("/settings/shortcuts")
    expect(rankCommands(pages, "refresh")).toEqual([])
  })

  test("isActivePath: the same page or one under it", () => {
    expect(isActivePath("/settings/updates", "/settings/updates")).toBeTrue()
    expect(isActivePath("/settings/updates", "/settings/updates/")).toBeTrue()
    expect(isActivePath("/settings/updates/", "/settings/updates")).toBeTrue()
    expect(isActivePath("/settings", "/settings/updates")).toBeTrue()
    expect(isActivePath("/settings/updates", "/settings/general")).toBeFalse()
    expect(isActivePath("/settings/updates", "/settings")).toBeFalse()
    // A prefix of the name is not a page under it.
    expect(isActivePath("/settings/update", "/settings/updates")).toBeFalse()
    expect(isActivePath("/keys", "/keys/k1")).toBeTrue()
    // Home is only current on Home.
    expect(isActivePath("/", "/")).toBeTrue()
    expect(isActivePath("/", "/keys")).toBeFalse()
  })

  test("the sidebar marks Settings on every tab", () => {
    for (const t of settingsTabs) {
      expect(areaOf(t.path)?.id).toBe("settings")
      expect(currentPage(areaOf(t.path)!, t.path)).toBe(t.path)
    }
  })

  test("breadcrumbs go Settings > tab, and the title tab · Settings", () => {
    expect(crumbsFor(routeFor("/settings/notifications"))).toEqual([
      { label: "Settings", href: "/settings" },
      { label: "Notifications" },
    ])
    expect(pageTitle(routeFor("/settings/notifications"))).toBe("Notifications · Settings")
    expect(pageTitle(routeFor("/ssh/hosts"))).toBe("Hosts")
    expect(pageTitle(routeFor("/ssh/hosts/web"))).toBe("web · Hosts")
    expect(pageTitle(routeFor("/"))).toBe("")
  })

  test("the update check's toast", () => {
    const u: UpdateInfo = { current: "0.1.0", available: false, install_method: "brew" }
    expect(checkMessage(u)).toBe("ferrybox is up to date")
    expect(checkMessage({ ...u, latest: "0.1.0" })).toBe("ferrybox is up to date")
    expect(checkMessage({ ...u, latest: "0.2.0", available: true })).toBe("v0.2.0 is available")
  })

  test("notification prefs: which are custom, and the reset to defaults", () => {
    const prefs: NotifyPref[] = [
      { kind: "host.down", mode: "alert", default: "alert" },
      { kind: "host.up", mode: "off", default: "in-app" },
      { kind: "key.installed", mode: "alert", default: "in-app" },
    ]
    expect(customPrefs(prefs).map((p) => p.kind)).toEqual(["host.up", "key.installed"])
    expect(defaultModes(prefs)).toEqual({ "host.up": "in-app", "key.installed": "in-app" })
    expect(defaultModes([prefs[0]])).toEqual({})
  })
})
