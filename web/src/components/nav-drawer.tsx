import * as React from "react"
import { ChevronLeftIcon, ChevronRightIcon } from "lucide-react"

import { BrandMark } from "@/components/brand-mark"
import { DaemonStatus } from "@/components/daemon-status"
import { NavPages, type Badges } from "@/components/nav-pages"
import { SidebarMenu, SidebarMenuBadge, SidebarMenuButton, SidebarMenuItem } from "@/components/ui/sidebar"
import type { Status } from "@/lib/api"
import { areaBadge, areaPath, areas, hasPanel, type Area } from "@/lib/areas"
import { namespaceSuffix } from "@/lib/namespace"
import { Link } from "@/lib/router"
import type { Poll } from "@/lib/use-poll"
import { cn } from "@/lib/utils"

// NavDrawer is the side panel of a phone, which has no room for the rail: the
// areas, and a tap on one slides its pages in. It opens at the pages of the
// area one is in; Back shows the areas and leaves the page as it is.
export function NavDrawer({ area, path, badges, status, onSignOut }: { area?: Area; path: string; badges: Badges; status: Poll<Status>; onSignOut: () => void }) {
  const [inside, setInside] = React.useState(hasPanel(area))
  // What slides out keeps its content until it is gone.
  const [shown, setShown] = React.useState(hasPanel(area) ? area : undefined)
  const root = React.useRef<HTMLDivElement>(null)
  const focus = (what: string) => requestAnimationFrame(() => root.current?.querySelector<HTMLElement>(what)?.focus({ preventScroll: true }))
  const enter = (a: Area) => {
    setShown(a)
    setInside(true)
    focus("[data-back]")
  }
  const back = () => {
    setInside(false)
    focus(`[data-area="${shown?.id}"]`)
  }
  const suffix = namespaceSuffix(status.data?.namespace)
  const list = (low: boolean) => (
    <SidebarMenu>
      {areas.filter((a) => !!a.low === low).map((a) => {
        const Icon = a.icon
        const badge = areaBadge(a, badges)
        const label = (
          <>
            <Icon />
            <span>{a.title}</span>
          </>
        )
        return (
          <SidebarMenuItem key={a.id}>
            <SidebarMenuButton asChild isActive={a === area} className="h-9">
              {hasPanel(a) ? (
                <button type="button" data-area={a.id} onClick={() => enter(a)}>
                  {label}
                  <ChevronRightIcon className="ml-auto text-muted-foreground" aria-hidden />
                </button>
              ) : (
                <Link href={areaPath(a)} aria-current={a === area ? "page" : undefined}>
                  {label}
                </Link>
              )}
            </SidebarMenuButton>
            {badge !== undefined && <SidebarMenuBadge className={cn("top-1/2! -translate-y-1/2", hasPanel(a) && "right-7")}>{badge}</SidebarMenuBadge>}
          </SidebarMenuItem>
        )
      })}
    </SidebarMenu>
  )
  const top = "flex h-14 shrink-0 items-center gap-2 border-b px-3 text-left text-sm font-semibold tracking-tight outline-none focus-visible:ring-2 focus-visible:ring-sidebar-ring focus-visible:ring-inset"
  return (
    <div ref={root} className="flex min-h-0 flex-1 flex-col overflow-x-clip">
      <div className={cn("flex min-h-0 w-[200%] flex-1 transition-transform duration-200 ease-out motion-reduce:transition-none", inside && "-translate-x-1/2")}>
        <div inert={inside} className="flex w-1/2 flex-col">
          <Link href="/" className={top}>
            <span className="flex size-8 items-center justify-center">
              <BrandMark />
            </span>
            ferrybox
            {suffix && <span className="rounded-sm border px-1.5 text-[10px] font-medium text-muted-foreground">{suffix}</span>}
          </Link>
          <div className="no-scrollbar min-h-0 flex-1 overflow-y-auto p-2">{list(false)}</div>
          <div className="shrink-0 p-2">{list(true)}</div>
        </div>
        <div inert={!inside} className="flex w-1/2 flex-col">
          {shown && (
            <>
              <button type="button" data-back aria-label={`${shown.title}: back to all areas`} onClick={back} className={cn(top, "hover:bg-sidebar-accent")}>
                <ChevronLeftIcon className="size-4 text-muted-foreground" aria-hidden />
                {shown.title}
              </button>
              <NavPages area={shown} path={path} badges={badges} />
            </>
          )}
        </div>
      </div>
      <div className="shrink-0 border-t p-2">
        <DaemonStatus status={status} onSignOut={onSignOut} />
      </div>
    </div>
  )
}
