import { ActivityIcon, AppWindowIcon, ArchiveIcon, BellIcon, BellRingIcon, BoxesIcon, BrushCleaningIcon, CableIcon, CircleArrowUpIcon, CloudIcon, ContainerIcon, CpuIcon, DatabaseIcon, FlaskConicalIcon, GaugeIcon, GlobeIcon, HardDriveIcon, HeartPulseIcon, HistoryIcon, KeyboardIcon, KeyRoundIcon, LayoutDashboardIcon, LifeBuoyIcon, ListChecksIcon, ListTodoIcon, type LucideIcon, PlusIcon, ScrollTextIcon, SendIcon, ServerIcon, Settings2Icon, ShieldCheckIcon, ShipWheelIcon, SlidersHorizontalIcon, TerminalIcon } from "lucide-react"

import { alertTitle, dockerId } from "@/lib/alerts"
import type { Forward } from "@/lib/aws-databases"
import { dockerRuleTitle } from "@/lib/docker-rules"
import { findForward, forwardsKeys, forwardTitle } from "@/lib/forwards"
import { baseName, findAnyKey, keysKeys } from "@/lib/keys"
import type { KeyList } from "@/lib/keys-api"
import { buildPath, matchPath } from "@/lib/paths"
import { programLine } from "@/lib/program"
import { knownRunTitle } from "@/lib/pulls"
import { queryCache } from "@/lib/query"
import { testKeys, testName, type RestoreTest } from "@/lib/restore-tests"
import { syncKeys, taskTitle, type SyncTask } from "@/lib/sync"

// keyTitle names a key's page from the cached list (its ID until loaded).
function keyTitle(id: string) {
  const k = findAnyKey(queryCache.state<KeyList>(keysKeys.list).data, id)
  return !k ? id : k.kind === "key" ? k.key.name : baseName(k.found.Path)
}

// forwardPageTitle names a forward's page from the cached list ("web-prod
// -L 5432"; "Tunnel <id>" until loaded).
function forwardPageTitle(id: string) {
  const f = findForward(queryCache.state<{ forwards: Forward[] }>(forwardsKeys.list).data?.forwards, id)
  return f ? forwardTitle(f) : `Tunnel ${id}`
}

// syncTaskTitle names a restore's or check's page from the cached tasks
// ("Restore acme/nightly"; "Restore or check" until loaded).
function syncTaskTitle(id: string) {
  const t =
    queryCache.state<{ tasks: SyncTask[] }>(syncKeys.tasks).data?.tasks.find((x) => x.id === id) ??
    queryCache.state<{ task: SyncTask }>(syncKeys.task(id)).data?.task
  return t ? taskTitle(t) : "Restore or check"
}

function restoreTestTitle(id: string) {
  const t = queryCache.state<{ test: RestoreTest }>(testKeys.test(id)).data?.test
  return t ? testName(t) : "Test"
}

export type Page = {
  title: string
  path: string
  icon: LucideIcon
  // section is the sidebar group (and breadcrumb) the page is under.
  section?: string
  // cli is the command that does this page's job, without the program
  // (lib/program programLine adds it when it shows).
  cli?: string
  // parent is the path of the page this one is a tab of (/settings for
  // /settings/notifications): the sidebar marks the parent, the
  // breadcrumbs go parent > page, and the command box says "Settings:
  // Notifications".
  parent?: string
  // keywords help the command box find the page.
  keywords?: string[]
}

// pageKeywords are what the command box finds a page by: its command as the
// docs write it ("ferrybox keys ls") and as this daemon's is run, too.
export function pageKeywords(p: Page): string[] {
  return [...(p.cli ? [`ferrybox ${p.cli}`, programLine(p.cli)] : []), ...(p.keywords ?? [])]
}

export const homePage: Page = {
  title: "Home",
  path: "/",
  icon: LayoutDashboardIcon,
}

// timelinePage is everything that happened, under Home in the side panel.
export const timelinePage: Page = {
  title: "Timeline",
  path: "/timeline",
  icon: ScrollTextIcon,
  cli: "timeline",
  keywords: ["history", "events", "what happened", "audit"],
}

