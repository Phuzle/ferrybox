// The mockup's addresses: /night, then today's path. /night/ssh/hosts is
// the new design's hosts, /ssh/hosts is today's, so the side panel, the
// breadcrumbs and the dialogs of today's dashboard work in here as they are
// (router.tsx puts them under /night). ?fixture= (which example data) and
// ?theme= stay in the address through every click, so any screen can be sent
// as a link.

import * as React from "react"

import { buildPath } from "@/lib/paths"

import { navigate, plainClick, usePath, useSearch } from "../lib/router"

export const base = "/night"
export const kept = ["fixture", "theme", "bare"] as const

export const isInside = (pathname: string) => pathname === base || pathname.startsWith(`${base}/`)
/** inner is the path without /night, as today's dashboard knows it. */
export const inner = (pathname: string) => (isInside(pathname) ? pathname.slice(base.length) || "/" : pathname)

export const to = {
  home: "/",
  servers: "/ssh/hosts",
  server: (name: string) => buildPath("/ssh/hosts/:name", { name }),
  tunnels: "/tunnels",
  aws: "/aws/sso",
  signIn: (name: string) => buildPath("/aws/sso/:name", { name }),
  backups: "/sync/apps",
  backup: (app: string) => buildPath("/sync/apps/:app", { app }),
  run: (id: string) => buildPath("/sync/runs/:id", { id }),
  snapshot: (tag: string, app: string, job: string) => `${buildPath("/sync/snapshots/:tag", { tag })}?${new URLSearchParams({ app, job })}`,
  keys: "/keys",
  key: (id: string) => buildPath("/keys/:id", { id }),
  proposals: "/proposed",
  proposed: (id: string) => buildPath("/proposed/:id", { id }),
}

/** address is a screen as a full address, with what is kept. */
export function address(path: string, search: string): string {
  const [pathname, own] = path.split("?")
  const q = new URLSearchParams(own)
  const here = new URLSearchParams(search)
  for (const k of kept) {
    const v = here.get(k)
    if (v && !q.has(k)) q.set(k, v)
  }
  const s = q.toString()
  return `${base}${pathname === "/" ? "" : pathname}${s ? `?${s}` : ""}`
}

export function useRoute() {
  const pathname = usePath()
  const search = useSearch()
  const params = React.useMemo(() => new URLSearchParams(search), [search])
  return { path: inner(pathname), search, params }
}

/** useGo opens one of `to`'s paths. */
export function useGo() {
  return React.useCallback((path: string, opts?: { replace?: boolean }) => navigate(address(path, window.location.search), opts), [])
}

/** Go is a link to one of `to`'s paths. */
export function Go({ to: path, onClick, ...props }: Omit<React.ComponentProps<"a">, "href"> & { to: string }) {
  const href = address(path, useSearch())
  return (
    <a
      href={href}
      onClick={(e) => {
        onClick?.(e)
        if (!plainClick(e)) return
        e.preventDefault()
        navigate(href)
      }}
      {...props}
    />
  )
}
