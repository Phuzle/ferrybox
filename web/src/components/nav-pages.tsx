import { PlaceSwitcher } from "@/components/docker-place-switcher"
import { HealthDot, healthLabel } from "@/components/health-dot"
import { SidebarGroup, SidebarGroupContent, SidebarGroupLabel, SidebarMenu, SidebarMenuBadge, SidebarMenuButton, SidebarMenuItem } from "@/components/ui/sidebar"
import type { HostsResponse } from "@/lib/api"
import { currentPage, type Area } from "@/lib/areas"
import { dockerLink, hasPage, linkPlace } from "@/lib/docker-place"
import { hostPath, hostsKeys } from "@/lib/hosts"
import type { Page } from "@/lib/nav"
import { shownHealth, visible } from "@/lib/overview"
import { Link, useSearch } from "@/lib/router"
import { useQuery } from "@/lib/use-query"

export type Badges = Record<string, number>

function PageRow({ page, href, active, badge }: { page: Page; href: string; active: boolean; badge?: number }) {
  const Icon = page.icon
  return (
    <SidebarMenuItem>
      <SidebarMenuButton asChild isActive={active}>
        <Link href={href} aria-current={active ? "page" : undefined}>
          <Icon />
          <span>{page.title}</span>
        </Link>
      </SidebarMenuButton>
      {badge !== undefined && <SidebarMenuBadge>{badge}</SidebarMenuBadge>}
    </SidebarMenuItem>
  )
}

// NavPages is what an area's panel lists. brief is only its pages, for the
// list that opens beside the rail.
export function NavPages({ area, path, badges, brief }: { area: Area; path: string; badges: Badges; brief?: boolean }) {
  const hosts = !!area.hosts && !brief
  // Docker's pages are those of the place one looks at.
  const at = linkPlace(path, useSearch())
  // The hosts further down mark a host's own page themselves.
  const current = hosts && path.startsWith("/ssh/hosts/") ? undefined : currentPage(area, path)
  return (
    <div className="no-scrollbar min-h-0 flex-1 overflow-y-auto py-1">
      {area.places && !brief && <PlaceSwitcher className="mx-2 mt-1 mb-1 rounded-md border" />}
      {area.groups.map((g) => (
        <SidebarGroup key={g.label ?? ""} className="py-1">
          {g.label && <SidebarGroupLabel>{g.label}</SidebarGroupLabel>}
          <SidebarGroupContent>
            <SidebarMenu>
              {g.pages.filter((p) => hasPage(p.path, at)).map((p) => (
                <PageRow key={p.path} page={p} href={dockerLink(p.path, at)} active={current === p.path} badge={badges[p.path]} />
              ))}
            </SidebarMenu>
          </SidebarGroupContent>
        </SidebarGroup>
      ))}
      {hosts && <NavHosts path={path} />}
    </div>
  )
}

const most = 12

// NavHosts are the first hosts, and the one that shows if it is further on;
// the Hosts page has all.
function NavHosts({ path }: { path: string }) {
  const hosts = useQuery<HostsResponse>(hostsKeys.list, { pollMs: 15_000 })
  const isCurrent = (name: string) => path === hostPath(name) || path.startsWith(`${hostPath(name)}/`)
  const list = hosts.data ? visible(hosts.data).filter((h, i) => i < most || isCurrent(h.name)) : []
  if (list.length === 0) return null
  return (
    <SidebarGroup className="py-1">
      <SidebarGroupLabel>Your hosts</SidebarGroupLabel>
      <SidebarGroupContent>
        <SidebarMenu>
          {list.map((h) => {
            const { state } = shownHealth(h)
            const active = isCurrent(h.name)
            return (
              <SidebarMenuItem key={h.name}>
                <SidebarMenuButton asChild size="sm" isActive={active} className="text-[13px]">
                  <Link href={hostPath(h.name)} aria-current={active ? "page" : undefined} title={h.name}>
                    <span className="flex size-4 shrink-0 items-center justify-center">
                      <HealthDot state={state} />
                    </span>
                    <span>
                      {h.name}
                      <span className="sr-only">, {healthLabel[state]}</span>
                    </span>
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