// alertsPage is what needs a look, of hosts and of Docker. Its path leads to
// the first of its own pages (redirects below).
export const alertsPage: Page = { title: "Alerts", path: "/alerts", icon: BellRingIcon, keywords: ["alarm", "monitoring", "problems"] }
export const alertTabs: Page[] = [
  { title: "Now", path: "/alerts/now", icon: BellRingIcon, parent: alertsPage.path, cli: "alerts", keywords: ["alarm", "problems", "docker", "disk", "memory", "crash", "restarting"] },
  { title: "Earlier", path: "/alerts/earlier", icon: HistoryIcon, parent: alertsPage.path, keywords: ["history", "over", "incident"] },
  { title: "Rules", path: "/alerts/rules", icon: SlidersHorizontalIcon, parent: alertsPage.path, cli: "alerts rules", keywords: ["what to tell me", "threshold", "limit", "docker", "quiet"] },
  { title: "Channels", path: "/alerts/channels", icon: SendIcon, parent: alertsPage.path, cli: "alerts channels", keywords: ["relay", "phone", "slack", "discord", "ntfy", "email", "webhook", "push"] },
]

// The dashboard's areas (plan 12a).
export const sections: { label: string; pages: Page[] }[] = [
  {
    label: "Keys",
    pages: [
      {
        title: "Keys",
        path: "/keys",
        icon: KeyRoundIcon,
        section: "Keys",
        cli: "keys ls",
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
        cli: "hosts ls",
      },
    ],
  },
  // Apps (round 2 of deploying): what runs on the hosts. src/pages/apps.
  {
    label: "Apps",
    pages: [
      { title: "Apps", path: "/apps", icon: AppWindowIcon, section: "Apps", keywords: ["deploy", "deployment", "put online", "caddy", "compose", "versions", "n8n", "uptime kuma"] },
      { title: "Domains", path: "/apps/domains", icon: GlobeIcon, section: "Apps", keywords: ["dns", "certificate", "https", "let's encrypt", "cloudflare", "route 53", "records", "zones"] },
      { title: "Code and images", path: "/apps/code", icon: KeyRoundIcon, section: "Apps", keywords: ["registry", "login", "ghcr", "docker hub", "token", "private image"] },
      { title: "Hosts", path: "/apps/hosts", icon: ServerIcon, section: "Apps", keywords: ["use this host for apps", "caddy", "docker"] },
    ],
  },
  {
    label: "Tunnels",
    pages: [
      {
        title: "Tunnels",
        path: "/tunnels",
        icon: CableIcon,
        section: "Tunnels",
        cli: "forwards ls",
        keywords: ["forwards", "port forward", "socks", "ssh -L", "ssh -R", "ssh -D", "ssm", "database tunnel", "kubectl port-forward"],
      },
    ],
  },
  {
    label: "Sync",
    pages: [
      {
        title: "Backups",
        path: "/sync/apps",
        icon: BoxesIcon,
        section: "Sync",
        cli: "apps ls",
        keywords: ["apps", "backups", "tenants", "token", "retention"],
      },
      {
        title: "Connections",
        path: "/sync/connections",
        icon: ServerIcon,
        section: "Sync",
        cli: "sync connections ls",
        keywords: ["backups", "servers", "pull", "hosts"],
      },
      {
        title: "Runs",
        path: "/sync/runs",
        icon: HistoryIcon,
        section: "Sync",
        cli: "sync runs",
        keywords: ["backups", "pull", "log", "schedule", "run now"],
      },
      {
        title: "Snapshots",
        path: "/sync/snapshots",
        icon: ArchiveIcon,
        section: "Sync",
        keywords: ["backups", "jobs", "restore", "browse", "diff", "download"],
      },
      {
        title: "Restores and checks",
        path: "/sync/tasks",
        icon: ListChecksIcon,
        section: "Sync",
        keywords: ["tasks", "verify", "progress", "backups"],
      },
      {
        title: "Integrity",
        path: "/sync/integrity",
        icon: HeartPulseIcon,
        section: "Sync",
        keywords: ["scrub", "verify", "damaged", "backups"],
      },
      {
        title: "Test restores",
        path: "/sync/tests",
        icon: FlaskConicalIcon,
        section: "Sync",
        cli: "sync tests ls",
        keywords: ["verify", "does it work", "drill", "backups"],
      },
      {
        title: "Storage",
        path: "/sync/storage",
        icon: HardDriveIcon,
        section: "Sync",
        keywords: ["disk", "size", "space", "full", "growth", "backups"],
      },
    ],
  },
  {
    label: "Docker",
    pages: [
      {
        title: "Overview",
        path: "/docker/overview",
        icon: GaugeIcon,
        section: "Docker",
        keywords: ["docker", "memory", "cpu", "health"],
      },
      {
        title: "Containers",
        path: "/docker/containers",
        icon: ContainerIcon,
        section: "Docker",
        keywords: ["docker", "compose", "logs", "limits", "run"],
      },
      {
        title: "Automation",
        path: "/docker/rules",
        icon: ListTodoIcon,
        section: "Docker",
        cli: "docker rules",
        keywords: ["docker", "rules", "schedule", "stop at night", "idle", "automatic repair"],
      },
      {
        title: "Cleanup",
        path: "/docker/cleanup",
        icon: BrushCleaningIcon,
        section: "Docker",
        cli: "docker cleanup",
        keywords: ["docker", "disk", "prune", "images", "volumes", "space"],
      },
      {
        title: "Colima",
        path: "/docker/colima",
        icon: CpuIcon,
        section: "Docker",
        cli: "docker colima",
        keywords: ["docker", "vm", "virtual machine", "start", "stop", "restart", "processors", "memory", "disk"],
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
        cli: "aws sso",
      },
      {
        title: "Profiles",
        path: "/aws/profiles",
        icon: CloudIcon,
        section: "AWS",
        cli: "aws status",
        keywords: ["sessions", "accounts", "roles", "credentials", "default profile"],
      },
      {
        title: "Databases",
        path: "/aws/databases",
        icon: DatabaseIcon,
        section: "AWS",
      },
      {
        title: "Clusters",
        path: "/aws/clusters",
        icon: ShipWheelIcon,
        section: "AWS",
        keywords: ["eks", "kubernetes", "k8s", "kubectl", "kubeconfig", "port-forward"],
      },
    ],
  },
]

