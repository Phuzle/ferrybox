import * as React from "react"

import { BrandMark } from "@/components/brand-mark"
import { DaemonStatus } from "@/components/daemon-status"
import { NavMain } from "@/components/nav-main"
import { NavSecondary } from "@/components/nav-secondary"
import { Badge } from "@/components/ui/badge"
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
  SidebarRail,
  useSidebar,
} from "@/components/ui/sidebar"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import type { Status } from "@/lib/api"
import { namespaceSuffix } from "@/lib/namespace"
import { settingsPage } from "@/lib/nav"
import { Link, usePath } from "@/lib/router"
import type { Poll } from "@/lib/use-poll"

export function AppSidebar({
  current,
  badges,
  status,
  onSignOut,
  ...props
}: React.ComponentProps<typeof Sidebar> & {
  current: string
  badges: Record<string, React.ReactNode>
  status: Poll<Status>
  onSignOut: () => void
}) {
  // On a phone the panel lies over the page: it goes once a page is picked.
  const { setOpenMobile } = useSidebar()
  const path = usePath()
  React.useEffect(() => setOpenMobile(false), [path, setOpenMobile])
  const suffix = namespaceSuffix(status.data?.namespace)
  return (
    // Collapses to icons on a wide screen (convention 5), never away; on a
    // phone it is the off-canvas sheet. The menu buttons' tooltips show
    // while it is collapsed.
    <Sidebar variant="sidebar" collapsible="icon" {...props}>
      <SidebarHeader>
        <SidebarMenu>
          <SidebarMenuItem>
            <SidebarMenuButton size="lg" asChild tooltip="ferrybox: Home">
              <Link href="/">
                {/* A wrapper, so the menu button's svg size rule leaves the mark alone. */}
                <span className="flex aspect-square size-8 items-center justify-center">
                  <BrandMark />
                </span>
                <span className="grid flex-1 text-left text-sm leading-tight">
                  <span className="flex min-w-0 items-center gap-1.5">
                    <span className="truncate font-semibold tracking-tight">ferrybox</span>
                    {suffix && (
                      <Tooltip>
                        <TooltipTrigger asChild>
                          <Badge variant="outline" className="h-4 px-1.5 text-[10px] leading-none">
                            {suffix}
                          </Badge>
                        </TooltipTrigger>
                        <TooltipContent side="right">
                          Namespace {status.data?.namespace}: not the installed ferrybox
                        </TooltipContent>
                      </Tooltip>
                    )}
                  </span>
                  <span className="truncate text-xs text-muted-foreground">Keys, SSH and backups</span>
                </span>
              </Link>
            </SidebarMenuButton>
          </SidebarMenuItem>
        </SidebarMenu>
      </SidebarHeader>
      <SidebarContent>
        <NavMain current={current} badges={badges} />
      </SidebarContent>
      {/* Outside of what scrolls: always there, however low the window. */}
      <NavSecondary pages={[settingsPage]} current={current} className="shrink-0" />
      <SidebarFooter>
        <DaemonStatus status={status} onSignOut={onSignOut} />
      </SidebarFooter>
      <SidebarRail />
    </Sidebar>
  )
}
