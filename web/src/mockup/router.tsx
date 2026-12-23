// Today's router for today's components inside the mockup: the same, but
// under /night the paths are read without it and written with it. Only
// vite.mockup.config.ts puts this file in the place of lib/router; the
// dashboard's own build never sees it. Outside /night it does nothing.

import * as React from "react"

import * as today from "../lib/router"
import { address, inner, isInside } from "./route"

export { buildPath, matchPath, plainClick, setSearchParams, useSearch, useSearchParam, withSearch } from "../lib/router"

const placed = (href: string) => (href.startsWith("/") && isInside(window.location.pathname) && !isInside(href.split("?")[0]) ? address(href, window.location.search) : href)

export const usePath = () => inner(today.usePath())
export const navigate = (to: string, opts?: { replace?: boolean }) => today.navigate(placed(to), opts)

export function Link({ href, ...props }: React.ComponentProps<"a"> & { href: string }) {
  today.useSearch()
  return <today.Link href={placed(href)} {...props} />
}

export function rowLink(href: string) {
  return today.rowLink(placed(href))
}