// contextsPage is the Clusters page's second tab, the kubeconfig's
// contexts: its sidebar item is Clusters (parent), and it is its own path
// (not /aws/clusters/contexts, which would be a cluster's page).
export const contextsPage: Page = {
  title: "Contexts",
  path: "/aws/contexts",
  icon: ContainerIcon,
  section: "AWS",
  parent: "/aws/clusters",
  keywords: ["kubeconfig", "kubectl", "kubernetes", "k8s", "use-context", "current context"],
}

// newBackupPage sets a backup up; the Apps page links it.
export const newBackupPage: Page = {
  title: "New backup",
  path: "/sync/new",
  icon: PlusIcon,
  section: "Sync",
  parent: "/sync/apps",
  keywords: ["add", "set up", "schedule", "pull", "database", "folder"],
}

// newAppPage is a new app, under Apps.
export const newAppPage: Page = { title: "New app", path: "/apps/new", icon: PlusIcon, section: "Apps", parent: "/apps", keywords: ["deploy", "template", "image", "compose", "put online"] }

// settingsPage is the sidebar's Settings item; its path redirects to the
// first of its tabs (redirects below).
export const settingsPage: Page = {
  title: "Settings",
  path: "/settings",
  icon: SlidersHorizontalIcon,
}

// aboutPage is which ferrybox this is, the CLI's common commands, and where
// to get help: the last tab of Settings.
export const aboutPage: Page = {
  title: "About",
  path: "/settings/about",
  icon: LifeBuoyIcon,
  parent: settingsPage.path,
  keywords: ["help", "version", "docs", "report a problem", "bug", "issue"],
}

