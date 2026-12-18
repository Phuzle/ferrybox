import * as React from "react"

import { BrandMark } from "@/components/brand-mark"
import { DaemonStatus } from "@/components/daemon-status"
import { NavMain } from "@/components/nav-main"
import { NavSecondary } from "@/components/nav-secondary"
import {
  Sidebar,
  SidebarContent,
  SidebarFooter,
  SidebarHeader,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/components/ui/sidebar"
import type { Status } from "@/lib/api"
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
                  <span className="truncate font-semibold tracking-tight">ferrybox</span>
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
