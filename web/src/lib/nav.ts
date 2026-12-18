import {
  ArrowDownUpIcon,
  HistoryIcon,
  KeyRoundIcon,
  LayersIcon,
  LayoutDashboardIcon,
  NetworkIcon,
  ServerIcon,
  SlidersHorizontalIcon,
  TerminalIcon,
  type LucideIcon,
} from "lucide-react"

export type Page = {
  title: string
  path: string
  icon: LucideIcon
  // section is the sidebar group (and breadcrumb) the page is under.
  section?: string
  // cli is the command that does this page's job until the page is built.
  cli?: string
}

export const homePage: Page = { title: "Home", path: "/", icon: LayoutDashboardIcon }

export const sections: { label: string; pages: Page[] }[] = [
  {
    label: "Keys",
    pages: [{ title: "Keys", path: "/keys", icon: KeyRoundIcon, section: "Keys", cli: "ferrybox keys ls" }],
  },
  {
    label: "SSH",
    pages: [
      { title: "Hosts", path: "/ssh/hosts", icon: TerminalIcon, section: "SSH", cli: "ferrybox hosts ls" },
      { title: "Forwards", path: "/ssh/forwards", icon: ArrowDownUpIcon, section: "SSH", cli: "ferrybox forwards ls" },
    ],
  },
  {
    label: "Sync",
    pages: [
      { title: "Connections", path: "/sync/connections", icon: NetworkIcon, section: "Sync" },
      { title: "Tenants", path: "/sync/tenants", icon: ServerIcon, section: "Sync", cli: "ferrybox tenants ls" },
      { title: "Snapshots", path: "/sync/snapshots", icon: LayersIcon, section: "Sync" },
      { title: "Runs", path: "/sync/runs", icon: HistoryIcon, section: "Sync" },
    ],
  },
]

export const settingsPage: Page = {
  title: "Settings",
  path: "/settings",
  icon: SlidersHorizontalIcon,
  cli: "ferrybox password",
}

export const allPages: Page[] = [homePage, ...sections.flatMap((s) => s.pages), settingsPage]

export function pageFor(path: string): Page | undefined {
  const p = path.length > 1 ? path.replace(/\/+$/, "") : path
  return allPages.find((page) => page.path === p)
}
