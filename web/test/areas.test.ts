// The side panel's areas: every page is in one, an icon goes back to where
// one was, and which page is marked.

import { describe, expect, test } from "bun:test"

import { areaBadge, areaOf, areaPath, areas, currentPage, hasPanel, pagesOf, rememberPage, type Area } from "@/lib/areas"
import { alertTabs, allPages, detailRoutes, homePage, sections, settingsTabs, timelinePage } from "@/lib/nav"
import { buildPath } from "@/lib/paths"

const area = (id: string) => areas.find((a) => a.id === id)!

function memory(first?: string) {
  let v: string | null = first ?? null
  return { getItem: () => v, setItem: (_: string, x: string) => void (v = x) }
}

describe("areas", () => {
  test("each page of a section, Home, Timeline and the tabs of Alerts and Settings are in the panel once", () => {
    const listed = areas.flatMap(pagesOf).map((p) => p.path)
    const all = [homePage, timelinePage, ...alertTabs, ...sections.flatMap((s) => s.pages), ...settingsTabs].map((p) => p.path)
    expect(listed.toSorted()).toEqual(all.toSorted())
  })

  test("every address is in an area, but Activity", () => {
    const paths = [...allPages.map((p) => p.path), ...detailRoutes.map((d) => buildPath(d.pattern, Object.fromEntries([...d.pattern.matchAll(/:(\w+)/g)].map((m) => [m[1], "x"]))))]
    expect(paths.filter((p) => !areaOf(p))).toEqual(["/activity"])
    expect(areaOf("/nothing/here")).toBeUndefined()
  })

  test("the page one is in is marked", () => {
    const at = (path: string) => {
      const a = areaOf(path)!
      return [a.id, currentPage(a, path)]
    }
    expect(at("/")).toEqual(["home", "/"])
    expect(at("/ssh/hosts/web/setup")).toEqual(["ssh", "/ssh/hosts"])
    expect(at("/tunnels/t1")).toEqual(["ssh", "/tunnels"])
    expect(at("/alerts/docker:web:4")).toEqual(["alerts", "/alerts/now"])
    expect(at("/alerts/rules")).toEqual(["alerts", "/alerts/rules"])
    expect(at("/sync/new")).toEqual(["sync", "/sync/apps"])
    expect(at("/aws/contexts")).toEqual(["aws", "/aws/clusters"])
    expect(at("/settings/about")).toEqual(["settings", "/settings/about"])
    // Apps: the longest path that fits wins.
    expect(at("/apps")).toEqual(["apps", "/apps"])
    expect(at("/apps/domains")).toEqual(["apps", "/apps/domains"])
    expect(at("/apps/hosts")).toEqual(["apps", "/apps/hosts"])
    expect(at("/apps/code")).toEqual(["apps", "/apps/code"])
    expect(at("/apps/hosts/x")).toEqual(["apps", "/apps/hosts"])
    expect(at("/apps/shop")).toEqual(["apps", "/apps"])
    expect(at("/apps/new")).toEqual(["apps", "/apps"])
    // Not in the panel: its area shows, and nothing is marked.
    expect(at("/aws/history")).toEqual(["aws", undefined])
  })

  test("an area with one page has no panel", () => {
    const panel: (a: Area) => boolean = hasPanel
    expect(areas.filter((a) => !panel(a)).map((a) => a.id)).toEqual(["home", "keys", "timeline"])
    expect(hasPanel(undefined)).toBeFalse()
  })
})

describe("where an icon goes", () => {
  test("to the page one was on last, for each area", () => {
    const store = memory()
    expect(areaPath(area("sync"), store)).toBe("/sync/apps")
    rememberPage("/sync/runs/r1", store)
    rememberPage("/docker/rules", store)
    expect(areaPath(area("sync"), store)).toBe("/sync/runs")
    expect(areaPath(area("docker"), store)).toBe("/docker/rules")
    // Pages of no area, and those the panel does not list, change nothing.
    rememberPage("/activity", store)
    rememberPage("/aws/history", store)
    expect(areaPath(area("aws"), store)).toBe("/aws/sso")
  })

  test("a page that has a new address since then is still the last one", () => {
    expect(areaPath(area("aws"), memory('{"aws":"/aws/sessions"}'))).toBe("/aws/profiles")
  })

  test("only to a page the area has, whatever is stored", () => {
    for (const bad of ["{", "null", "3", '{"sync":"https://example.com"}', '{"sync":"/keys"}', '{"sync":4}']) expect(areaPath(area("sync"), memory(bad))).toBe("/sync/apps")
  })
})

test("an icon counts what needs a look, not the hosts", () => {
  const badges = { "/": 3, "/ssh/hosts": 10 }
  expect(areaBadge(area("home"), badges)).toBe(3)
  expect(areaBadge(area("ssh"), badges)).toBeUndefined()
  expect(areaBadge(area("keys"), badges)).toBeUndefined()
})
