// The side panel's areas: an icon each on the rail, and for an area with
// more than one page a panel that lists them.

import { AppWindowIcon, BellRingIcon, CloudIcon, ContainerIcon, DatabaseBackupIcon, KeyRoundIcon, LayoutDashboardIcon, ScrollTextIcon, SlidersHorizontalIcon, TerminalIcon, type LucideIcon } from "lucide-react"

import { alertsPage, allPages, homePage, isActivePath, redirectFor, routeFor, sections, settingsPage, settingsTabs, timelinePage, type Page } from "@/lib/nav"

export type Area = {
  id: string
  title: string
  icon: LucideIcon
  // groups are the panel's lists of pages.
  groups: { label?: string; pages: Page[] }[]
  // hosts: the panel lists the hosts, too.
  hosts?: boolean
  // places: the panel begins with whose Docker the pages show.
  places?: boolean
  // low areas are at the foot of the rail.
  low?: boolean
}

const pages = (...paths: string[]) => paths.map((path) => allPages.find((p) => p.path === path)!)
const section = (label: string) => sections.find((s) => s.label === label)!.pages

export const areas: Area[] = [
  { id: "home", title: homePage.title, icon: LayoutDashboardIcon, groups: [{ pages: [homePage] }] },
  { id: "alerts", title: alertsPage.title, icon: BellRingIcon, groups: [{ pages: pages("/alerts/now", "/alerts/earlier") }, { label: "Set up", pages: pages("/alerts/rules", "/alerts/channels") }] },
  { id: "keys", title: "Keys", icon: KeyRoundIcon, groups: [{ pages: section("Keys") }] },
  { id: "ssh", title: "SSH", icon: TerminalIcon, groups: [{ pages: [...section("SSH"), ...section("Tunnels")] }], hosts: true },
  { id: "apps", title: "Apps", icon: AppWindowIcon, groups: [{ pages: section("Apps") }] },
  {
    id: "sync",
    title: "Sync",
    icon: DatabaseBackupIcon,
    groups: [
      { pages: pages("/sync/apps", "/sync/snapshots", "/sync/connections") },
      { label: "History", pages: pages("/sync/runs", "/sync/tasks") },
      { label: "Health", pages: pages("/sync/integrity", "/sync/tests", "/sync/storage") },
    ],
  },
  { id: "docker", title: "Docker", icon: ContainerIcon, groups: [{ pages: section("Docker") }], places: true },
  { id: "aws", title: "AWS", icon: CloudIcon, groups: [{ pages: section("AWS") }] },
  { id: "timeline", title: timelinePage.title, icon: ScrollTextIcon, groups: [{ pages: [timelinePage] }], low: true },
  { id: "settings", title: settingsPage.title, icon: SlidersHorizontalIcon, groups: [{ pages: settingsTabs }], low: true },
]

export const pagesOf = (a: Area) => a.groups.flatMap((g) => g.pages)

// hasPanel says whether the area has more than its icon.
export const hasPanel = (a: Area | undefined): a is Area => a !== undefined && pagesOf(a).length > 1

// areaOf is the area that path is in; undefined for a page of none (Activity,
// or an address that shows nothing).
export function areaOf(path: string): Area | undefined {
  const p = routeFor(path)?.page
  if (!p) return undefined
  return (
    areas.find((a) => pagesOf(a).some((x) => x.path === p.path || x.path === p.parent || x.parent === p.path)) ??
    // A page the panel does not list (the AWS config's history).
    areas.find((a) => p.section !== undefined && pagesOf(a).some((x) => x.section === p.section))
  )
}

// currentPage is the path of the area's page that is marked at path: the
// page itself, or the one it is under. The longest path that fits wins, so
// /apps/hosts marks Hosts, not Apps.
export function currentPage(a: Area, path: string): string | undefined {
  const all = pagesOf(a)
  const p = routeFor(path)?.page
  const fits = all.filter((x) => isActivePath(x.path, path)).sort((x, y) => y.path.length - x.path.length)
  return (fits[0] ?? all.find((x) => x.path === p?.path || x.path === p?.parent))?.path
}

// Where one was last in each area, kept in this browser: an area's icon goes
// back there.
const item = "ferrybox-nav-last"

function lastPages(store: Pick<Storage, "getItem">): Record<string, unknown> {
  try {
    const v: unknown = JSON.parse(store.getItem(item) ?? "{}")
    return typeof v === "object" && v !== null ? (v as Record<string, unknown>) : {}
  } catch {
    return {} // storage off, or not ours
  }
}

export function rememberPage(path: string, store: Pick<Storage, "getItem" | "setItem"> = localStorage) {
  const area = areaOf(path)
  const at = area && currentPage(area, path)
  if (!area || !at) return
  try {
    store.setItem(item, JSON.stringify({ ...lastPages(store), [area.id]: at }))
  } catch {
    // storage off: the icon goes to the area's first page
  }
}

// areaPath is where the area's icon goes. Only a page the area has now
// counts, whatever is stored; a page that moved counts as its new address.
export function areaPath(a: Area, store: Pick<Storage, "getItem"> = localStorage): string {
  const stored = lastPages(store)[a.id]
  const last = typeof stored === "string" ? (redirectFor(stored) ?? stored) : undefined
  return (pagesOf(a).find((p) => p.path === last) ?? pagesOf(a)[0]).path
}

// areaBadge is the count on an area's icon: what needs a look, not how many
// there are of something (hosts).
export function areaBadge(a: Area, badges: Record<string, number>): number | undefined {
  return a.hosts ? undefined : pagesOf(a).map((p) => badges[p.path]).find((n) => n !== undefined)
}