// settingsTabs are Settings' own pages, in the order its tab group shows
// them.
export const settingsTabs: Page[] = [
  {
    title: "General",
    path: "/settings/general",
    icon: Settings2Icon,
    parent: settingsPage.path,
    keywords: ["terminal", "keep-alive", "password", "theme", "appearance", "dark", "light", "tips", "sign out", "workspace", "address"],
  },
  {
    title: "Notifications",
    path: "/settings/notifications",
    icon: BellIcon,
    parent: settingsPage.path,
    keywords: ["alerts", "bell"],
  },
  {
    title: "Updates",
    path: "/settings/updates",
    icon: CircleArrowUpIcon,
    parent: settingsPage.path,
    keywords: ["upgrade", "version", "release"],
  },
  {
    title: "Shortcuts",
    path: "/settings/shortcuts",
    icon: KeyboardIcon,
    parent: settingsPage.path,
    keywords: ["keyboard", "keys", "hotkeys"],
  },
  aboutPage,
]

// activityPage is what the daemon runs in the background; the header's
// Activity button opens it ("Open all"), not the sidebar.
export const activityPage: Page = {
  title: "Activity",
  path: "/activity",
  icon: ActivityIcon,
  cli: "activity",
}

// awsHistoryPage lists the changes ferrybox made to ~/.aws/config, each
// with Revert. The SSO page's header links it (and the command box), not
// the sidebar.
export const awsHistoryPage: Page = {
  title: "Config history",
  path: "/aws/history",
  icon: HistoryIcon,
  section: "AWS",
  cli: "aws history",
  keywords: ["undo", "revert", "backup", "changes", "aws config"],
}

export const allPages: Page[] = [
  homePage,
  timelinePage,
  alertsPage,
  ...sections.flatMap((s) => s.pages),
  settingsPage,
  activityPage,
  awsHistoryPage,
  contextsPage,
  newBackupPage,
  newAppPage,
  // Last: the command box shows the first few pages with an empty query.
  ...settingsTabs,
  ...alertTabs,
]

const trimSlash = (path: string) => (path.length > 1 ? path.replace(/\/+$/, "") : path)

export function pageFor(path: string): Page | undefined {
  const p = trimSlash(path)
  return allPages.find((page) => page.path === p)
}

// redirects are paths that show another page: the address is replaced
// (no history entry), so Back skips them.
export const redirects: Record<string, string> = {
  [settingsPage.path]: settingsTabs[0].path,
  "/about": aboutPage.path, // its address before it was a tab
  [alertsPage.path]: alertTabs[0].path,
  "/docker/alerts": alertTabs[0].path, // Docker's had a page of their own
  "/aws/sessions": "/aws/profiles", // its name before
}

// redirectFor is where an address goes instead, or undefined. A trailing
// slash is ignored.
export function redirectFor(path: string, search = ""): string | undefined {
  const p = trimSlash(path)
  // One of Docker's alerts, as notifications from before link to it.
  const old = matchPath("/docker/alerts/:id", p)
  if (old) return buildPath("/alerts/:id", { id: dockerId(old.id, new URLSearchParams(search).get("at") ?? "") })
  // An AWS profile's page, as notifications and the timeline from before link to it.
  const profile = matchPath("/aws/sessions/:profile", p)
  if (profile) return buildPath("/aws/profiles/:profile", profile) + search
  const to = redirects[p]
  return to && to + (p.startsWith("/docker/") ? "" : search)
}

// isActivePath says whether a link to href marks the page at path as
// current: the same page, or a page under it ("/settings" for
// "/settings/updates"). "/" is only active on "/".
export function isActivePath(href: string, path: string): boolean {
  const h = trimSlash(href)
  const p = trimSlash(path)
  if (h === "/") return p === "/"
  return p === h || p.startsWith(h + "/")
}

// pageTitle is the page's name in the browser title, before the app's:
// "orders · Databases", "Notifications · Settings", "Hosts"; "" for Home.
export function pageTitle(route: Route | undefined): string {
  if (!route) return ""
  const { page, detail, params } = route
  if (detail) return `${detail.title(params)} · ${detail.under?.(params).label ?? pageFor(page.parent ?? "")?.title ?? page.title}`
  if (page.path === "/") return ""
  const parent = page.parent ? pageFor(page.parent) : undefined
  return parent ? `${page.title} · ${parent.title}` : page.title
}

