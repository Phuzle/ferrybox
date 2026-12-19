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
} from "@/components/ui/sidebar"
import { Tooltip, TooltipContent, TooltipTrigger } from "@/components/ui/tooltip"
import type { Status } from "@/lib/api"
import { namespaceSuffix } from "@/lib/namespace"
import { settingsPage } from "@/lib/nav"
import { Link } from "@/lib/router"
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
  const suffix = namespaceSuffix(status.data?.namespace)
  return (
    <Sidebar variant="inset" {...props}>
      <SidebarHeader>
        <SidebarMenu>
          <SidebarMenuItem>
            <SidebarMenuButton size="lg" asChild>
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
        <NavSecondary pages={[settingsPage]} current={current} className="mt-auto" />
      </SidebarContent>
      <SidebarFooter>
        <DaemonStatus status={status} onSignOut={onSignOut} />
      </SidebarFooter>
    </Sidebar>
  )
}
