import * as React from "react"

import { BrandMark } from "@/components/brand-mark"
import { DaemonStatus } from "@/components/daemon-status"
import { NavPages, type Badges } from "@/components/nav-pages"
import { Popover, PopoverAnchor, PopoverContent } from "@/components/ui/popover"
import { useSidebar } from "@/components/ui/sidebar"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import type { Status } from "@/lib/api"
import { areaBadge, areaPath, areas, hasPanel, type Area } from "@/lib/areas"
import { dockerLink, linkPlace } from "@/lib/docker-place"
import { namespaceSuffix } from "@/lib/namespace"
import { Link, useSearch } from "@/lib/router"
import type { Poll } from "@/lib/use-poll"
import { cn } from "@/lib/utils"

// NavRail is the areas as icons, always there on a wide screen.
export function NavRail({ area, path, badges, status, onSignOut }: { area?: Area; path: string; badges: Badges; status: Poll<Status>; onSignOut: () => void }) {
  const suffix = namespaceSuffix(status.data?.namespace)
  const list = (low: boolean) => (
    <ul className="flex flex-col items-center gap-1">
      {areas.filter((a) => !!a.low === low).map((a) => (
        <RailItem key={a.id} area={a} current={a === area} path={path} badge={areaBadge(a, badges)} badges={badges} />
      ))}
    </ul>
  )
  return (
    <nav aria-label="Areas" className="flex w-14 shrink-0 flex-col">
      <Tooltip>
        <TooltipTrigger asChild>
          <Link href="/" aria-label={suffix ? `ferrybox, ${suffix}: Home` : "ferrybox: Home"} className="relative flex h-14 shrink-0 items-center justify-center border-b outline-none focus-visible:ring-2 focus-visible:ring-sidebar-ring focus-visible:ring-inset">
            <BrandMark />
            {suffix && <span className="absolute bottom-0.5 max-w-13 truncate rounded-sm bg-sidebar px-1 text-[9px] leading-none text-muted-foreground">{suffix}</span>}
          </Link>
        </TooltipTrigger>
        <TooltipContent side="right">{suffix ? `Namespace ${status.data?.namespace}: not the installed ferrybox` : "ferrybox"}</TooltipContent>
      </Tooltip>
      <div className="no-scrollbar min-h-0 flex-1 overflow-y-auto py-2">{list(false)}</div>
      <div className="flex shrink-0 flex-col items-center gap-1 py-2">
        {list(true)}
        <DaemonStatus status={status} onSignOut={onSignOut} small />
      </div>
    </nav>
  )
}

// RailItem goes to where one was last in the area. On the area one is in it
// opens and closes the panel. While the panel is closed, pointing at an icon
// shows the area's pages, so each is still one click away; else its name.
function RailItem({ area, current, path, badge, badges }: { area: Area; current: boolean; path: string; badge?: number; badges: Badges }) {
  const { open, toggleSidebar } = useSidebar()
  const panel = hasPanel(area)
  const at = linkPlace(path, useSearch())
  const [shown, setShown] = React.useState(false)
  const timer = React.useRef<ReturnType<typeof setTimeout>>(undefined)
  React.useEffect(() => () => clearTimeout(timer.current), [])
  // A moment's wait, so that the way from the icon to the list does not close it.
  const soon = (to: boolean) => {
    clearTimeout(timer.current)
    timer.current = setTimeout(() => setShown(to), to ? 80 : 160)
  }
  const close = () => {
    clearTimeout(timer.current)
    setShown(false)
  }
  const Icon = area.icon
  const link = (
    <Link
      href={dockerLink(areaPath(area), at)}
      aria-label={badge === undefined ? area.title : `${area.title}, ${badge} to look at`}
      aria-current={current ? "true" : undefined}
      aria-expanded={current && panel ? open : undefined}
      onClick={(e) => {
        close()
        // A click for a new tab stays the browser's.
        if (!current || !panel || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey) return
        e.preventDefault()
        toggleSidebar()
      }}
      className={cn(
        "relative flex size-10 items-center justify-center rounded-lg text-sidebar-foreground outline-none hover:bg-sidebar-accent hover:text-sidebar-accent-foreground focus-visible:ring-2 focus-visible:ring-sidebar-ring [&_svg]:size-[1.15rem]",
        current && "bg-sidebar-accent text-sidebar-accent-foreground before:absolute before:inset-y-2.5 before:-left-2 before:w-0.5 before:rounded-full before:bg-primary"
      )}
    >
      <Icon aria-hidden />
      {badge !== undefined && <span className="absolute top-0.5 right-0.5 flex h-4 min-w-4 items-center justify-center rounded-full bg-primary/20 px-1 text-[10px] leading-none font-medium text-sidebar-accent-foreground tabular-nums">{badge}</span>}
    </Link>
  )
  if (panel && !open)
    return (
      <li onPointerEnter={(e) => e.pointerType === "mouse" && soon(true)} onPointerLeave={() => soon(false)}>
        <Popover open={shown} onOpenChange={(o) => !o && close()}>
          <PopoverAnchor asChild>{link}</PopoverAnchor>
          <PopoverContent
            side="right"
            align="start"
            sideOffset={10}
            aria-label={area.title}
            className="w-52 p-0 py-1"
            onOpenAutoFocus={(e) => e.preventDefault()}
            onCloseAutoFocus={(e) => e.preventDefault()}
            onPointerEnter={() => soon(true)}
            onPointerLeave={() => soon(false)}
            onClick={(e) => (e.target as HTMLElement).closest("a") && close()}
          >
            <p className="px-4 pt-2 text-sm font-semibold">{area.title}</p>
            <NavPages area={area} path={path} badges={badges} brief />
          </PopoverContent>
        </Popover>
      </li>
    )
  return (
    <li>
      <Tooltip>
        <TooltipTrigger asChild>{link}</TooltipTrigger>
        <TooltipContent side="right">{area.title}</TooltipContent>
      </Tooltip>
    </li>
  )
}
