import * as React from "react"

import { withSearch } from "@/lib/paths"

export { buildPath, matchPath, withSearch } from "@/lib/paths"

// A small router on the History API: the daemon serves index.html for every
// path that is not a file, so these paths load directly too.
//
// Detail pages (dashboard convention 2) are path patterns with params,
// "/aws/databases/:id"; matchPath reads them. Filters live in the query
// string (convention 1: links are shareable, Back works): useSearchParam
// reads one, setSearchParams changes them.

function subscribe(cb: () => void) {
  window.addEventListener("popstate", cb)
  return () => window.removeEventListener("popstate", cb)
}

export function usePath() {
  return React.useSyncExternalStore(subscribe, () => window.location.pathname)
}

// useSearch is the query string, "?profile=dev" or "".
export function useSearch() {
  return React.useSyncExternalStore(subscribe, () => window.location.search)
}

export function useSearchParam(name: string): string | undefined {
  const search = useSearch()
  return new URLSearchParams(search).get(name) ?? undefined
}

export function navigate(to: string, opts: { replace?: boolean } = {}) {
  const here = window.location.pathname + window.location.search
  if (to === here) return
  const samePage = new URL(to, window.location.href).pathname === window.location.pathname
  if (opts.replace) window.history.replaceState(null, "", to)
  else window.history.pushState(null, "", to)
  window.dispatchEvent(new PopStateEvent("popstate"))
  // A new filter on the same page keeps the scroll position.
  if (!samePage) window.scrollTo(0, 0)
}

// setSearchParams changes the current page's query string.
export function setSearchParams(params: Record<string, string | undefined>, opts: { replace?: boolean } = {}) {
  navigate(withSearch(window.location.pathname, params, window.location.search), opts)
}

// plainClick: a click the router should take (not a new tab or window).
export function plainClick(e: React.MouseEvent) {
  return !(e.defaultPrevented || e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey)
}

// Link is an <a> that navigates without reloading; modified clicks (new
// tab, new window) are left to the browser.
export function Link({ href, onClick, ...props }: React.ComponentProps<"a"> & { href: string }) {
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

// rowLink makes a whole table row open href (convention 2): a click on the
// row navigates, unless it was on a control inside it (a button, a switch,
// a link) or selected text; a middle or modified click opens a new tab.
// The row's name should also be a real <Link> for keyboard and
// middle-click use.
export function rowLink(href: string) {
  const interactive = "a,button,input,select,textarea,label,[role=switch],[role=checkbox],[role=menuitem],[data-row-ignore]"
  const skip = (e: React.MouseEvent) => {
    const t = e.target as HTMLElement
    if (t.closest(interactive)) return true
    // Clicks inside a portal (a dialog opened from the row) bubble here too.
    if (!(e.currentTarget as HTMLElement).contains(t)) return true
    return !!window.getSelection()?.toString()
  }
  return {
    onClick: (e: React.MouseEvent) => {
      if (skip(e)) return
      if (e.metaKey || e.ctrlKey) window.open(href, "_blank", "noopener")
      else if (plainClick(e)) navigate(href)
    },
    onAuxClick: (e: React.MouseEvent) => {
      if (e.button === 1 && !skip(e)) window.open(href, "_blank", "noopener")
    },
    className: "cursor-pointer",
  }
}
