// A place is one Docker: "" is this computer, else the name of an ssh host.
// It is in the address (?at=<host>) and in every request, so in every cache
// key too: no answer of one place can be shown for another. No React in here
// (bun test drives this).

import { matchPath } from "@/lib/paths"
import { thisComputer } from "@/lib/platform"

const here = ""

// atPlace puts the place in a path, whether it is a page's or the API's.
export function atPlace(at: string, path: string): string {
  const cut = path.indexOf("?")
  const q = new URLSearchParams(cut < 0 ? "" : path.slice(cut + 1))
  if (at) q.set("at", at)
  else q.delete("at")
  const s = q.toString()
  return (cut < 0 ? path : path.slice(0, cut)) + (s ? `?${s}` : "")
}

// placeOf is the place in a path, a cache key or a query string.
export const placeOf = (path: string): string => new URLSearchParams(path.slice(path.indexOf("?") + 1)).get("at") ?? here

export const isDockerPath = (path: string) => path === "/docker" || path.startsWith("/docker/")

export const colimaPath = "/docker/colima"

// placeIn is the place of the page at an address; nothing when it is not
// about Docker. Colima is only on this computer.
export const placeIn = (path: string, search: string): string | undefined => (path === colimaPath ? here : isDockerPath(path) ? placeOf(search) : placeOfAlert(path))

// The page of one of Docker's alerts is with all others, and has its place
// in its ID (dockerId in lib/alerts).
function placeOfAlert(path: string): string | undefined {
  const id = matchPath("/alerts/:id", path)?.id
  return id === undefined ? undefined : /^docker:(.*):[^:]+$/.exec(id)?.[1]
}

// pageAt is the place of the page in the address now. It is for what is
// asked once and has no place of its own; whatever goes on after an answer
// keeps the place it began with (usePlace).
export const pageAt = (): string => (typeof window === "undefined" ? here : (placeIn(window.location.pathname, window.location.search) ?? here))

// placeName is what a place is called in a sentence: "this Mac", or the
// server's name.
export const placeName = (at: string = pageAt()) => at || thisComputer

// onPlace is " on shop-staging" behind what was done there. Here it needs no
// word.
export const onPlace = (at: string) => (at ? ` on ${at}` : "")

// ---- the last one used, for the side panel's links; in this browser

const item = "ferrybox-docker-place"

export function lastPlace(store?: Pick<Storage, "getItem">): string {
  try {
    return (store ?? localStorage).getItem(item) ?? here
  } catch {
    return here // storage off
  }
}

export function rememberPlace(at: string, store?: Pick<Storage, "setItem" | "removeItem">) {
  try {
    const s = store ?? localStorage
    if (at) s.setItem(item, at)
    else s.removeItem(item)
  } catch {
    // storage off: the links go to this computer
  }
}

// linkPlace is where a link to a Docker page goes from the page at path: to
// the place one looks at, else the one looked at last.
export const linkPlace = (path: string, search: string, last = lastPlace()) => placeIn(path, search) ?? last

// dockerLink is a link from outside of the Docker pages (the side panel, the
// command box, a shortcut). Colima is only on this computer.
export function dockerLink(href: string, at: string = linkPlace(window.location.pathname, window.location.search)): string {
  return isDockerPath(href) && href !== colimaPath ? atPlace(at, href) : href
}

// hasPage: is there such a page for this place? Colima's is only for this
// computer.
export const hasPage = (href: string, at: string) => !at || href !== colimaPath

// switched is the page to show when one goes to another place: the same list,
// with what still fits. A container or an alert is one place's own.
export function switched(path: string, search: string, to: string): string {
  const page = /^\/docker\/[^/]+/.exec(path)?.[0] ?? "/docker/overview"
  if (page === colimaPath && to) return atPlace(to, "/docker/overview")
  const old = new URLSearchParams(path === page ? search : "")
  const keep = new URLSearchParams()
  for (const k of ["state", "sort"]) if (old.has(k)) keep.set(k, old.get(k)!)
  const s = keep.toString()
  return atPlace(to, s ? `${page}?${s}` : page)
}
