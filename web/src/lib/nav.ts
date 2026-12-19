import {
  CloudIcon,
  DatabaseIcon,
  KeyRoundIcon,
  LayoutDashboardIcon,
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

export const allPages: Page[] = [
  homePage,
  ...sections.flatMap((s) => s.pages),
  settingsPage,
]

export function pageFor(path: string): Page | undefined {
  const p = path.length > 1 ? path.replace(/\/+$/, "") : path
  return allPages.find((page) => page.path === p)
}
