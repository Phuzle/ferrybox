import * as React from "react"

import { NavDrawer } from "@/components/nav-drawer"
import { NavPages, type Badges } from "@/components/nav-pages"
import { NavRail } from "@/components/nav-rail"
import { Separator } from "@/components/ui/separator"
import { Sidebar, SidebarProvider, SidebarRail, SidebarTrigger, useSidebar } from "@/components/ui/sidebar"
import type { Status } from "@/lib/api"
import { areaOf, hasPanel, rememberPage } from "@/lib/areas"
import { usePath } from "@/lib/router"
import type { Poll } from "@/lib/use-poll"

// The rail's width, and with the panel's.
const rail = "3.5rem"
const both = "16.5rem"

// AppSidebarProvider is the sidebar's provider, as wide as the area needs:
// one without a panel leaves its room to the page.
export function AppSidebarProvider(props: React.ComponentProps<typeof SidebarProvider>) {
  const panel = hasPanel(areaOf(usePath()))
  const width = panel ? both : rail
  return <SidebarProvider {...props} fixed={!panel} style={{ "--sidebar-width": width, "--sidebar-width-icon": rail } as React.CSSProperties} />
}

// AppSidebarTrigger opens and closes the panel; where there is none, there is
// no button.
export function AppSidebarTrigger() {
  const { isMobile } = useSidebar()
  const panel = hasPanel(areaOf(usePath()))
  if (!isMobile && !panel) return null
  return (
    <>
      <SidebarTrigger />
      <Separator orientation="vertical" className="mr-2 data-vertical:h-4 data-vertical:self-center" />
    </>
  )
}

// AppSidebar is the rail of areas (convention 5), never away on a wide
// screen, and next to it the panel of the area one is in. On a phone it is a
// drawer over the page.
export function AppSidebar({ badges, status, onSignOut }: { badges: Badges; status: Poll<Status>; onSignOut: () => void }) {
  const path = usePath()
  const area = areaOf(path)
  const { isMobile, open, setOpenMobile } = useSidebar()
  React.useEffect(() => {
    // The drawer goes once a page is picked.
    setOpenMobile(false)
    rememberPage(path)
  }, [path, setOpenMobile])

  // Tabs that the panel lists as pages hide (NavTabs' listed).
  const listed = !isMobile && open && hasPanel(area)
  React.useLayoutEffect(() => {
    document.documentElement.toggleAttribute("data-nav-panel", listed)
    return () => document.documentElement.removeAttribute("data-nav-panel")
  }, [listed])

  return (
    <Sidebar collapsible="icon">
      {isMobile ? (
        <NavDrawer area={area} path={path} badges={badges} status={status} onSignOut={onSignOut} />
      ) : (
        <div className="flex min-h-0 flex-1 overflow-hidden">
          <NavRail area={area} path={path} badges={badges} status={status} onSignOut={onSignOut} />
          {hasPanel(area) && (
            <nav aria-label={area.title} inert={!open} className="flex w-52 shrink-0 flex-col border-l">
              <h2 className="flex h-14 shrink-0 items-center border-b px-4 text-sm font-semibold tracking-tight">{area.title}</h2>
              <NavPages area={area} path={path} badges={badges} />
            </nav>
          )}
        </div>
      )}
      {hasPanel(area) && <SidebarRail />}
    </Sidebar>
  )
}
