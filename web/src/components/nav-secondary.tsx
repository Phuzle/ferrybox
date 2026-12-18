import * as React from "react"

import {
  SidebarGroup,
  SidebarGroupContent,
  SidebarMenu,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/components/ui/sidebar"
import type { Page } from "@/lib/nav"
import { Link } from "@/lib/router"

export function NavSecondary({
  pages,
  current,
  ...props
}: {
  pages: Page[]
  current: string
} & React.ComponentPropsWithoutRef<typeof SidebarGroup>) {
  return (
    <SidebarGroup {...props}>
      <SidebarGroupContent>
        <SidebarMenu>
          {pages.map((page) => {
            const Icon = page.icon
            return (
              <SidebarMenuItem key={page.path}>
                <SidebarMenuButton asChild isActive={current === page.path} tooltip={page.title}>
                  <Link href={page.path}>
                    <Icon />
                    <span>{page.title}</span>
                  </Link>
                </SidebarMenuButton>
              </SidebarMenuItem>
            )
          })}
        </SidebarMenu>
      </SidebarGroupContent>
    </SidebarGroup>
  )
}
