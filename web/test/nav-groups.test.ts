import { expect, test } from "bun:test"

import { sections } from "@/lib/nav"
import { closedGroups, shownPages, toggleGroup } from "@/lib/nav-groups"

function memory(first?: string) {
  let v: string | null = first ?? null
  return { getItem: () => v, setItem: (_: string, x: string) => void (v = x) }
}

test("a group closes, stays closed, and opens again", () => {
  const store = memory()
  expect(closedGroups(store)).toEqual([])
  expect(toggleGroup([], "Sync", store)).toEqual(["Sync"])
  expect(closedGroups(store)).toEqual(["Sync"])
  expect(toggleGroup(["Sync"], "Sync", store)).toEqual([])
  expect(closedGroups(store)).toEqual([])
})

test("what is stored and cannot be read leaves all open", () => {
  for (const bad of ["{", "null", '{"a":1}', "3"]) expect(closedGroups(memory(bad))).toEqual([])
  expect(closedGroups(memory('["AWS",4]'))).toEqual(["AWS"])
})

test("a closed group shows the page you are on, and nothing else", () => {
  const { pages } = sections.find((s) => s.label === "AWS")!
  expect(shownPages(pages, true, "/")).toEqual(pages)
  expect(shownPages(pages, false, "/")).toEqual([])
  expect(shownPages(pages, false, pages[1].path)).toEqual([pages[1]])
})
