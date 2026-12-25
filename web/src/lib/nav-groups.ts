// Which groups of the side panel are closed, kept in this browser.

import type { Page } from "@/lib/nav"

const item = "ferrybox-nav-closed"

export function closedGroups(store?: Pick<Storage, "getItem">): string[] {
  try {
    const v: unknown = JSON.parse((store ?? localStorage).getItem(item) ?? "[]")
    return Array.isArray(v) ? v.filter((x) => typeof x === "string") : []
  } catch {
    return [] // storage off, or not ours: all are open
  }
}

// toggleGroup opens or closes one, and gives back which are closed now.
export function toggleGroup(closed: string[], label: string, store?: Pick<Storage, "setItem">): string[] {
  const next = closed.includes(label) ? closed.filter((l) => l !== label) : [...closed, label]
  try {
    ;(store ?? localStorage).setItem(item, JSON.stringify(next))
  } catch {
    // storage off: it holds until the page is loaded again
  }
  return next
}

// shownPages are the pages of a group to list: a closed one still shows the
// page you are on.
export const shownPages = (pages: Page[], open: boolean, current: string) => (open ? pages : pages.filter((p) => p.path === current))
