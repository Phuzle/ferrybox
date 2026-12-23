// The shell: today's side panel (components/app-sidebar) and today's header
// tools as they are. Their colours, type and spacing are in mockup.css.

import * as React from "react"
import { toast } from "sonner"

import { ActivityButton } from "@/components/activity"
import { AppSidebar } from "@/components/app-sidebar"
import { CommandHint, RefreshButton } from "@/components/header-actions"
import { NotificationBell } from "@/components/notification-bell"
import { Breadcrumbs, crumbsFor, type Crumb } from "@/components/page-breadcrumbs"
import { Separator } from "@/components/ui/separator"
import { SidebarProvider, SidebarTrigger, useSidebar } from "@/components/ui/sidebar"
import type { Status } from "@/lib/api"
import { navPath, routeFor } from "@/lib/nav"
import { useQuery } from "@/lib/use-query"

import { useOpen } from "../dialogs"
import { useRoute } from "../route"
import { needs, servers, useWorld } from "../world"

export function Shell({ children }: { children: React.ReactNode }) {
  const w = useWorld()
  const { path } = useRoute()
  const status = useQuery<Status>("/v1/status", { pollMs: 30_000 })
  const waiting = needs(w).length
  const badges: Record<string, React.ReactNode> = {}
  if (waiting) badges["/"] = waiting
  if (w.hosts.data) badges["/ssh/hosts"] = servers(w).length
  return (
    <SidebarProvider defaultOpen={!document.cookie.includes("sidebar_state=false")} style={{ "--sidebar-width": "14.5rem" } as React.CSSProperties}>
      <CloseOnPick path={path} />
      <AppSidebar variant="sidebar" current={navPath(routeFor(path))} badges={badges} status={status} onSignOut={() => toast.info("The mockup has no password")} />
      <div className="flex min-w-0 flex-1 flex-col bg-background">{children}</div>
    </SidebarProvider>
  )
}

/** On a phone the panel lies over the page: picking a page closes it. */
function CloseOnPick({ path }: { path: string }) {
  const { setOpenMobile } = useSidebar()
  React.useEffect(() => setOpenMobile(false), [path, setOpenMobile])
  return null
}

/** Bar is the header: the panel's button, where you are, and today's tools. */
export function Bar({ children, actions }: { children: React.ReactNode; actions?: React.ReactNode }) {
  const open = useOpen()
  const [activity, setActivity] = React.useState(false)
  const [bell, setBell] = React.useState(false)
  return (
    <header className="night-bar sticky top-[var(--strip)] z-20 flex h-14 shrink-0 items-center gap-2 border-b border-border bg-background/90 px-3 backdrop-blur-md lg:px-4">
      <SidebarTrigger />
      <Separator orientation="vertical" className="mr-2 data-vertical:h-4 data-vertical:self-center" />
      <div className="min-w-0 flex-1">{children}</div>
      <div className="flex shrink-0 items-center gap-1">
        {actions && <div className="mr-2 max-sm:hidden">{actions}</div>}
        <CommandHint onOpen={() => open({ kind: "find" })} />
        <RefreshButton />
        <ActivityButton open={activity} onOpenChange={setActivity} />
        <NotificationBell open={bell} onOpenChange={setBell} />
      </div>
    </header>
  )
}

export function Crumbs({ crumbs }: { crumbs?: Crumb[] }) {
  const { path, search } = useRoute()
  return <Breadcrumbs crumbs={crumbs ?? crumbsFor(routeFor(path), search)} />
}

/** Frame is the overview's page: its title is in the header, its panels use the whole width. */
export function Frame({ title, note, line, actions, children }: { title: string; note?: string; line?: React.ReactNode; actions?: React.ReactNode; children: React.ReactNode }) {
  return (
    <>
      <Bar actions={actions}>
        <div className="flex items-baseline gap-2">
          <h1 className="text-[15px] font-medium tracking-[-0.01em]">{title}</h1>
          {note && <span className="text-[13px] whitespace-nowrap text-muted-foreground max-lg:hidden">{note}</span>}
          {line && <span className="ml-2 truncate text-[12.5px] text-muted-foreground max-md:hidden">{line}</span>}
        </div>
      </Bar>
      <main id="content" tabIndex={-1} className="arrive flex flex-1 flex-col gap-4 p-4 outline-none lg:p-5">{children}</main>
    </>
  )
}

export type PageProps = {
  title: React.ReactNode
  /** One line under the title. */
  lead?: React.ReactNode
  actions?: React.ReactNode
  crumbs?: Crumb[]
  children: React.ReactNode
}

/** Page is every other page: a title, one line, and free space. */
export function Page({ title, lead, actions, crumbs, children }: PageProps) {
  return (
    <>
      <Bar><Crumbs crumbs={crumbs} /></Bar>
      <main id="content" tabIndex={-1} className="arrive mx-auto flex w-full max-w-[72rem] flex-1 flex-col gap-8 px-4 py-6 outline-none lg:px-10 lg:py-9">
        <div className="flex flex-wrap items-start justify-between gap-x-6 gap-y-4">
          <div className="min-w-0">
            <h1 className="truncate text-[22px] leading-8 font-medium tracking-[-0.02em]">{title}</h1>
            {lead && <div className="mt-0.5 text-[13px] text-muted-foreground">{lead}</div>}
          </div>
          {actions && <div className="flex flex-wrap items-center gap-2">{actions}</div>}
        </div>
        {children}
      </main>
    </>
  )
}
