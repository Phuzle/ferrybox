import {
  SidebarGroup,
  SidebarGroupContent,
  SidebarGroupLabel,
  SidebarMenu,
  SidebarMenuBadge,
  SidebarMenuButton,
  SidebarMenuItem,
} from "@/components/ui/sidebar"
import { homePage, sections, timelinePage, type Page } from "@/lib/nav"
import { Link } from "@/lib/router"

function NavItem({ page, current, badge }: { page: Page; current: string; badge?: React.ReactNode }) {
  const Icon = page.icon
  return (
    <SidebarMenuItem>
      <SidebarMenuButton asChild isActive={current === page.path} tooltip={page.title}>
        <Link href={page.path}>
          <Icon />
          <span>{page.title}</span>
        </Link>
      </SidebarMenuButton>
      {badge !== undefined && <SidebarMenuBadge>{badge}</SidebarMenuBadge>}
    </SidebarMenuItem>
  )
}

export function NavMain({ current, badges }: { current: string; badges: Record<string, React.ReactNode> }) {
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
      {sections.map((section) => (
        <SidebarGroup key={section.label}>
          <SidebarGroupLabel>{section.label}</SidebarGroupLabel>
          <SidebarGroupContent>
            <SidebarMenu>
              {section.pages.map((page) => (
                <NavItem key={page.path} page={page} current={current} badge={badges[page.path]} />
              ))}
            </SidebarMenu>
          </SidebarGroupContent>
        </SidebarGroup>
      ))}
    </>
  )
}
