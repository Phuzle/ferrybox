import {
  ActivityIcon,
  CloudIcon,
  DatabaseIcon,
  HistoryIcon,
  KeyRoundIcon,
  LayoutDashboardIcon,
  ShieldCheckIcon,
  SlidersHorizontalIcon,
  TerminalIcon,
  type LucideIcon,
} from "lucide-react"

import { baseName, findAnyKey, keysKeys } from "@/lib/keys"
import type { KeyList } from "@/lib/keys-api"
import { matchPath } from "@/lib/paths"
import { queryCache } from "@/lib/query"

// keyTitle names a key's page from the cached list (its ID until loaded).
function keyTitle(id: string) {
  const k = findAnyKey(queryCache.state<KeyList>(keysKeys.list).data, id)
  return !k ? id : k.kind === "key" ? k.key.name : baseName(k.found.Path)
}

export type Page = {
  title: string
  path: string
  icon: LucideIcon
  // section is the sidebar group (and breadcrumb) the page is under.
  section?: string
  // cli is the command that does this page's job until the page is built.
  cli?: string
}

export const homePage: Page = {
  title: "Home",
  path: "/",
  icon: LayoutDashboardIcon,
}

// The v0.1 areas (plan 12a). Clusters (EKS) stays out until it ships.
export const sections: { label: string; pages: Page[] }[] = [
  {
    label: "Keys",
    pages: [
      {
        title: "Keys",
        path: "/keys",
        icon: KeyRoundIcon,
        section: "Keys",
        cli: "ferrybox keys ls",
      },
    ],
  },
  {
    label: "SSH",
    pages: [
      {
        title: "Hosts",
        path: "/ssh/hosts",
        icon: TerminalIcon,
        section: "SSH",
        cli: "ferrybox hosts ls",
      },
    ],
  },
  {
    label: "AWS",
    pages: [
      {
        title: "SSO",
        path: "/aws/sso",
        icon: ShieldCheckIcon,
        section: "AWS",
        cli: "ferrybox aws sso",
      },
      {
        title: "Sessions",
        path: "/aws/sessions",
        icon: CloudIcon,
        section: "AWS",
        cli: "ferrybox aws status",
      },
      {
        title: "Databases",
        path: "/aws/databases",
        icon: DatabaseIcon,
        section: "AWS",
      },
    ],
  },
]

export const settingsPage: Page = {
  title: "Settings",
  path: "/settings",
  icon: SlidersHorizontalIcon,
}

// activityPage is what the daemon runs in the background; the header's
// Activity button opens it ("Open all"), not the sidebar.
export const activityPage: Page = {
  title: "Activity",
  path: "/activity",
  icon: ActivityIcon,
  cli: "ferrybox activity",
}

// awsHistoryPage lists the changes ferrybox made to ~/.aws/config, each
// with Revert. The SSO page's header links it (and the command box), not
// the sidebar.
export const awsHistoryPage: Page = {
  title: "Config history",
  path: "/aws/history",
  icon: HistoryIcon,
  section: "AWS",
  cli: "ferrybox aws history",
}

export const allPages: Page[] = [
  homePage,
  ...sections.flatMap((s) => s.pages),
  awsHistoryPage,
  settingsPage,
  activityPage,
]

export function pageFor(path: string): Page | undefined {
  const p = path.length > 1 ? path.replace(/\/+$/, "") : path
  return allPages.find((page) => page.path === p)
}

// Detail pages (convention 2): one object's own page under a list page,
// e.g. /aws/databases/:id under Databases. The sidebar marks the list page;
// the breadcrumbs go Section > list page > title(params). Add one here and
// render it in App by its pattern.
export type DetailRoute = {
  pattern: string
  parent: string // the list page's path
  title: (params: Record<string, string>) => string
}

export const detailRoutes: DetailRoute[] = [
  { pattern: "/aws/databases/:id", parent: "/aws/databases", title: (p) => p.id },
  { pattern: "/keys/:id", parent: "/keys", title: (p) => keyTitle(p.id) },
  { pattern: "/ssh/hosts/:name", parent: "/ssh/hosts", title: (p) => p.name },
  { pattern: "/aws/sso/:name", parent: "/aws/sso", title: (p) => p.name },
  { pattern: "/aws/sessions/:profile", parent: "/aws/sessions", title: (p) => p.profile },
]

export type Route = {
  // page is the page itself, or for a detail page its list page.
  page: Page
  detail?: DetailRoute
  params: Record<string, string>
}

// routeFor is what path shows: a page, a detail page, or undefined (not
// found).
export function routeFor(path: string): Route | undefined {
  const page = pageFor(path)
  if (page) return { page, params: {} }
  for (const detail of detailRoutes) {
    const params = matchPath(detail.pattern, path)
    const parent = allPages.find((p) => p.path === detail.parent)
    if (params && parent) return { page: parent, detail, params }
  }
  return undefined
}