// Detail pages (convention 2): one object's own page under a list page,
// e.g. /aws/databases/:id under Databases. The sidebar marks the list page;
// the breadcrumbs go Section > list page > title(params). Add one here and
// render it in App by its pattern.
export type DetailRoute = {
  pattern: string
  parent: string // the list page's path
  title: (params: Record<string, string>) => string
  // listParams are the query parameters the list page has too, when they
  // are not all of them (a snapshot's page has its open folder as well):
  // the breadcrumb back to the list keeps only these.
  listParams?: string[]
  // under is the object this page belongs to, between the list and it in the
  // breadcrumbs (a host, for its setup).
  under?: (params: Record<string, string>) => { label: string; href: string }
}

const appTabTitle: Record<string, string> = { versions: "Versions", logs: "Logs", variables: "Variables", domains: "Domains", backups: "Backups", settings: "Settings", plan: "Plan" }

export const detailRoutes: DetailRoute[] = [
  // Apps: /apps/domains/:zone, /apps/hosts/:name and /apps/deployments/:id before /apps/:app/:tab.
  { pattern: "/apps/domains/:zone", parent: "/apps/domains", title: () => "DNS zone", listParams: [] },
  { pattern: "/apps/hosts/:name", parent: "/apps/hosts", title: (p) => p.name },
  { pattern: "/apps/deployments/:id", parent: "/apps", title: (p) => `Deployment ${p.id}`, listParams: [] },
  { pattern: "/apps/:app/backups/restore", parent: "/apps", title: () => "Restore", listParams: [], under: (p) => ({ label: p.app, href: buildPath("/apps/:app", p) }) },
  { pattern: "/apps/:app/:tab", parent: "/apps", title: (p) => appTabTitle[p.tab] ?? p.tab, listParams: [], under: (p) => ({ label: p.app, href: buildPath("/apps/:app", p) }) },
  { pattern: "/apps/:app", parent: "/apps", title: (p) => p.app, listParams: [] },
  { pattern: "/aws/databases/:id", parent: "/aws/databases", title: (p) => p.id },
  { pattern: "/aws/clusters/:name", parent: "/aws/clusters", title: (p) => p.name },
  { pattern: "/alerts/:id", parent: "/alerts/now", title: (p) => alertTitle(p.id), listParams: [] },
  { pattern: "/keys/:id", parent: "/keys", title: (p) => keyTitle(p.id) },
  { pattern: "/ssh/hosts/:name", parent: "/ssh/hosts", title: (p) => p.name },
  { pattern: "/ssh/hosts/:name/setup", parent: "/ssh/hosts", title: () => "Server setup", listParams: [], under: (p) => ({ label: p.name, href: buildPath("/ssh/hosts/:name", p) }) },
  { pattern: "/tunnels/:id", parent: "/tunnels", title: (p) => forwardPageTitle(p.id) },
  { pattern: "/sync/apps/:app", parent: "/sync/apps", title: (p) => p.app },
  { pattern: "/sync/apps/:app/restore", parent: "/sync/apps", title: (p) => `Restore ${p.app}`, listParams: [] },
  { pattern: "/sync/connections/:name", parent: "/sync/connections", title: (p) => p.name },
  { pattern: "/sync/runs/:id", parent: "/sync/runs", title: (p) => knownRunTitle(p.id) },
  { pattern: "/sync/snapshots/:tag", parent: "/sync/snapshots", title: (p) => p.tag, listParams: ["app", "job"] },
  { pattern: "/sync/tasks/:id", parent: "/sync/tasks", title: (p) => syncTaskTitle(p.id) },
  { pattern: "/sync/tests/:id", parent: "/sync/tests", title: (p) => restoreTestTitle(p.id) },
  { pattern: "/docker/containers/:name", parent: "/docker/containers", title: (p) => p.name, listParams: ["at"] },
  { pattern: "/docker/rules/:id", parent: "/docker/rules", title: (p) => dockerRuleTitle(p.id), listParams: ["at"] },
  { pattern: "/aws/sso/:name", parent: "/aws/sso", title: (p) => p.name },
  { pattern: "/aws/profiles/:profile", parent: "/aws/profiles", title: (p) => p.profile },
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
