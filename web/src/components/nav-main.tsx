import * as React from "react"
import { ChevronRightIcon } from "lucide-react"

import {
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuBadge,
  SidebarMenuButton,
  SidebarMenuItem,
  useSidebar,
} from "@/components/ui/sidebar"
import { homePage, sections, timelinePage, type Page } from "@/lib/nav"
import { closedGroups, shownPages, toggleGroup } from "@/lib/nav-groups"
import { atPlace, colimaPath, isDockerPath, linkPlace } from "@/lib/docker-place"
import { Link, usePath, useSearch } from "@/lib/router"
import { cn } from "@/lib/utils"

function NavItem({ page, href = page.path, current, badge }: { href?: string; page: Page; current: string; badge?: React.ReactNode }) {
  const Icon = page.icon
  return (
    <SidebarMenuItem>
      <SidebarMenuButton asChild isActive={current === page.path} tooltip={page.title}>
        <Link href={href}>
          <Icon />
          <span>{page.title}</span>
        </Link>
      </SidebarMenuButton>
      {badge !== undefined && <SidebarMenuBadge>{badge}</SidebarMenuBadge>}
    </SidebarMenuItem>
  )
}

export function NavMain({ current, badges }: { current: string; badges: Record<string, React.ReactNode> }) {
  const id = React.useId()
  const { state, isMobile } = useSidebar()
  // As a rail of icons there are no labels to open a group with: all show.
  const rail = state === "collapsed" && !isMobile
  // Docker's pages are of the place one looks at, or looked at last. Colima is
  // only on this computer.
  const place = linkPlace(usePath(), useSearch())
  const hrefOf = (p: Page) => (isDockerPath(p.path) ? atPlace(place, p.path) : undefined)
  const [closed, setClosed] = React.useState(() => closedGroups())
  return (
    <>
      <SidebarGroup>
        <SidebarGroupContent>
          <SidebarMenu>
            <NavItem page={homePage} current={current} badge={badges[homePage.path]} />
            <NavItem page={timelinePage} current={current} />
          </SidebarMenu>
        </SidebarGroupContent>
      </SidebarGroup>
      {sections.map((section) => {
        const open = rail || !closed.includes(section.label)
        const pages = shownPages(section.pages, open, current)
        const list = `${id}-${section.label.replaceAll(" ", "-")}`
        return (
          <SidebarGroup key={section.label} className={cn(pages.length === 0 && "pb-0")}>
            <SidebarGroupLabel asChild>
              <button type="button" aria-expanded={open} aria-controls={list} tabIndex={rail ? -1 : undefined} className="group/label w-full gap-1 hover:text-sidebar-foreground" onClick={() => setClosed((c) => toggleGroup(c, section.label))}>
                {section.label}
                <ChevronRightIcon
                  aria-hidden
                  className={cn("size-3.5! transition-transform motion-reduce:transition-none", open ? "rotate-90 opacity-0 group-hover/label:opacity-100 group-focus-visible/label:opacity-100 pointer-coarse:opacity-100" : "opacity-70")}
                />
              </button>
            </SidebarGroupLabel>
            <SidebarGroupContent id={list}>
              <SidebarMenu>
                {pages.filter((p) => !place || p.path !== colimaPath).map((page) => (
                  <NavItem key={page.path} page={page} href={hrefOf(page)} current={current} badge={badges[page.path]} />
                ))}
              </SidebarMenu>
            </SidebarGroupContent>
          </SidebarGroup>
        )
      })}
    </>
  )
}
