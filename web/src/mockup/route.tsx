// The mockup's addresses: /a/servers/web-prod and /b/servers/web-prod are
// the same screen in the two directions, so the switcher keeps you where
// you are. ?fixture= (which example data) and ?theme= stay in the address
// through every click, so any screen can be sent as a link.
//
// Today's dialogs and toasts are reused, and they open today's paths
// (/ssh/hosts/web-prod). translate() turns those into the mockup's.

import * as React from "react"

import { matchPath } from "@/lib/paths"
import { navigate, plainClick, usePath, useSearch } from "@/lib/router"

export type DirectionID = "a" | "b"
export const isDirection = (s: string | undefined): s is DirectionID => s === "a" || s === "b"

export const directionsPath = "/directions"
export const kept = ["fixture", "theme"] as const

/** split reads "/a/servers/x" as direction a and path "/servers/x". */
export function split(pathname: string): { direction?: DirectionID; path: string } {
  const [, first, ...rest] = pathname.split("/")
  return isDirection(first) ? { direction: first, path: "/" + rest.join("/") } : { path: pathname }
}

const enc = encodeURIComponent
export const to = {
  home: "/",
  servers: "/servers",
  server: (name: string) => `/servers/${enc(name)}`,
  tunnels: "/tunnels",
  aws: "/aws",
  signIn: (name: string) => `/aws/${enc(name)}`,
  backups: "/backups",
  backup: (app: string) => `/backups/${enc(app)}`,
  keys: "/keys",
  settings: "/settings",
  proposed: (id: string) => `/proposed/${enc(id)}`,
}

// Today's paths, and the mockup's screen for each.
const old: [pattern: string, path: (p: Record<string, string>, q: URLSearchParams) => string][] = [
  ["/", () => to.home],
  ["/ssh/hosts", () => to.servers],
  ["/ssh/hosts/:name", (p) => to.server(p.name)],
  ["/tunnels", () => to.tunnels],
  ["/tunnels/:id", () => to.tunnels],
  ["/aws/sso/:name", (p) => to.signIn(p.name)],
  ["/aws/databases/:id", () => to.tunnels],
  ["/aws/clusters/:name", () => to.tunnels],
  ["/aws/:page", () => to.aws],
  ["/aws/:page/:name", () => to.aws],
  ["/sync/apps/:app", (p) => to.backup(p.app)],
  ["/sync/:page", (_, q) => (q.get("app") ? to.backup(q.get("app")!) : to.backups)],
  ["/sync/:page/:id", (_, q) => (q.get("app") ? to.backup(q.get("app")!) : to.backups)],
  ["/keys", () => to.keys],
  ["/keys/:id", () => to.keys],
  ["/settings", () => to.settings],
  ["/settings/:tab", () => to.settings],
]

/** translate is the mockup's path for one of today's, or undefined. */
export function translate(path: string, search = ""): string | undefined {
  for (const [pattern, target] of old) {
    const p = matchPath(pattern, path)
    if (p) return target(p, new URLSearchParams(search))
  }
  return undefined
}

/** address is a direction's screen as a full address, with what is kept. */
export function address(direction: DirectionID, path: string, search: string, more: Record<string, string | undefined> = {}): string {
  const [pathname, own] = path.split("?")
  const q = new URLSearchParams(own)
  const here = new URLSearchParams(search)
  for (const k of kept) {
    const v = here.get(k)
    if (v && !q.has(k)) q.set(k, v)
  }
  for (const [k, v] of Object.entries(more)) {
    if (v === undefined) q.delete(k)
    else q.set(k, v)
  }
  const s = q.toString()
  return `/${direction}${pathname === "/" ? "" : pathname}${s ? `?${s}` : ""}`
}

export function useRoute() {
  const pathname = usePath()
  const search = useSearch()
  const { direction, path } = split(pathname)
  const params = React.useMemo(() => new URLSearchParams(search), [search])
  return { direction, path, search, params }
}

/** useGo opens one of `to`'s paths in the current direction. */
export function useGo() {
  const { direction = "a", search } = useRoute()
  return React.useCallback((path: string, opts?: { replace?: boolean }) => navigate(address(direction, path, search), opts), [direction, search])
}

/** Go is a link to one of `to`'s paths in the current direction. */
export function Go({ to: path, onClick, ...props }: Omit<React.ComponentProps<"a">, "href"> & { to: string }) {
  const { direction = "a", search } = useRoute()
  const href = address(direction, path, search)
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
