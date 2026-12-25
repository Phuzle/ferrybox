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
  if (page.section && page.section !== page.title) out.push({ label: page.section })
  const parent = page.parent ? pageFor(page.parent) : undefined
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

// Breadcrumbs (convention 2) sit in the header. The last crumb is the page
// itself; the ones before it link up. On a phone only the last shows.
export function Breadcrumbs({ crumbs }: { crumbs: Crumb[] }) {
  return (
    <Breadcrumb className="min-w-0">
      <BreadcrumbList className="flex-nowrap">
        {crumbs.map((c, i) => {
          const last = i === crumbs.length - 1
          const hideOnPhone = i < crumbs.length - 1
          return (
            <React.Fragment key={`${i}:${c.label}`}>
              <BreadcrumbItem className={hideOnPhone ? "hidden md:inline-flex" : "min-w-0"}>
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
              {!last && <BreadcrumbSeparator className={hideOnPhone ? "hidden md:block" : undefined} />}
            </React.Fragment>
          )
        })}
      </BreadcrumbList>
    </Breadcrumb>
  )
}
