import * as React from "react"

import {
  Breadcrumb,
  BreadcrumbItem,
  BreadcrumbLink,
  BreadcrumbList,
  BreadcrumbPage,
  BreadcrumbSeparator,
} from "@/components/ui/breadcrumb"
import { pageFor, type Route } from "@/lib/nav"
import { withSearch } from "@/lib/paths"
import { Link } from "@/lib/router"
import { cn } from "@/lib/utils"

export type Crumb = { label: string; href?: string }

// listSearch is the part of a detail page's query string its list has too.
function listSearch(search: string, params?: string[]): string {
  if (!params) return search
  const all = new URLSearchParams(search)
  return withSearch("", Object.fromEntries(params.map((p) => [p, all.get(p) ?? undefined])))
}

// crumbsFor is a route's trail: Section > Page, and on a detail page
// Section > Page (a link back, keeping the list's filters) > the object. A
// page's tab (Settings' Notifications) goes Parent (a link) > Tab.
export function crumbsFor(route: Route | undefined, search = ""): Crumb[] {
  if (!route) return [{ label: "Not found" }]
  const { page, detail, params } = route
  const out: Crumb[] = []
  const parent = page.parent ? pageFor(page.parent) : undefined
  // A parent named as the section (Apps > New app) stands for both.
  if (page.section && page.section !== page.title && page.section !== parent?.title) out.push({ label: page.section })
  if (parent) out.push({ label: parent.title, href: parent.path })
  if (detail) {
    // A detail page's filters (the AWS profile) are the list's too.
    out.push({ label: page.title, href: page.path + listSearch(search, detail.listParams) })
    if (detail.under) out.push(detail.under(params))
    out.push({ label: detail.title(params) })
  } else {
    out.push({ label: page.title })
  }
  return out
}

const shown = {
  md: { item: "md:inline-flex", separator: "md:block" },
  lg: { item: "lg:inline-flex", separator: "lg:block" },
  xl: { item: "xl:inline-flex", separator: "xl:block" },
}

// Breadcrumbs (convention 2) sit in the header. The last crumb is the page
// itself; the ones before it link up. On a phone only the last shows.
export function Breadcrumbs({ crumbs }: { crumbs: Crumb[] }) {
  return (
    <Breadcrumb className="min-w-0">
      <BreadcrumbList className="flex-nowrap">
        {crumbs.map((c, i) => {
          const last = i === crumbs.length - 1
          // A phone shows only the page. An object's page has more to show, and
          // the search field needs its room: its list comes with a wider bar,
          // the area (the side panel marks both) with a wide one.
          const from = crumbs.length <= 2 ? "md" : i === 0 ? "xl" : "lg"
          return (
            <React.Fragment key={`${i}:${c.label}`}>
              <BreadcrumbItem className={last ? "min-w-0" : cn("hidden", shown[from].item, i < 2 && "whitespace-nowrap")}>
                {last ? (
                  <BreadcrumbPage className="truncate">{c.label}</BreadcrumbPage>
                ) : c.href ? (
                  <BreadcrumbLink asChild>
                    <Link href={c.href}>{c.label}</Link>
                  </BreadcrumbLink>
                ) : (
                  c.label
                )}
              </BreadcrumbItem>
              {!last && <BreadcrumbSeparator className={cn("hidden", shown[from].separator)} />}
            </React.Fragment>
          )
        })}
      </BreadcrumbList>
    </Breadcrumb>
  )
}
