// The mockup's addresses: /ledger/servers/web-prod and /night/servers/web-prod
// are the same screen in two looks, so the switcher keeps you where you are. ?fixture= (which example data) and ?theme= stay in the address
// through every click, so any screen can be sent as a link.
//
// Today's dialogs and toasts are reused, and they open today's paths
// (/ssh/hosts/web-prod). translate() turns those into the mockup's.

import * as React from "react"

import { matchPath } from "@/lib/paths"
import { navigate, plainClick, usePath, useSearch } from "@/lib/router"

export const lookIDs = ["ledger", "night", "workspace"] as const
export type LookID = (typeof lookIDs)[number]
export const isLook = (s: string | undefined): s is LookID => (lookIDs as readonly string[]).includes(s ?? "")

export const aboutPath = "/about"
export const kept = ["fixture", "theme", "bare"] as const

/** split reads "/ledger/servers/x" as look ledger and path "/servers/x". */
export function split(pathname: string): { look?: LookID; path: string } {
  const [, first, ...rest] = pathname.split("/")
  return isLook(first) ? { look: first, path: "/" + rest.join("/") } : { path: pathname }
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
  proposals: "/proposed",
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

/** address is a look's screen as a full address, with what is kept. */
export function address(look: LookID, path: string, search: string, more: Record<string, string | undefined> = {}): string {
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
  return `/${look}${pathname === "/" ? "" : pathname}${s ? `?${s}` : ""}`
}

export function useRoute() {
  const pathname = usePath()
  const search = useSearch()
  const { look, path } = split(pathname)
  const params = React.useMemo(() => new URLSearchParams(search), [search])
  return { look, path, search, params }
}

/** useGo opens one of `to`'s paths in the current look. */
export function useGo() {
  const { look = "ledger", search } = useRoute()
  return React.useCallback((path: string, opts?: { replace?: boolean }) => navigate(address(look, path, search), opts), [look, search])
}

/** Go is a link to one of `to`'s paths in the current look. */
export function Go({ to: path, onClick, ...props }: Omit<React.ComponentProps<"a">, "href"> & { to: string }) {
  const { look = "ledger", search } = useRoute()
  const href = address(look, path, search)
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
